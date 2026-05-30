package webui

import (
	"encoding/json"
	"log"
	"net/http"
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

	// Set ALL headers BEFORE any Write() call — once the body is written,
	// Go flushes headers and subsequent Header().Set calls are silently ignored.
	// Piper models always generate 22050 Hz audio, so this is hardcoded.
	// If different TTS engines with other rates are added, this should be
	// updated to match the model's native sample rate.
	w.Header().Set("Content-Type", "audio/pcm")
	w.Header().Set("X-TTS-Sample-Rate", "22050")
	w.Header().Set("X-TTS-Channels", "1")
	w.Header().Set("X-TTS-Format", "float32")

	log.Printf("[webui] TTS streaming %d chars", len(req.Text))

	_, err = uc.ctrl.StreamAudio(r.Context(), req.Text, w)
	if err != nil {
		log.Printf("[webui] TTS stream error: %v", err)
		return
	}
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


