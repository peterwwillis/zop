package webui

import (
	"bytes"
	"encoding/json"
	"fmt"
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

	// Buffer all PCM audio from the TTS engine.
	var pcmBuf bytes.Buffer
	_, err = uc.ctrl.StreamAudio(r.Context(), req.Text, &pcmBuf)
	if err != nil {
		log.Printf("[webui] TTS stream error: %v", err)
		return
	}

	if pcmBuf.Len() == 0 {
		writeError(w, http.StatusInternalServerError, "no audio generated")
		return
	}

	// Compress PCM to OGG Opus via ffmpeg.
	cmd := exec.CommandContext(r.Context(), "ffmpeg",
		"-f", "f32le",
		"-ar", "22050",
		"-ac", "1",
		"-i", "pipe:0",
		"-c:a", "libopus",
		"-b:a", "24k",
		"-f", "ogg",
		"pipe:1",
	)
	cmd.Stdin = &pcmBuf
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		log.Printf("[webui] TTS ffmpeg encode error: %v, stderr: %s", err, stderr.String())
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("audio encoding failed: %v", err))
		return
	}

	compressed := stdout.Bytes()
	log.Printf("[webui] TTS compressed %d -> %d bytes (%.1f:1)", pcmBuf.Len(), len(compressed), float64(pcmBuf.Len())/float64(len(compressed)))

	w.Header().Set("Content-Type", "audio/ogg")
	w.Header().Set("X-TTS-Sample-Rate", "22050")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(compressed)))
	w.Write(compressed)
}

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
