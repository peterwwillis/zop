package webui

import (
	"encoding/json"
	"log"
	"net/http"

	"github.com/peterwwillis/zop/internal/config"
)

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}

	writeJSON(w, map[string]interface{}{
		"tools_enabled": uc.ctrl.ToolsEnabled(),
		"agent":         uc.ctrl.ActiveAgent(),
	})
}

func (s *Server) handleToolsToggle(w http.ResponseWriter, r *http.Request) {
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
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBodyError(w, err)
		return
	}
	uc.ctrl.SetToolsEnabled(req.Enabled)
	// Persist the switch: without this the next controller rebuild (settings
	// save, restart, new web session) recomputes the toggle from the config
	// file and silently reverts it (ding-b23101f9).
	if err := persistToolsToggle(uc.ctrl.ConfigPath(), req.Enabled); err != nil {
		log.Printf("[webui] warning: failed to persist tools toggle: %v", err)
	}
	writeJSON(w, map[string]interface{}{
		"status":        "ok",
		"tools_enabled": uc.ctrl.ToolsEnabled(),
	})
}

// persistToolsToggle stores the global tool switch in the config file as the
// top-level disable_tools scalar, the field the controller derives toolsEnabled
// from. The load-mutate-save cycle runs under the process-level config write
// lock (see config.UpdateRaw) so it cannot interleave with other config
// writers.
func persistToolsToggle(configPath string, enabled bool) error {
	return config.UpdateRaw(configPath, func(raw config.RawConfig) error {
		raw["disable_tools"] = !enabled
		return nil
	})
}
