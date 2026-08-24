package webui

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"os/exec"
	"strings"
)

func (s *Server) handleTTSStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	uc, err := s.getUserController(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" {
		writeError(w, http.StatusBadRequest, "empty text")
		return
	}

	log.Printf("[webui] TTS encoding %d chars", len(req.Text))

	// Stream instead of buffering: synthesizing the whole utterance before
	// sending headers left long texts silent for tens of seconds, so clients
	// (and their timeouts) aborted mid-encode and the handler turned a
	// recoverable slow encode into a 500 "context canceled".
	header := w.Header()
	header.Set("Content-Type", "audio/ogg")
	header.Set("X-TTS-Sample-Rate", "22050")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	ctx := r.Context()
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-f", "f32le",
		"-ar", "22050",
		"-ac", "1",
		"-i", "pipe:0",
		"-c:a", "libopus",
		"-b:a", "24k",
		"-f", "ogg",
		"pipe:1",
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		log.Printf("[webui] TTS ffmpeg stdin error: %v", err)
		return
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// ResponseWriter writes go straight to the client; flush each chunk so
	// audio starts playing before the full encode finishes.
	cmd.Stdout = writerFunc(func(p []byte) (int, error) {
		n, err := w.Write(p)
		if flusher != nil {
			flusher.Flush()
		}
		return n, err
	})

	if err := cmd.Start(); err != nil {
		log.Printf("[webui] TTS ffmpeg start error: %v", err)
		return
	}

	// Feed PCM from the TTS engine into ffmpeg; close stdin so ffmpeg can
	// finalize the OGG stream when synthesis completes.
	go func() {
		pcmBytes, synthErr := uc.ctrl.StreamAudio(ctx, req.Text, stdin)
		if synthErr != nil {
			log.Printf("[webui] TTS stream error after %d bytes: %v", pcmBytes, synthErr)
		}
		_ = stdin.Close()
	}()

	if err := cmd.Wait(); err != nil {
		log.Printf("[webui] TTS ffmpeg encode error: %v, stderr: %s", err, stderr.String())
		return
	}
	log.Printf("[webui] TTS stream complete (%d chars)", len(req.Text))
}

// writerFunc adapts a function to io.Writer.
type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func (s *Server) handleTTSStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	uc, err := s.getUserController(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	available, modelName, speed, prebufferMS := uc.ctrl.TTSStatus()
	writeJSON(w, map[string]interface{}{
		"available":    available,
		"model_name":   modelName,
		"speed":        speed,
		"prebuffer_ms": prebufferMS,
	})
}
