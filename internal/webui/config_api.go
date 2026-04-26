package webui

import (
	"encoding/json"
	"net/http"

	"github.com/peterwwillis/zop/internal/config"
)

func (s *Server) handleConfigFull(w http.ResponseWriter, r *http.Request) {
	uc, err := s.getUserController(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	cfg := uc.ctrl.Config()
	if cfg == nil {
		writeError(w, http.StatusInternalServerError, "no config loaded")
		return
	}

	// Build serializable config map
	agents := make(map[string]interface{})
	for name, a := range cfg.Agents {
		agents[name] = map[string]interface{}{
			"provider":               a.Provider,
			"model":                  a.Model,
			"system_prompt":          a.SystemPrompt,
			"system_prompt_file":     a.SystemPromptFile,
			"system_prompt_template": a.SystemPromptTemplate,
			"prompt":                 a.Prompt,
			"prompt_file":            a.PromptFile,
			"prompt_template":        a.PromptTemplate,
			"disable_tools":          a.DisableTools,
		}
	}

	providers := make(map[string]interface{})
	for name, p := range cfg.Providers {
		providers[name] = map[string]interface{}{
			"engine":      p.Engine,
			"api_key_env": p.APIKeyEnv,
			"base_url":    p.BaseURL,
			"api_version": p.APIVersion,
		}
	}

	models := make(map[string]interface{})
	for name, m := range cfg.Models {
		models[name] = map[string]interface{}{
			"model_id":               m.ModelID,
			"match_mode":             m.MatchMode,
			"max_tokens":             m.MaxTokens,
			"temperature":            m.Temperature,
			"top_p":                  m.TopP,
			"top_k":                  m.TopK,
			"repeat_penalty":         m.RepeatPenalty,
			"system_prompt":          m.SystemPrompt,
			"system_prompt_file":     m.SystemPromptFile,
			"system_prompt_template": m.SystemPromptTemplate,
		}
	}

	templates := make(map[string]interface{})
	for name, t := range cfg.Templates {
		templates[name] = map[string]interface{}{
			"system_prompt":      t.SystemPrompt,
			"system_prompt_file": t.SystemPromptFile,
			"prompt":             t.Prompt,
			"prompt_file":        t.PromptFile,
			"aliases":            t.Aliases,
		}
	}

	mcpServers := make(map[string]interface{})
	for name, m := range cfg.MCPServers {
		mcpServers[name] = map[string]interface{}{
			"url":     m.URL,
			"command": m.Command,
			"args":    m.Args,
		}
	}

	var allowList []map[string]interface{}
	for _, entry := range cfg.ToolPolicy.AllowList {
		allowList = append(allowList, map[string]interface{}{
			"tool":        entry.Tool,
			"exact":       entry.Exact,
			"regex":       entry.Regex,
			"regex_array": entry.RegexArray,
		})
	}

	writeJSON(w, map[string]interface{}{
		"agents":        agents,
		"providers":     providers,
		"models":        models,
		"templates":     templates,
		"mcp_servers":   mcpServers,
		"tool_policy": map[string]interface{}{
			"allow_list": allowList,
			"deny_list":  cfg.ToolPolicy.DenyList,
			"allow_tags": cfg.ToolPolicy.AllowTags,
			"deny_tags":  cfg.ToolPolicy.DenyTags,
		},
		"disable_tools": cfg.DisableTools,
		"tts": map[string]interface{}{
			"model_url":          cfg.TTS.ModelURL,
			"model_name":         cfg.TTS.ModelName,
			"piper_model":        cfg.TTS.PiperModel,
			"provider":           cfg.TTS.Provider,
			"chunk_size":         cfg.TTS.ChunkSize,
			"sanitize_markdown":  cfg.TTS.SanitizeMarkdown,
			"speed":              cfg.TTS.Speed,
			"safety_delay_ms":    cfg.TTS.SafetyDelayMS,
		},
	})
}

func (s *Server) handleConfigSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var raw map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	// Convert flat map to RawConfig structure
	rawConfig := make(config.RawConfig)
	for section, entries := range raw {
		entriesMap, ok := entries.(map[string]interface{})
		if !ok {
			continue
		}
		sectionMap := make(map[string]map[string]interface{})
		for name, fields := range entriesMap {
			fieldsMap, ok := fields.(map[string]interface{})
			if !ok {
				continue
			}
			sectionMap[name] = fieldsMap
		}
		rawConfig[section] = sectionMap
	}

	configPath := uc.ctrl.ConfigPath()
	if err := config.WriteRaw(configPath, rawConfig); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}
