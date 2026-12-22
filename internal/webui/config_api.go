package webui

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"reflect"
	"sort"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/provider"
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

// handleConfigFull serves the full configuration for the Settings editor.
// It prefers the per-user controller's merged view, but falls back to reading
// the config file directly when no controller can be built (e.g. the config
// on disk is currently invalid) so Settings stays usable to FIX the config.
func (s *Server) handleConfigFull(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if uc, err := s.getUserController(r); err == nil {
		cfg := uc.ctrl.Config()
		if cfg == nil {
			writeError(w, http.StatusInternalServerError, "no config loaded")
			return
		}
		s.writeConfigFull(w, configFullFromConfig(cfg))
		return
	} else {
		log.Printf("[webui] serving raw config (controller unavailable): %v", err)
	}

	raw, err := config.LoadRaw(s.configPath)
	if err != nil {
		writeInternalError(w, "load raw config", err)
		return
	}
	s.writeConfigFull(w, configFullFromRaw(raw))
}

// writeConfigFull adds the persisted detected-models map and the combined
// Models view payload to the editor payload and writes it. The Settings UI
// renders detected models under each provider and the combined list on the
// Models page; without provider_models the models stored by
// POST /api/providers/{name}/models were invisible.
func (s *Server) writeConfigFull(w http.ResponseWriter, payload map[string]interface{}) {
	providerModels := s.detectedProviderModels()
	payload["provider_models"] = providerModels
	payload["all_models"] = combinedModelList(payload, providerModels)
	writeJSON(w, payload)
}

// detectedProviderModels returns the stored per-provider model lists. Always a
// non-nil map so the JSON is {} rather than null.
func (s *Server) detectedProviderModels() map[string][]provider.ModelInfo {
	if s.providerModelsStore == nil {
		return map[string][]provider.ModelInfo{}
	}
	return s.providerModelsStore.All()
}

// ModelListEntry is one row of the combined Models view served by
// /api/config/full (all_models). Manual entries are the configured [models.*]
// entries; detected entries come from the persisted provider model store.
// Both carry their provider mapping and whichever metadata is available.
type ModelListEntry struct {
	Source        string   `json:"source"` // "manual" or "detected"
	Name          string   `json:"name,omitempty"`
	ModelID       string   `json:"model_id"`
	Provider      string   `json:"provider,omitempty"`
	Providers     []string `json:"providers"`
	MaxTokens     int      `json:"max_tokens,omitempty"`
	Temperature   float64  `json:"temperature,omitempty"`
	TopP          float64  `json:"top_p,omitempty"`
	TopK          int      `json:"top_k,omitempty"`
	RepeatPenalty float64  `json:"repeat_penalty,omitempty"`
	MatchMode     string   `json:"match_mode,omitempty"`
	AutoLoaded    bool     `json:"auto_loaded,omitempty"`
	Description   string   `json:"description,omitempty"`
	OwnedBy       string   `json:"owned_by,omitempty"`
	Created       int64    `json:"created,omitempty"`
}

// combinedModelList builds the unified list of manually configured models and
// detected provider models. payload is the same editor map served to the
// Settings UI, so this works for both the loaded-config and raw-config paths.
func combinedModelList(payload map[string]interface{}, providerModels map[string][]provider.ModelInfo) []ModelListEntry {
	providerNames := mapKeys(payload["providers"])
	models, _ := payload["models"].(map[string]interface{})
	modelNames := make([]string, 0, len(models))
	for name := range models {
		modelNames = append(modelNames, name)
	}
	sort.Strings(modelNames)

	out := make([]ModelListEntry, 0, len(modelNames))
	for _, name := range modelNames {
		entry := mapStringAny(models[name])
		tag := mapString(entry, "provider")
		providers := []string{}
		if tag != "" {
			providers = []string{tag}
		} else {
			providers = append(providers, providerNames...)
		}
		modelID := mapString(entry, "model_id")
		if modelID == "" {
			modelID = name
		}
		out = append(out, ModelListEntry{
			Source:        "manual",
			Name:          name,
			ModelID:       modelID,
			Provider:      tag,
			Providers:     providers,
			MaxTokens:     mapInt(entry, "max_tokens"),
			Temperature:   mapFloat(entry, "temperature"),
			TopP:          mapFloat(entry, "top_p"),
			TopK:          mapInt(entry, "top_k"),
			RepeatPenalty: mapFloat(entry, "repeat_penalty"),
			MatchMode:     mapString(entry, "match_mode"),
			AutoLoaded:    mapBool(entry, "auto_loaded"),
		})
	}

	provNames := make([]string, 0, len(providerModels))
	for prov := range providerModels {
		provNames = append(provNames, prov)
	}
	sort.Strings(provNames)
	for _, prov := range provNames {
		seen := make(map[string]bool)
		for _, info := range providerModels[prov] {
			id := info.ID
			if id == "" {
				id = info.Name
			}
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			owner := prov
			if owner == "" {
				owner = info.Provider
			}
			name := info.Name
			if name == "" {
				name = id
			}
			itemProviders := []string{}
			if owner != "" {
				itemProviders = []string{owner}
			}
			out = append(out, ModelListEntry{
				Source:      "detected",
				Name:        name,
				ModelID:     id,
				Provider:    owner,
				Providers:   itemProviders,
				Description: info.Description,
				OwnedBy:     info.OwnedBy,
				Created:     info.Created,
			})
		}
	}
	return out
}

func mapKeys(v interface{}) []string {
	m, _ := v.(map[string]interface{})
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func mapStringAny(v interface{}) map[string]interface{} {
	m, _ := v.(map[string]interface{})
	if m == nil {
		return map[string]interface{}{}
	}
	return m
}

func mapString(m map[string]interface{}, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func mapFloat(m map[string]interface{}, key string) float64 {
	switch v := m[key].(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	}
	return 0
}

func mapInt(m map[string]interface{}, key string) int {
	if v, ok := m[key].(int); ok {
		return v
	}
	f := mapFloat(m, key)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return int(f)
}

func mapBool(m map[string]interface{}, key string) bool {
	v, _ := m[key].(bool)
	return v
}

// configFullFromConfig builds the JSON shape consumed by the settings editor
// from a loaded Config.
func configFullFromConfig(cfg *config.Config) map[string]interface{} {
	agents := make(map[string]interface{})
	for name, a := range cfg.Agents {
		entry := map[string]interface{}{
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
		// Include only fields that are actually set: the settings editor
		// deep-copies the existing entry and writes it back, so an absent key
		// stays absent on disk. Emitting an unset stream as false would
		// silently disable streaming for that agent on every save.
		if a.Stream != nil {
			entry["stream"] = *a.Stream
		}
		if a.ToolPolicy != nil {
			entry["tool_policy"] = toolPolicyMap(*a.ToolPolicy)
		}
		agents[name] = entry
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

	return map[string]interface{}{
		"agents":        agents,
		"providers":     providers,
		"models":        models,
		"templates":     templates,
		"mcp_servers":   mcpServers,
		"tool_policy":   toolPolicyMap(cfg.ToolPolicy),
		"disable_tools": cfg.DisableTools,
		"tts":           ttsConfigMap(cfg.TTS),
	}
}

// toolPolicyMap builds the editor JSON shape for a tool policy. It is used for
// both the top-level [tool_policy] section and per-agent policies so the
// controller path and configFullFromRaw produce the same JSON shape.
func toolPolicyMap(p config.ToolPolicy) map[string]interface{} {
	return map[string]interface{}{
		"allow_list": toolEntryMaps(p.AllowList),
		"deny_list":  toolEntryMaps(p.DenyList),
		// Non-nil empty slices so empty lists serialize as [] not null.
		"allow_tags": orEmptySlice(p.AllowTags),
		"deny_tags":  orEmptySlice(p.DenyTags),
		// The settings editor sends back what it received, so allow_all has to
		// be in this shape or a Save would silently reset it to false.
		"allow_all": p.AllowAll,
	}
}

// toolEntryMaps converts tool entries to the editor JSON shape, keeping every
// field (including tags) so nothing is lost when the editor writes them back.
func toolEntryMaps(entries []config.ToolEntry) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(entries))
	for _, e := range entries {
		out = append(out, map[string]interface{}{
			"tool":        e.Tool,
			"exact":       orEmptySlice(e.Exact),
			"regex":       e.Regex,
			"regex_array": orEmptySlice(e.RegexArray),
			"tags":        orEmptySlice(e.Tags),
		})
	}
	return out
}

// ttsConfigMap builds the JSON shape of the TTS settings for the editor.
func ttsConfigMap(t config.TTSConfig) map[string]interface{} {
	return map[string]interface{}{
		"model_url":         t.ModelURL,
		"model_name":        t.ModelName,
		"piper_model":       t.PiperModel,
		"provider":          t.Provider,
		"chunk_size":        t.ChunkSize,
		"sanitize_markdown": t.SanitizeMarkdownEnabled(),
		"speed":             t.Speed,
		"safety_delay_ms":   t.SafetyDelayMS,
		"prebuffer_ms":      t.PrebufferMS,
	}
}

// configFullFromRaw builds the same editor JSON shape directly from the raw
// config file contents. It is used when no controller can be built (invalid
// config on disk) so the settings editor still round-trips whatever is in the
// file, letting the user repair it from the web UI.
func configFullFromRaw(raw config.RawConfig) map[string]interface{} {
	out := make(map[string]interface{}, len(raw)+2)

	for _, section := range []string{"agents", "providers", "models", "templates", "mcp_servers", "tool_policy", "tts"} {
		sec, ok := raw[section].(map[string]interface{})
		if !ok || sec == nil {
			sec = map[string]interface{}{}
		}
		if section == "tool_policy" {
			if _, ok := sec["allow_list"]; !ok {
				sec["allow_list"] = []interface{}{}
			}
		}
		out[section] = sec
	}
	if v, ok := raw["disable_tools"]; ok {
		out["disable_tools"] = v
	} else {
		out["disable_tools"] = false
	}
	return out
}

func (s *Server) handleConfigSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	// Decode JSON preserving number types so integers are not forced to float64.
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	var raw map[string]interface{}
	if err := dec.Decode(&raw); err != nil {
		// The body cap installed by authMiddleware surfaces here as a decode
		// error, so an over-cap save must be 413 (not a misleading 400).
		writeBodyError(w, err)
		return
	}

	// Convert json.Number values to the appropriate Go numeric types.
	rawMap := convertNumbers(raw).(map[string]interface{})

	// Validate BEFORE writing: a structurally invalid configuration (e.g. an
	// agent referencing a deleted provider) must never reach disk, otherwise
	// every later request that builds a controller fails and the web UI is
	// bricked until the file is repaired by hand.
	if err := config.ValidateRaw(rawMap); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid configuration: %v", err))
		return
	}

	// Write using the server's own config path rather than a per-session
	// controller's: saving must work even when no controller can currently be
	// built from the on-disk config.
	if err := writeConfigMap(s.configPath, rawMap); err != nil {
		writeInternalError(w, "save config", err)
		return
	}

	// Drop ALL cached controllers so every session rebuilds from the updated
	// configuration; stale controllers would keep serving (and persisting
	// changes from) the previous config. Detach them under the registry lock,
	// close them after releasing it: Close tears down MCP child processes and a
	// TTS engine (ding-c79b784d).
	dropped := s.ctrls.takeAll()
	s.modelCacheMu.Lock()
	// A provider change (base_url, api_key_env, ...) invalidates cached model
	// lists; without this the /api/providers/{name}/models pickers keep
	// serving the old list for up to the cache TTL.
	s.modelCache = make(map[string]modelCacheEntry)
	s.modelCacheMu.Unlock()
	closeUserControllers(dropped)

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

// writeConfigMap writes a generic map as TOML to the given path. It routes
// through the process-level config write lock so full-config saves (e.g.
// Settings Save) cannot interleave with other config writers.
func writeConfigMap(path string, raw map[string]interface{}) error {
	return config.WriteRaw(path, config.RawConfig(raw))
}
