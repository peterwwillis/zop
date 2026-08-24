package webui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"

	"github.com/BurntSushi/toml"
	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/fsutil"
)

// orEmptySlice returns s if it is a non-nil slice, else an empty
// []interface{} so JSON marshals as [] rather than null.
func orEmptySlice(s interface{}) interface{} {
	if s != nil {
		if v := reflect.ValueOf(s); v.Kind() == reflect.Slice && !v.IsNil() {
			return s
		}
	}
	return []interface{}{}
}

func (s *Server) handleConfigFull(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, err)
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
			"auto_loaded":            m.AutoLoaded,
			"provider":               m.Provider,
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

	// Ensure list fields always marshal as [] rather than null when empty.
	allowList := make([]map[string]interface{}, 0, len(cfg.ToolPolicy.AllowList))
	for _, entry := range cfg.ToolPolicy.AllowList {
		allowList = append(allowList, map[string]interface{}{
			"tool":        entry.Tool,
			"exact":       entry.Exact,
			"regex":       entry.Regex,
			"regex_array": entry.RegexArray,
		})
	}

	writeJSON(w, map[string]interface{}{
		"agents":      agents,
		"providers":   providers,
		"models":      models,
		"templates":   templates,
		"mcp_servers": mcpServers,
		"tool_policy": map[string]interface{}{
			"allow_list": allowList,
			// Non-nil empty slices so empty lists serialize as [] not null.
			"deny_list":  orEmptySlice(cfg.ToolPolicy.DenyList),
			"allow_tags": orEmptySlice(cfg.ToolPolicy.AllowTags),
			"deny_tags":  orEmptySlice(cfg.ToolPolicy.DenyTags),
		},
		"disable_tools": cfg.DisableTools,
		"tts": map[string]interface{}{
			"model_url":         cfg.TTS.ModelURL,
			"model_name":        cfg.TTS.ModelName,
			"piper_model":       cfg.TTS.PiperModel,
			"provider":          cfg.TTS.Provider,
			"chunk_size":        cfg.TTS.ChunkSize,
			"sanitize_markdown": cfg.TTS.SanitizeMarkdown,
			"speed":             cfg.TTS.Speed,
			"safety_delay_ms":   cfg.TTS.SafetyDelayMS,
			"prebuffer_ms":      cfg.TTS.PrebufferMS,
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
		writeUserErr(w, err)
		return
	}

	// Decode JSON preserving number types so integers are not forced to float64.
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	var raw map[string]interface{}
	if err := dec.Decode(&raw); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	// Convert json.Number values to the appropriate Go numeric types.
	raw = convertNumbers(raw).(map[string]interface{})

	configPath := uc.ctrl.ConfigPath()
	if err := writeConfigMap(configPath, raw); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Invalidate the cached controller so the next request creates a fresh one
	// with the updated configuration.
	cookie, _ := r.Cookie(cookieName)
	if cookie != nil {
		s.ctrlMu.Lock()
		delete(s.controllers, cookie.Value)
		s.ctrlMu.Unlock()
	}

	writeJSON(w, map[string]string{"status": "ok"})
}

// convertNumbers recursively walks a value decoded with json.Decoder.UseNumber
// and converts json.Number to int64 when possible, otherwise float64.
func convertNumbers(v interface{}) interface{} {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	case map[string]interface{}:
		for k, v := range x {
			x[k] = convertNumbers(v)
		}
		return x
	case []interface{}:
		for i, v := range x {
			x[i] = convertNumbers(v)
		}
		return x
	default:
		return x
	}
}

// writeConfigMap writes a generic map as TOML to the given path.
func writeConfigMap(path string, raw map[string]interface{}) error {
	if path == "" {
		path = config.DefaultConfigPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("creating config dir: %w", err)
	}

	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(raw); err != nil {
		return fmt.Errorf("encoding config: %w", err)
	}
	return fsutil.WriteFileAtomic(path, buf.Bytes(), 0600)
}
