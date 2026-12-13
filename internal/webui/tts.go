package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	zopapp "github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/tts"
)

// Seams for tests. The real implementations forward to the user's controller,
// which owns the TTS speaker; the webui tests replace them so the streaming and
// encoding path can be exercised without a real sherpa model.
var (
	// ttsSampleRate reports the engine's PCM sample rate (0 when unknown).
	ttsSampleRate = func(ctrl *zopapp.Controller) int { return ctrl.TTSSampleRate() }
	// ttsStreamPCM synthesizes text into w and returns the rate it used.
	ttsStreamPCM = func(ctx context.Context, ctrl *zopapp.Controller, text string, w io.Writer) (int, error) {
		return ctrl.StreamAudio(ctx, text, w)
	}
)

// synthResult is the outcome of one synthesis goroutine.
type synthResult struct {
	bytes int
	err   error
}

// firstWriteSignal closes started as soon as the first byte is written, then
// forwards everything to the wrapped writer.
type firstWriteSignal struct {
	w       io.Writer
	once    sync.Once
	started chan struct{}
}

func (f *firstWriteSignal) Write(p []byte) (int, error) {
	if len(p) > 0 {
		f.once.Do(func() { close(f.started) })
	}
	return f.w.Write(p)
}

func (s *Server) handleTTSStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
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

	// Without the "tts" build tag the controller holds a do-nothing stub
	// speaker. Say so up front instead of answering 200 with an OGG that is
	// empty because the only trace was a server-side log line (ding-f17d85db).
	if !tts.IsBuiltIn() {
		writeError(w, http.StatusServiceUnavailable, "TTS support is not compiled in; rebuild with -tags tts")
		return
	}

	// Raw PCM is encoded to OGG/Opus by ffmpeg. Check for it before any header
	// is written, otherwise a missing ffmpeg silently truncates the audio.
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		writeError(w, http.StatusServiceUnavailable, "ffmpeg is required for text-to-speech but was not found on the system PATH")
		return
	}

	// The sample rate belongs to the model (it is not always 22050 Hz), so take
	// it from the engine rather than guessing. Without it the encoder would
	// label the PCM wrongly and everything plays at the wrong pitch.
	sampleRate := ttsSampleRate(uc.ctrl)
	if sampleRate <= 0 {
		writeError(w, http.StatusInternalServerError, "TTS engine did not report a sample rate; voice output is unavailable")
		return
	}

	log.Printf("[webui] TTS encoding %d chars at %d Hz", len(req.Text), sampleRate)

	// Synthesize through a pipe so the response headers are only sent once the
	// first PCM byte exists: a failure before that point is a real error and
	// gets a proper status, while the rest of the utterance still streams (a
	// whole-utterance buffer was the original silence bug, ding-997007e2).
	ctx := r.Context()
	pr, pw := io.Pipe()
	defer pr.Close()

	started := make(chan struct{})
	synthDone := make(chan synthResult, 1)
	go func() {
		src := &firstWriteSignal{w: pw, started: started}
		n, err := ttsStreamPCM(ctx, uc.ctrl, req.Text, src)
		synthDone <- synthResult{bytes: n, err: err}
		_ = pw.Close()
	}()

	select {
	case <-started:
	case res := <-synthDone:
		if res.err != nil {
			log.Printf("[webui] TTS synthesis failed before any audio: %v", res.err)
			writeError(w, http.StatusInternalServerError, "speech synthesis failed: "+res.err.Error())
			return
		}
		log.Printf("[webui] TTS synthesis produced no audio for %d chars", len(req.Text))
		writeError(w, http.StatusInternalServerError, "speech synthesis produced no audio")
		return
	}

	header := w.Header()
	header.Set("Content-Type", "audio/ogg")
	header.Set("X-TTS-Sample-Rate", strconv.Itoa(sampleRate))
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-f", "f32le",
		"-ar", strconv.Itoa(sampleRate),
		"-ac", "1",
		"-i", "pipe:0",
		"-c:a", "libopus",
		"-b:a", "24k",
		"-f", "ogg",
		"pipe:1",
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		// Headers are already sent, so the status cannot change anymore; log
		// loudly rather than return a silently truncated stream.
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

	// Feed PCM into ffmpeg; closing stdin lets ffmpeg finalize the OGG stream.
	go func() {
		if _, copyErr := io.Copy(stdin, pr); copyErr != nil {
			log.Printf("[webui] TTS pcm pipe error: %v", copyErr)
			// Unblock the synthesis writer so it cannot leak.
			_ = pr.CloseWithError(copyErr)
		}
		_ = stdin.Close()
	}()

	waitErr := cmd.Wait()
	// The response is committed at this point: a synthesis failure can only be
	// logged, not turned into an error status (residual case accepted).
	if res := <-synthDone; res.err != nil {
		log.Printf("[webui] TTS stream error after %d bytes: %v", res.bytes, res.err)
	}
	if waitErr != nil {
		log.Printf("[webui] TTS ffmpeg encode error: %v, stderr: %s", waitErr, stderr.String())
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
		writeUserErr(w, r, err)
		return
	}

	// TTSStatus already gates on the engine being compiled in, so the stub
	// build reports available=false and the UI hides the controls.
	available, modelName, speed, prebufferMS := uc.ctrl.TTSStatus()
	writeJSON(w, map[string]interface{}{
		"available":    available,
		"model_name":   modelName,
		"speed":        speed,
		"prebuffer_ms": prebufferMS,
	})
}
