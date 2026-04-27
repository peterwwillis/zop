package webui

import (
	"encoding/json"
	"log"
	"net/http"
)

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	ttsCfg := uc.ctrl.TTSConfig()
	writeJSON(w, map[string]interface{}{
		"tools_enabled": uc.ctrl.ToolsEnabled(),
		"agent":         uc.ctrl.ActiveAgent(),
		"tts_available": uc.ctrl.TTSAvailable(),
		"tts": map[string]interface{}{
			"provider":          ttsCfg.Provider,
			"model_name":        ttsCfg.ModelName,
			"speed":             ttsCfg.Speed,
			"sanitize_markdown": ttsCfg.SanitizeMarkdown,
		},
	})
}

func (s *Server) handleToolsToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	uc.ctrl.SetToolsEnabled(req.Enabled)
	writeJSON(w, map[string]interface{}{
		"status":        "ok",
		"tools_enabled": uc.ctrl.ToolsEnabled(),
	})
}

func (s *Server) handleTTS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var req struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.Text == "" {
		writeError(w, http.StatusBadRequest, "text required")
		return
	}
	if !uc.ctrl.TTSAvailable() {
		writeError(w, http.StatusServiceUnavailable, "TTS is not available (build with -tags tts or check config)")
		return
	}

	// Run TTS in background so we don't block the HTTP response
	go func() {
		ctx := r.Context()
		if err := uc.ctrl.Speak(ctx, req.Text); err != nil {
			log.Printf("[webui] tts error: %v", err)
		}
		_ = uc.ctrl.WaitSpeaker()
	}()
	writeJSON(w, map[string]string{"status": "ok"})
}
