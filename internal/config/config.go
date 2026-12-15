// Package config handles loading and validating zop configuration from TOML files.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"

	_ "embed"
	"github.com/BurntSushi/toml"
	"github.com/peterwwillis/zop/internal/fsutil"
)

// defaultConfigTOML is embedded from configs/default.toml
//
//go:embed configs/default.toml
var defaultConfigTOML string

// AgentConfig defines a named agent that pairs a provider with a model.
type AgentConfig struct {
	Provider             string      `toml:"provider"`
	Model                string      `toml:"model"`
	SystemPrompt         string      `toml:"system_prompt"`
	SystemPromptFile     string      `toml:"system_prompt_file"`
	SystemPromptTemplate string      `toml:"system_prompt_template"`
	Prompt               string      `toml:"prompt"`
	PromptFile           string      `toml:"prompt_file"`
	PromptTemplate       string      `toml:"prompt_template"`
	ToolPolicy           *ToolPolicy `toml:"tool_policy,omitempty"`
	DisableTools         bool        `toml:"disable_tools"`
	Stream               *bool       `toml:"stream"`
}

// Provider engine names admitted by ProviderConfig.Engine. Each name has a
// matching constructor in the provider package's dispatch table; the provider
// package's TestEngineTableMatchesConfig fails if the two drift apart.
const (
	EngineOpenAI     = "openai"
	EngineOpenRouter = "openrouter"
	EngineOllama     = "ollama"
	EngineAnthropic  = "anthropic"
	EngineGoogle     = "google"
	EngineAzure      = "azure"
)

// validEngines is the single source of truth for engine names: config
// validation accepts exactly these and provider dispatch resolves exactly
// these.
var validEngines = map[string]bool{
	EngineOpenAI:     true,
	EngineOpenRouter: true,
	EngineOllama:     true,
	EngineAnthropic:  true,
	EngineGoogle:     true,
	EngineAzure:      true,
}

// ValidEngines returns the accepted engine names in alphabetical order.
func ValidEngines() []string {
	names := make([]string, 0, len(validEngines))
	for name := range validEngines {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// IsValidEngine reports whether engine names a known backend. Matching is
// case-insensitive and ignores surrounding space, exactly like dispatch.
func IsValidEngine(engine string) bool {
	return validEngines[normalizeEngine(engine)]
}

// normalizeEngine lowercases and trims an engine name so validation and
// dispatch agree on what " OpenAI " means.
func normalizeEngine(engine string) string {
	return strings.ToLower(strings.TrimSpace(engine))
}

// ProviderConfig holds connection settings for an AI provider.
type ProviderConfig struct {
	// Engine is the provider backend to use. Valid values are the names
	// returned by ValidEngines(): "openai", "openrouter", "ollama",
	// "anthropic", "google", "azure".
	//
	// If not specified, the engine defaults to the provider's own name, so
	// [providers.ollama] works with no engine line at all. A provider whose
	// name is not itself an engine must set engine explicitly.
	//
	// For plain OpenAI-compatible servers (llama.cpp, llama-swap, vLLM, LM
	// Studio, ...) use "openai" with base_url.
	Engine string `toml:"engine"`
	// APIKeyEnv is the environment variable that contains the API key.
	APIKeyEnv string `toml:"api_key_env"`
	// BaseURL overrides the provider's default API endpoint. For engine
	// "azure" this must be the resource endpoint
	// (https://<resource>.openai.azure.com), without /openai or /v1: the
	// Azure deployment path is appended by the client.
	BaseURL string `toml:"base_url"`
	// APIVersion is the Azure OpenAI api-version query value. Ignored by
	// other engines.
	APIVersion string `toml:"api_version"`
}

// EffectiveEngine returns the engine that will handle requests for the named
// provider: Engine when set, otherwise the provider's own name. Both
// validation and provider dispatch use this so they cannot disagree.
func (p ProviderConfig) EffectiveEngine(providerName string) string {
	if engine := normalizeEngine(p.Engine); engine != "" {
		return engine
	}
	return normalizeEngine(providerName)
}

// Generation defaults applied to models whose config entry leaves the key
// out. Every supported provider API (OpenAI, Anthropic, Gemini) applies these
// same values when a request omits them, so defaulting here keeps the wire
// behaviour users already get while making a 0 in a ModelConfig mean exactly
// "the user asked for 0". Without it a temperature of 0 is indistinguishable
// from an absent key and the deterministic setting is silently dropped.
const (
	DefaultTemperature float32 = 1.0
	DefaultTopP        float32 = 1.0
)

// DefaultTopK is the value an absent top_k decodes to. The provider APIs do
// not agree on a numeric top-k default (Gemini varies it per model), so the
// value that reproduces "unset" is 0, which Gemini accepts as "no top-k
// constraint". It exists so top_k follows the same presence-checked pattern
// as temperature/top_p: an absent key means the provider default behaviour, an
// explicit 0 means the user asked for 0, and the adapter always sends the
// field instead of dropping it through omitempty (ding-712db7d9).
const DefaultTopK int = 0

// ModelConfig describes a model and its generation hyperparameters.
type ModelConfig struct {
	// ModelID is the provider-specific model identifier (e.g. "gpt-4o").
	// Can be a literal model name, or a pattern for matching:
	// - Glob pattern (default): * matches any sequence, ? matches single char
	// - Regex pattern: set MatchMode to "regex"
	ModelID string `toml:"model_id"`
	// MatchMode controls how ModelID is interpreted: "glob" (default) or "regex"
	MatchMode   string  `toml:"match_mode"`
	MaxTokens   int     `toml:"max_tokens"`
	Temperature float32 `toml:"temperature"`
	TopP        float32 `toml:"top_p"`
	// TopK is used by some providers (e.g. Google). 0 means "no top-k
	// constraint", so the adapter must send it rather than treat it as
	// unset; an absent key decodes to DefaultTopK.
	TopK int `toml:"top_k"`
	// RepeatPenalty / frequency_penalty (OpenAI) / repetition_penalty.
	RepeatPenalty float32 `toml:"repeat_penalty"`
	// SystemPrompt defines a model-specific system prompt.
	SystemPrompt         string `toml:"system_prompt"`
	SystemPromptFile     string `toml:"system_prompt_file"`
	SystemPromptTemplate string `toml:"system_prompt_template"`
	// AutoLoaded indicates this model was discovered and added automatically
	// from a provider's model list.
	AutoLoaded bool `toml:"auto_loaded"`
	// Provider is the name of the provider this model was auto-loaded from.
	Provider string `toml:"provider"`
}

// TemplateConfig defines a reusable prompt template.
type TemplateConfig struct {
	SystemPrompt     string   `toml:"system_prompt"`
	SystemPromptFile string   `toml:"system_prompt_file"`
	Prompt           string   `toml:"prompt"`
	PromptFile       string   `toml:"prompt_file"`
	Aliases          []string `toml:"aliases"`
}

// PromptTemplatesConfig holds settings for prompt template rendering.
//
// Prompt templates run with the text an agent or user supplies, so a template
// is untrusted input: it must not be able to read the process environment and
// paste a credential into a prompt. Templates therefore see an .Env map that
// contains only the variables named in AllowedEnv. The list is empty by
// default, so a template that needs a value must declare it here.
type PromptTemplatesConfig struct {
	// AllowedEnv names the environment variables prompt templates may read
	// through {{.Env.NAME}}. Everything else renders as the empty string.
	AllowedEnv []string `toml:"allowed_env"`
}

// TemplateEnvAllowed reports whether prompt templates may read the named
// environment variable. A nil config allows nothing.
func (c *Config) TemplateEnvAllowed(name string) bool {
	if c == nil || name == "" {
		return false
	}
	for _, allowed := range c.PromptTemplates.AllowedEnv {
		if allowed == name {
			return true
		}
	}
	return false
}

// TTSConfig holds settings for text-to-speech output.
type TTSConfig struct {
	ModelURL   string `toml:"model_url"`
	ModelName  string `toml:"model_name"`
	PiperModel string `toml:"piper_model"`
	Provider   string `toml:"provider"`
	ChunkSize  int    `toml:"chunk_size"`
	// SanitizeMarkdown controls whether markdown syntax is stripped before
	// text is spoken. It is a pointer so an unset value can default to true:
	// reading raw markdown characters aloud is almost never wanted.
	SanitizeMarkdown *bool   `toml:"sanitize_markdown"`
	Speed            float32 `toml:"speed"`
	SafetyDelayMS    int     `toml:"safety_delay_ms"`
	PrebufferMS      int     `toml:"prebuffer_ms"`
}

// SanitizeMarkdownEnabled reports whether markdown should be stripped before
// speech. Unset defaults to true.
func (t TTSConfig) SanitizeMarkdownEnabled() bool {
	return t.SanitizeMarkdown == nil || *t.SanitizeMarkdown
}

// Config is the top-level configuration structure.
type Config struct {
	Agents     map[string]AgentConfig     `toml:"agents"`
	Providers  map[string]ProviderConfig  `toml:"providers"`
	Models     map[string]ModelConfig     `toml:"models"`
	Templates  map[string]TemplateConfig  `toml:"templates"`
	MCPServers map[string]MCPServerConfig `toml:"mcp_servers"`
	ToolPolicy ToolPolicy                 `toml:"tool_policy"`

	PromptTemplates PromptTemplatesConfig `toml:"prompt_templates"`
	DisableTools    bool                  `toml:"disable_tools"`
	TTS             TTSConfig             `toml:"tts"`
}

// ToolPolicy defines the allow list, the deny list and the global switch that
// decides which tool calls may run.
//
// The policy has exactly three states. In order of precedence:
//
//  1. AllowAll is true: every tool call is allowed. DenyList is still
//     consulted first, so an explicit deny always blocks, and tag filters have
//     no effect because they only annotate list entries.
//  2. AllowAll is false and AllowList is not empty: only the calls matched by
//     an allow entry (and not matched by a deny entry) are allowed.
//  3. AllowAll is false and AllowList is empty or absent: nothing is allowed.
//
// The shipped default.toml sets AllowAll to false and carries a conservative
// AllowList, so tools work out of the box without falling open.
type ToolPolicy struct {
	AllowList []ToolEntry `toml:"allow_list"`
	DenyList  []ToolEntry `toml:"deny_list"`
	AllowTags []string    `toml:"allow_tags"`
	DenyTags  []string    `toml:"deny_tags"`
	AllowAll  bool        `toml:"allow_all"`
}

// ToolsAllowed reports whether the policy permits any tool call at all. It is
// the single source of truth for "are tools on": an explicit AllowAll or at
// least one AllowList entry. An empty AllowList without AllowAll allows
// nothing, which is the historical safe default kept from the older releases.
func (p ToolPolicy) ToolsAllowed() bool {
	return p.AllowAll || len(p.AllowList) > 0
}

// ToolEntry represents a pattern to match a tool call.
type ToolEntry struct {
	Tool       string   `toml:"tool,omitempty"`
	Exact      []string `toml:"exact,omitempty"`
	Regex      string   `toml:"regex,omitempty"`
	RegexArray []string `toml:"regex_array,omitempty"`
	Tags       []string `toml:"tags,omitempty"`
}

// MCPServerConfig defines an MCP server connection.
type MCPServerConfig struct {
	URL     string   `toml:"url"`
	Command string   `toml:"command"`
	Args    []string `toml:"args"`
}

// RawConfig is the untyped config structure used for editing config files.
// It mirrors the raw TOML structure: top-level keys map to either tables
// (map[string]interface{}) or plain values (strings, ints, arrays, ...), so
// sections like [tts] that contain scalars round-trip without data loss.
type RawConfig map[string]interface{}

// DefaultConfigPath returns the OS-appropriate default config file path.
func DefaultConfigPath() string {
	// Try UserConfigDir first as it's more standard on modern systems.
	if configDir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(configDir, "zop", "config.toml")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "config.toml"
	}
	return filepath.Join(home, ".config", "zop", "config.toml")
}

// LoadZopInstructions reads ZOP.md from the same directory as the config file.
func LoadZopInstructions(configPath string) (string, error) {
	if configPath == "" {
		configPath = DefaultConfigPath()
	}
	dir := filepath.Dir(configPath)
	path := filepath.Join(dir, "ZOP.md")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("reading ZOP.md: %w", err)
	}
	return string(data), nil
}

// Load reads a TOML config file and returns a *Config.
// If path is empty the default path is used; if the file doesn't exist a
// default config file is created and loaded.
func Load(path string) (*Config, error) {
	if path == "" {
		path = DefaultConfigPath()
	}

	if _, err := EnsureConfigFile(path); err != nil {
		return nil, err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config %q: %w", path, err)
	}

	cfg, err := decodeConfigWithDefaults(data)
	if err != nil {
		return nil, err
	}
	// Validate here so every entry point (CLI, web UI, controller) reports a
	// broken config with the exact offending key instead of failing later
	// with an unrelated runtime error.
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config %q: %w", path, err)
	}
	return cfg, nil
}

// decodeConfigWithDefaults parses TOML config data on top of the built-in
// defaults. Merging is replace-per-section, not entry-by-entry: when data
// mentions a section, the whole default map for that section is cleared
// before decoding, so a user file is authoritative for the sections it names
// and no shipped entry from those sections survives. The consequences are
// easy to trip over: overriding [providers] deletes every default provider
// while the default agents survive (validation tolerates those inherited
// agents, so a file that only sets providers still loads), a lone
// [models.gpt4o] entry drops the shipped sampling parameters of that model
// instead of amending them (applyModelGenerationDefaults then re-applies only
// temperature/top_p), and sections the file never mentions keep their
// defaults untouched. Scalars are handled individually: a scalar key the file
// omits keeps its default, one it writes replaces it.
func decodeConfigWithDefaults(data []byte) (*Config, error) {
	cfg, err := defaultConfig()
	if err != nil {
		return nil, err
	}

	var raw map[string]interface{}
	if err := toml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	if _, ok := raw["agents"]; ok {
		cfg.Agents = make(map[string]AgentConfig)
	}
	if _, ok := raw["providers"]; ok {
		cfg.Providers = make(map[string]ProviderConfig)
	}
	if _, ok := raw["models"]; ok {
		cfg.Models = make(map[string]ModelConfig)
	}
	if _, ok := raw["templates"]; ok {
		cfg.Templates = make(map[string]TemplateConfig)
	}
	if _, ok := raw["mcp_servers"]; ok {
		cfg.MCPServers = make(map[string]MCPServerConfig)
	}
	if _, ok := raw["tool_policy"]; ok {
		cfg.ToolPolicy = ToolPolicy{}
	}
	if _, ok := raw["tts"]; ok {
		cfg.TTS = TTSConfig{}
	}
	if _, ok := raw["prompt_templates"]; ok {
		cfg.PromptTemplates = PromptTemplatesConfig{}
	}
	if _, ok := raw["disable_tools"]; ok {
		cfg.DisableTools = false
	}

	if _, err := toml.Decode(string(data), cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	applyModelGenerationDefaults(cfg.Models, raw["models"])

	return cfg, nil
}

// applyModelGenerationDefaults fills temperature, top_p and top_k for the
// models whose TOML entry does not mention them, so that after decoding a zero
// value can only mean the user wrote 0. The presence check has to look at the
// raw table: the typed struct cannot tell an absent key from an explicit 0.
func applyModelGenerationDefaults(models map[string]ModelConfig, rawModels interface{}) {
	table, ok := rawModels.(map[string]interface{})
	if !ok {
		// No [models] section: the entries came wholesale from the shipped
		// defaults, which state their generation parameters explicitly.
		return
	}
	for name, m := range models {
		entry, _ := table[name].(map[string]interface{})
		if _, ok := entry["temperature"]; !ok {
			m.Temperature = DefaultTemperature
		}
		if _, ok := entry["top_p"]; !ok {
			m.TopP = DefaultTopP
		}
		// Today DefaultTopK is 0, so this assignment is the identity; it is
		// here so the presence rule covers top_k too and a future change of
		// the default reaches every model that leaves the key out.
		if _, ok := entry["top_k"]; !ok {
			m.TopK = DefaultTopK
		}
		models[name] = m
	}
}

// DefaultModelConfig returns the ModelConfig for a model that has no entry in
// the config: only the id is known, so the generation parameters carry the
// documented defaults rather than an implicit 0.
func DefaultModelConfig(modelID string) ModelConfig {
	return ModelConfig{
		ModelID:     modelID,
		Temperature: DefaultTemperature,
		TopP:        DefaultTopP,
		TopK:        DefaultTopK,
	}
}

// ValidateRaw validates an untyped raw config map exactly as if it were
// written to disk and loaded back (defaults merged for absent sections).
// Writers of whole config files (e.g. the web UI save endpoint) call this
// BEFORE writing so an invalid configuration never reaches disk.
func ValidateRaw(raw RawConfig) error {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(map[string]interface{}(raw)); err != nil {
		return fmt.Errorf("encoding config: %w", err)
	}
	cfg, err := decodeConfigWithDefaults(buf.Bytes())
	if err != nil {
		return err
	}
	return cfg.Validate()
}

// isEnvVarName reports whether name looks like an environment variable name.
// The allowlist holds exact names, so an entry that cannot be an environment
// variable is a typo that would silently expose nothing.
func isEnvVarName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		switch {
		case r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z'):
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// Validate cross-checks structural references in the config so obvious
// misconfigurations surface at load time instead of as late runtime errors.
// Every message names the offending entry and key.
func (c *Config) Validate() error {
	var errs []string
	// Agents that came wholesale from the embedded defaults are conveniences,
	// not user statements: a file that only overrides [providers] must not be
	// rejected because an unused fallback agent (claude, gemini, ...) points at
	// a provider the user removed. Agents the user actually wrote are checked.
	if !agentsAreBuiltinDefaults(c.Agents) {
		for name, agent := range c.Agents {
			if agent.Provider != "" {
				if _, ok := c.Providers[agent.Provider]; !ok {
					errs = append(errs, fmt.Sprintf("agent %q references undefined provider %q", name, agent.Provider))
				}
			}
			if agent.Model == "" {
				errs = append(errs, fmt.Sprintf("agent %q has no model", name))
			}
		}
	}
	for name, m := range c.Models {
		if m.ModelID == "" {
			errs = append(errs, fmt.Sprintf("model %q has empty model_id", name))
		}
	}
	for name, p := range c.Providers {
		engine := p.EffectiveEngine(name)
		if engine == "" {
			errs = append(errs, fmt.Sprintf("provider %q has no engine", name))
			continue
		}
		if !IsValidEngine(engine) {
			if p.Engine == "" {
				errs = append(errs, fmt.Sprintf("provider %q has no engine and its name is not a known engine, so the engine cannot be inferred; set engine to one of: %s",
					name, strings.Join(ValidEngines(), ", ")))
			} else {
				errs = append(errs, fmt.Sprintf("provider %q has unknown engine %q (valid engines: %s)",
					name, p.Engine, strings.Join(ValidEngines(), ", ")))
			}
		}
	}
	for name, s := range c.MCPServers {
		if s.URL == "" && s.Command == "" {
			errs = append(errs, fmt.Sprintf("mcp server %q has neither url nor command", name))
		}
	}
	for _, allowed := range c.PromptTemplates.AllowedEnv {
		if !isEnvVarName(allowed) {
			errs = append(errs, fmt.Sprintf("prompt_templates.allowed_env entry %q is not an environment variable name", allowed))
		}
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// agentsAreBuiltinDefaults reports whether agents is exactly the built-in
// default agent set, i.e. the loaded file had no [agents] section and the
// entries were inherited rather than written by the user.
func agentsAreBuiltinDefaults(agents map[string]AgentConfig) bool {
	defaults, err := defaultConfig()
	if err != nil || len(defaults.Agents) != len(agents) {
		return false
	}
	for name, want := range defaults.Agents {
		got, ok := agents[name]
		if !ok || !reflect.DeepEqual(got, want) {
			return false
		}
	}
	return true
}

// GetAgent returns the AgentConfig for the named agent.
func (c *Config) GetAgent(name string) (AgentConfig, error) {
	if name == "" || name == "default" {
		if a, ok := c.Agents["default"]; ok {
			return a, nil
		}
		// Fallback to first agent found (sorted)
		names := c.SortedAgentNames()
		if len(names) > 0 {
			return c.Agents[names[0]], nil
		}
		if name == "" {
			name = "default"
		}
	}
	a, ok := c.Agents[name]
	if !ok {
		return AgentConfig{}, fmt.Errorf("agent %q not found in config", name)
	}
	return a, nil
}

// SortedAgentNames returns agent names in alphabetical order.
func (c *Config) SortedAgentNames() []string {
	keys := make([]string, 0, len(c.Agents))
	for k := range c.Agents {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// GetProvider returns the ProviderConfig for the named provider.
func (c *Config) GetProvider(name string) (ProviderConfig, error) {
	p, ok := c.Providers[name]
	if !ok {
		return ProviderConfig{}, fmt.Errorf("provider %q not found in config", name)
	}
	return p, nil
}

// GetModel returns the ModelConfig for the named model.
func (c *Config) GetModel(name string) (ModelConfig, error) {
	m, ok := c.Models[name]
	if !ok {
		return ModelConfig{}, fmt.Errorf("model %q not found in config", name)
	}
	return m, nil
}

// ResolveModel resolves a model config entry name to a ModelConfig with the actual ModelID
// determined by matching against available provider models.
// If availableModels is provided and the model entry exists, it tries pattern matching.
// If no model entry exists in config, it creates a ModelConfig with modelName as the ModelID.
// If that fails, it uses the model entry name as a literal ModelID.
func (c *Config) ResolveModel(modelName string, availableModels []string) (ModelConfig, error) {
	m, err := c.GetModel(modelName)
	if err != nil {
		// Model entry not found in config; treat modelName as the literal ModelID
		return DefaultModelConfig(modelName), nil
	}

	// If no available models, return as-is
	if len(availableModels) == 0 {
		return m, nil
	}

	// Try to match model entry name against available models first
	// (this handles the case where user put the actual model name in model_id)
	for _, avail := range availableModels {
		if avail == m.ModelID {
			return m, nil
		}
	}

	// Determine matching mode
	mode := strings.ToLower(m.MatchMode)
	if mode == "" {
		// Auto-detect: only treat as regex if has explicit regex metacharacters not valid in glob
		if strings.ContainsAny(m.ModelID, "(){}|^$+") {
			mode = "regex"
		} else {
			mode = "glob" // default to glob
		}
	}

	var matched string
	if mode == "regex" {
		// Regex matching
		re, err := regexp.Compile(m.ModelID)
		if err != nil {
			// Invalid regex, skip pattern matching
		} else {
			for _, avail := range availableModels {
				if re.MatchString(avail) {
					matched = avail
					break
				}
			}
		}
	} else {
		// Glob matching (default)
		pattern := globToRegex(m.ModelID)
		re, err := regexp.Compile(pattern)
		if err != nil {
			// Invalid glob pattern, skip pattern matching
		} else {
			for _, avail := range availableModels {
				if re.MatchString(avail) {
					matched = avail
					break
				}
			}
		}
	}

	if matched != "" {
		m.ModelID = matched
	}

	return m, nil
}

// globToRegex converts a glob pattern to a regex pattern
func globToRegex(pattern string) string {
	var buf strings.Builder
	buf.WriteString("^")
	for _, c := range pattern {
		switch c {
		case '*':
			buf.WriteString(".*")
		case '?':
			buf.WriteString(".")
		case '.', '+', '^', '$', '(', ')', '[', ']', '{', '}', '\\', '|':
			buf.WriteString("\\")
			buf.WriteRune(c)
		default:
			buf.WriteRune(c)
		}
	}
	buf.WriteString("$")
	return buf.String()
}

// GetModelMatching returns a ModelConfig by matching against available models.
// It first checks for an exact match, then tries regex matching against model IDs.
// The modelName parameter is used to find a config entry; availableModels is used for regex matching.
// Deprecated: Use ResolveModel instead.
func (c *Config) GetModelMatching(modelName string, availableModels []string) (ModelConfig, error) {
	return c.ResolveModel(modelName, availableModels)
}

// GetTemplate returns the TemplateConfig for the named template or alias.
func (c *Config) GetTemplate(name string) (TemplateConfig, error) {
	if t, ok := c.Templates[name]; ok {
		return t, nil
	}
	for _, t := range c.Templates {
		for _, alias := range t.Aliases {
			if alias == name {
				return t, nil
			}
		}
	}
	return TemplateConfig{}, fmt.Errorf("template or alias %q not found", name)
}

// GetTemplateNames returns all template names and their aliases.
func (c *Config) GetTemplateNames() map[string][]string {
	result := make(map[string][]string)
	for name, t := range c.Templates {
		result[name] = t.Aliases
	}
	return result
}

// APIKey resolves the API key for p from the environment.
func (p ProviderConfig) APIKey() string {
	if p.APIKeyEnv == "" {
		return ""
	}
	return os.Getenv(p.APIKeyEnv)
}

// defaultConfig returns a Config pre-populated with sensible defaults so the
// tool is usable without any config file.
func defaultConfig() (*Config, error) {
	cfg := &Config{}
	if _, err := toml.Decode(defaultConfigTOML, cfg); err != nil {
		return nil, fmt.Errorf("parsing default config: %w", err)
	}
	return cfg, nil
}

// EnsureConfigFile ensures a config file exists on disk and returns its path.
func EnsureConfigFile(path string) (string, error) {
	if path == "" {
		path = DefaultConfigPath()
	}
	if _, err := os.Stat(path); err == nil {
		return path, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("checking config %q: %w", path, err)
	}

	if err := writeDefaultConfig(path); err != nil {
		return "", err
	}
	return path, nil
}

// LoadRaw reads the config file into an untyped structure for editing.
func LoadRaw(path string) (RawConfig, error) {
	path, err := EnsureConfigFile(path)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config %q: %w", path, err)
	}

	raw := make(RawConfig)
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return nil, fmt.Errorf("parsing config %q: %w", path, err)
	}

	ensureSection(raw, "agents")
	ensureSection(raw, "providers")
	ensureSection(raw, "models")
	ensureSection(raw, "templates")
	ensureSection(raw, "mcp_servers")
	ensureSection(raw, "tool_policy")

	return raw, nil
}

// EnsureSection returns the named section as a mutable table, creating it
// when missing. The returned map aliases the underlying config so mutations
// are persisted by WriteRaw.
func (r RawConfig) EnsureSection(name string) map[string]interface{} {
	sec, ok := r[name].(map[string]interface{})
	if !ok || sec == nil {
		sec = make(map[string]interface{})
		r[name] = sec
	}
	return sec
}

// SectionTable returns the table-valued entries of a section keyed by entry
// name. The returned entry maps alias the underlying config, so mutations to
// them are persisted by WriteRaw; adding or removing entries requires going
// through the aliased section (see EnsureSection). ok is false when the
// section is missing, not a table, or contains no sub-tables.
func (r RawConfig) SectionTable(section string) (map[string]map[string]interface{}, bool) {
	sec, ok := r[section].(map[string]interface{})
	if !ok {
		return nil, false
	}
	entries := make(map[string]map[string]interface{})
	for name, val := range sec {
		if entry, ok := val.(map[string]interface{}); ok {
			entries[name] = entry
		}
	}
	return entries, len(entries) > 0
}

// configWriteMu serializes config writes within this process. Scope is
// single-process/single-host: all writers (full WriteRaw replacements and
// UpdateRaw load-mutate-save cycles) take this lock, so concurrent web users
// saving settings cannot interleave or lose each other's updates.
var configWriteMu sync.Mutex

// WriteRaw writes an untyped config structure back to disk. The write is
// serialized against other writers in this process and the file contents are
// replaced atomically.
func WriteRaw(path string, raw RawConfig) error {
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	return writeRawLocked(path, raw)
}

// writeRawLocked encodes raw as TOML and atomically replaces path; caller
// must hold configWriteMu.
func writeRawLocked(path string, raw RawConfig) error {
	if path == "" {
		path = DefaultConfigPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("creating config dir: %w", err)
	}

	var buf bytes.Buffer
	encoder := toml.NewEncoder(&buf)
	if err := encoder.Encode(raw); err != nil {
		return fmt.Errorf("encoding config %q: %w", path, err)
	}
	return fsutil.WriteFileAtomic(path, buf.Bytes(), 0600)
}

// UpdateRaw atomically applies fn to the raw config at path: the entire
// load-mutate-save cycle runs under the process-level config write lock so
// concurrent updaters (e.g. two web users changing different settings)
// cannot lose each other's changes. fn may mutate raw in place; if it
// returns an error nothing is written.
func UpdateRaw(path string, fn func(raw RawConfig) error) error {
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	raw, err := LoadRaw(path)
	if err != nil {
		return err
	}
	if err := fn(raw); err != nil {
		return err
	}
	return writeRawLocked(path, raw)
}

func ensureSection(raw RawConfig, name string) {
	if _, ok := raw[name]; !ok {
		raw[name] = make(map[string]interface{})
	}
}

func writeDefaultConfig(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("creating config dir: %w", err)
	}
	if err := fsutil.WriteFileAtomic(path, []byte(defaultConfigTOML), 0600); err != nil {
		return fmt.Errorf("writing default config %q: %w", path, err)
	}
	return nil
}
