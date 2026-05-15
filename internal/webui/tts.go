package webui

import (
	"encoding/json"
	"fmt"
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

	// Set headers BEFORE streaming to ensure Content-Type is sent
	w.Header().Set("Content-Type", "audio/pcm")

	sampleRate, err := uc.ctrl.StreamAudio(r.Context(), req.Text, w)
	if err != nil {
		log.Printf("[webui] TTS stream error: %v", err)
		return
	}

	// These headers may be no-ops if body was already written,
	// but the frontend has fallback defaults (e.g. sampleRate to 22050)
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


