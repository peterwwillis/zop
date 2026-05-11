package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/peterwwillis/zop/internal/tts"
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

	sampleRate, err := uc.ctrl.StreamAudio(r.Context(), req.Text, w)
	if err != nil {
		if !ttsAvailableHeaderWritten(w) {
			if tts.IsBuiltIn() {
				writeError(w, http.StatusServiceUnavailable, "TTS error: "+err.Error())
			} else {
				writeError(w, http.StatusServiceUnavailable, "TTS not compiled in (rebuild with -tags tts)")
			}
		}
		return
	}

	w.Header().Set("Content-Type", "audio/pcm")
	w.Header().Set("X-TTS-Sample-Rate", fmt.Sprintf("%d", sampleRate))
	w.Header().Set("X-TTS-Channels", "1")
	w.Header().Set("X-TTS-Format", "float32")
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

// ttsAvailableHeaderWritten checks whether the response has already
// begun writing its body (meaning headers have been flushed/sent).
func ttsAvailableHeaderWritten(w http.ResponseWriter) bool {
	_, ok := w.(http.Hijacker)
	return ok
}
