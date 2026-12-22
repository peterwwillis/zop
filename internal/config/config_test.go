package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaultConfig(t *testing.T) {
	path := tempConfigPath(t)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	assert.NotNil(t, cfg)
	assert.Contains(t, cfg.Agents, "default")
	assert.Contains(t, cfg.Providers, "openai")
	assert.Contains(t, cfg.Models, "gpt4o")
	_, err = os.Stat(path)
	require.NoError(t, err)
}

func TestLoadTOML(t *testing.T) {
	content := `
[agents.myagent]
provider = "openai"
model    = "gpt4o"
system_prompt = "Be concise."

[providers.openai]
api_key_env = "OPENAI_API_KEY"

[models.gpt4o]
model_id    = "gpt-4o"
max_tokens  = 2048
temperature = 0.7
top_p       = 1.0
system_prompt = "You are a test model."
`
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))

	cfg, err := config.Load(path)
	require.NoError(t, err)

	agent, err := cfg.GetAgent("myagent")
	require.NoError(t, err)
	assert.Equal(t, "openai", agent.Provider)
	assert.Equal(t, "gpt4o", agent.Model)
	assert.Equal(t, "Be concise.", agent.SystemPrompt)

	model, err := cfg.GetModel("gpt4o")
	require.NoError(t, err)
	assert.Equal(t, "gpt-4o", model.ModelID)
	assert.Equal(t, 2048, model.MaxTokens)
	assert.InDelta(t, 0.7, model.Temperature, 0.001)
	assert.Equal(t, "You are a test model.", model.SystemPrompt)
}

func TestLoadMCPConfig(t *testing.T) {
	content := `
[mcp_servers.test-stdio]
command = "echo"
args = ["hello"]

[mcp_servers.test-sse]
url = "http://localhost:8080/sse"
`
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))

	cfg, err := config.Load(path)
	require.NoError(t, err)

	assert.Contains(t, cfg.MCPServers, "test-stdio")
	assert.Equal(t, "echo", cfg.MCPServers["test-stdio"].Command)
	assert.Equal(t, []string{"hello"}, cfg.MCPServers["test-stdio"].Args)

	assert.Contains(t, cfg.MCPServers, "test-sse")
	assert.Equal(t, "http://localhost:8080/sse", cfg.MCPServers["test-sse"].URL)
}

func TestGetAgentNotFound(t *testing.T) {
	cfg, err := config.Load(tempConfigPath(t))
	require.NoError(t, err)
	_, err = cfg.GetAgent("nonexistent")
	assert.Error(t, err)
}

func TestGetModelNotFound(t *testing.T) {
	cfg, err := config.Load(tempConfigPath(t))
	require.NoError(t, err)
	_, err = cfg.GetModel("nonexistent")
	assert.Error(t, err)
}

func TestProviderAPIKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key-123")
	cfg, err := config.Load(tempConfigPath(t))
	require.NoError(t, err)
	p, err := cfg.GetProvider("openai")
	require.NoError(t, err)
	assert.Equal(t, "test-key-123", p.APIKey())
}

func TestProviderEngineConfig(t *testing.T) {
	content := `
[agents.ollama]
provider = "ollama"
model = "llama3"

[providers.custom-openai]
engine = "openai"
api_key_env = "CUSTOM_KEY"
base_url = "https://custom.example.com/v1"

[providers.azure]
engine = "azure"
api_key_env = "AZURE_KEY"
base_url = "https://my-resource.openai.azure.com"
api_version = "2024-02-01"

[providers.ollama]
base_url = "http://localhost:11434/v1"

[providers.explicit-ollama]
engine = "openai"
base_url = "http://localhost:11434/v1"
`
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))

	cfg, err := config.Load(path)
	require.NoError(t, err)

	// Test custom provider with explicit engine
	p, err := cfg.GetProvider("custom-openai")
	require.NoError(t, err)
	assert.Equal(t, "openai", p.Engine)
	assert.Equal(t, "https://custom.example.com/v1", p.BaseURL)

	// Test Azure provider
	p, err = cfg.GetProvider("azure")
	require.NoError(t, err)
	assert.Equal(t, "azure", p.Engine)
	assert.Equal(t, "2024-02-01", p.APIVersion)

	// Test provider without engine: the provider name itself is the engine.
	p, err = cfg.GetProvider("ollama")
	require.NoError(t, err)
	assert.Equal(t, "", p.Engine)
	assert.Equal(t, "ollama", p.EffectiveEngine("ollama"))
	assert.Equal(t, "http://localhost:11434/v1", p.BaseURL)

	p, err = cfg.GetProvider("explicit-ollama")
	require.NoError(t, err)
	assert.Equal(t, "openai", p.Engine)
}

// TestValidateAcceptsEveryValidEngine guards the ticket regression where the
// settings editor rejected engine values the CLI runs fine with (ollama,
// openrouter, azure). The dispatch side of the same table is asserted in
// internal/provider.TestEngineTableMatchesConfig.
func TestValidateAcceptsEveryValidEngine(t *testing.T) {
	engines := config.ValidEngines()
	require.NotEmpty(t, engines)
	assert.Equal(t, []string{"anthropic", "azure", "google", "ollama", "openai", "openrouter"}, engines)

	for _, engine := range engines {
		t.Run(engine, func(t *testing.T) {
			cfg := &config.Config{
				Providers: map[string]config.ProviderConfig{"p": {Engine: engine}},
			}
			require.NoError(t, cfg.Validate(), "engine %q must validate", engine)
			assert.True(t, config.IsValidEngine(engine))
		})
	}
}

// TestValidateEngineCaseAndSpaceInsensitive: dispatch lowercases the engine,
// so validation must accept the same spellings.
func TestValidateEngineCaseAndSpaceInsensitive(t *testing.T) {
	cfg := &config.Config{
		Providers: map[string]config.ProviderConfig{"p": {Engine: " OLLAMA "}},
	}
	require.NoError(t, cfg.Validate())
	assert.Equal(t, "ollama", cfg.Providers["p"].EffectiveEngine("p"))
}

// TestValidateRawAcceptsOpenAICompatibleEngines is the web-save regression:
// the settings editor refused ollama/openrouter/azure configs that the CLI
// accepts.
func TestValidateRawAcceptsOpenAICompatibleEngines(t *testing.T) {
	raw := config.RawConfig{
		"agents": map[string]interface{}{
			"default": map[string]interface{}{"provider": "ollama", "model": "llama3"},
		},
		"providers": map[string]interface{}{
			"ollama":     map[string]interface{}{"engine": "ollama", "base_url": "http://localhost:11434/v1"},
			"openrouter": map[string]interface{}{"engine": "openrouter", "api_key_env": "OPENROUTER_API_KEY"},
			"azure":      map[string]interface{}{"engine": "azure", "base_url": "https://r.openai.azure.com", "api_version": "2024-02-01"},
		},
	}
	require.NoError(t, config.ValidateRaw(raw))
}

func TestValidateRawRejectsUnknownEngine(t *testing.T) {
	raw := config.RawConfig{
		"providers": map[string]interface{}{
			"bad": map[string]interface{}{"engine": "gpt-9000"},
		},
	}
	err := config.ValidateRaw(raw)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `provider "bad" has unknown engine "gpt-9000"`)
}

// TestEffectiveEngine documents how an omitted engine resolves.
func TestEffectiveEngine(t *testing.T) {
	p := config.ProviderConfig{Engine: "Anthropic"}
	assert.Equal(t, "anthropic", p.EffectiveEngine("my-claude"))

	p = config.ProviderConfig{}
	assert.Equal(t, "ollama", p.EffectiveEngine("Ollama"))
}

// TestLoadRejectsStructurallyBrokenConfig is the ticket regression for
// config.Load never validating: broken configs used to load and fail later
// with an unrelated runtime error.
func TestLoadRejectsStructurallyBrokenConfig(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "agent references missing provider",
			content: "[agents.default]\nprovider = \"ghost\"\nmodel = \"gpt4o\"\n",
			want:    `agent "default" references undefined provider "ghost"`,
		},
		{
			name:    "agent has no model",
			content: "[agents.default]\nprovider = \"openai\"\n",
			want:    `agent "default" has no model`,
		},
		{
			name:    "model has empty model_id",
			content: "[models.empty]\ntemperature = 0.5\n",
			want:    `model "empty" has empty model_id`,
		},
		{
			name:    "mcp server without url or command",
			content: "[mcp_servers.dead]\nargs = [\"x\"]\n",
			want:    `mcp server "dead" has neither url nor command`,
		},
		{
			name:    "unknown engine",
			content: "[providers.p]\nengine = \"nope\"\n",
			want:    `provider "p" has unknown engine "nope"`,
		},
		{
			name:    "provider name is not an engine and engine is omitted",
			content: "[providers.my-local]\nbase_url = \"http://localhost:1234/v1\"\n",
			want:    `provider "my-local" has no engine and its name is not a known engine`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			require.NoError(t, os.WriteFile(path, []byte(tc.content), 0600))

			_, err := config.Load(path)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, err.Error(), "invalid config")
		})
	}
}

// TestDefaultConfigValidates keeps the shipped default.toml loadable now that
// Load validates: a stricter check must not break the out-of-the-box config.
func TestDefaultConfigValidates(t *testing.T) {
	path := tempConfigPath(t)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.NoError(t, cfg.Validate())
}

// TestLoadToleratesInheritedDefaultAgents: a file that overrides only
// [providers] keeps the built-in fallback agents, whose providers may no
// longer exist. Those inherited agents are conveniences, so they must not
// reject the config; agents the user writes are still checked.
func TestLoadToleratesInheritedDefaultAgents(t *testing.T) {
	content := `
[providers.openai]
api_key_env = "MY_OPENAI_KEY"
`
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))

	cfg, err := config.Load(path)
	require.NoError(t, err)
	assert.Equal(t, "MY_OPENAI_KEY", cfg.Providers["openai"].APIKeyEnv)

	// A user-written agent that points at a provider the file does not define
	// is still an error, even when providers were overridden the same way.
	path2 := filepath.Join(t.TempDir(), "config.toml")
	broken := "[agents.default]\nprovider = \"openai\"\nmodel = \"gpt4o\"\n\n[providers.my-local]\nengine = \"openai\"\nbase_url = \"http://localhost:1234/v1\"\n"
	require.NoError(t, os.WriteFile(path2, []byte(broken), 0600))
	_, err = config.Load(path2)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `agent "default" references undefined provider "openai"`)
}

func TestLoadDisableToolsConfig(t *testing.T) {
	content := `
disable_tools = true
[agents.test]
provider = "openai"
model = "gpt4o"
disable_tools = false
`
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))

	cfg, err := config.Load(path)
	require.NoError(t, err)

	assert.True(t, cfg.DisableTools)
	assert.False(t, cfg.Agents["test"].DisableTools)
}

func TestGetAgentDefaultFallback(t *testing.T) {
	content := `
[agents.z-agent]
provider = "openai"
model = "gpt4o"

[agents.a-agent]
provider = "anthropic"
model = "claude-sonnet"
`
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))

	cfg, err := config.Load(path)
	require.NoError(t, err)

	// Should fallback to a-agent (first sorted)
	a, err := cfg.GetAgent("")
	require.NoError(t, err)
	assert.Equal(t, "anthropic", a.Provider)

	a, err = cfg.GetAgent("default")
	require.NoError(t, err)
	assert.Equal(t, "anthropic", a.Provider)
}

func TestLoadZopInstructions(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")
	zopPath := filepath.Join(dir, "ZOP.md")
	content := "Test instructions"
	require.NoError(t, os.WriteFile(zopPath, []byte(content), 0600))

	got, err := config.LoadZopInstructions(configPath)
	require.NoError(t, err)
	assert.Equal(t, content, got)

	// Test missing file
	got, err = config.LoadZopInstructions(filepath.Join(dir, "nonexistent", "config.toml"))
	require.NoError(t, err)
	assert.Empty(t, got)
}

func tempConfigPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "config.toml")
}

func TestGetTemplate(t *testing.T) {
	cfg := &config.Config{
		Templates: map[string]config.TemplateConfig{
			"shell": {
				Prompt:  "Execute: {{.Input}}",
				Aliases: []string{"sh"},
			},
			"code": {
				Prompt:  "Code: {{.Input}}",
				Aliases: []string{"c"},
			},
		},
	}

	t.Run("template by name", func(t *testing.T) {
		tpl, err := cfg.GetTemplate("shell")
		require.NoError(t, err)
		assert.Equal(t, "Execute: {{.Input}}", tpl.Prompt)
	})

	t.Run("template by alias", func(t *testing.T) {
		tpl, err := cfg.GetTemplate("sh")
		require.NoError(t, err)
		assert.Equal(t, "Execute: {{.Input}}", tpl.Prompt)
	})

	t.Run("template by second alias", func(t *testing.T) {
		tpl, err := cfg.GetTemplate("c")
		require.NoError(t, err)
		assert.Equal(t, "Code: {{.Input}}", tpl.Prompt)
	})

	t.Run("template not found", func(t *testing.T) {
		_, err := cfg.GetTemplate("nonexistent")
		assert.Error(t, err)
	})
}

func TestGetTemplateNames(t *testing.T) {
	cfg := &config.Config{
		Templates: map[string]config.TemplateConfig{
			"shell": {
				Prompt:  "Execute: {{.Input}}",
				Aliases: []string{"sh", "exec"},
			},
			"code": {
				Prompt:  "Code: {{.Input}}",
				Aliases: []string{"c"},
			},
		},
	}

	names := cfg.GetTemplateNames()
	assert.Contains(t, names, "shell")
	assert.Contains(t, names["shell"], "sh")
	assert.Contains(t, names["shell"], "exec")
	assert.Contains(t, names, "code")
	assert.Contains(t, names["code"], "c")
}

func TestResolveModel(t *testing.T) {
	t.Run("exact match returns original ModelID", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"gpt4o": {ModelID: "gpt-4o"},
			},
		}
		m, err := cfg.ResolveModel("gpt4o", []string{"gpt-4o", "gpt-4o-mini"})
		require.NoError(t, err)
		assert.Equal(t, "gpt-4o", m.ModelID)
	})

	t.Run("glob match replaces ModelID", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"fast": {ModelID: "*Llama-3.2-1B*"},
			},
		}
		available := []string{"Llama-3.2-1B-Instruct-GGUF:UD-Q4_K_XL"}
		m, err := cfg.ResolveModel("fast", available)
		require.NoError(t, err)
		assert.Equal(t, "Llama-3.2-1B-Instruct-GGUF:UD-Q4_K_XL", m.ModelID)
	})

	t.Run("glob match with star at start - treated as literal in glob mode", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"fast": {ModelID: ".*Llama-3.2-1B-Instruct-GGUF:UD-Q4_K_XL"},
			},
		}
		available := []string{"Llama-3.2-1B-Instruct-GGUF:UD-Q4_K_XL"}
		m, err := cfg.ResolveModel("fast", available)
		require.NoError(t, err)
		// Auto-detected as regex, but doesn't match; keeps model_id as-is
		assert.Equal(t, ".*Llama-3.2-1B-Instruct-GGUF:UD-Q4_K_XL", m.ModelID)
	})

	t.Run("glob match with explicit glob mode", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"fast": {ModelID: "*Llama*", MatchMode: "glob"},
			},
		}
		available := []string{"Llama-3.2-1B-Instruct-GGUF:UD-Q4_K_XL", "gpt-4o"}
		m, err := cfg.ResolveModel("fast", available)
		require.NoError(t, err)
		assert.Equal(t, "Llama-3.2-1B-Instruct-GGUF:UD-Q4_K_XL", m.ModelID)
	})

	t.Run("regex match with explicit regex mode", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"fast": {ModelID: ".*Llama-3\\.2-1B.*", MatchMode: "regex"},
			},
		}
		available := []string{"Llama-3.2-1B-Instruct-GGUF:UD-Q4_K_XL"}
		m, err := cfg.ResolveModel("fast", available)
		require.NoError(t, err)
		assert.Equal(t, "Llama-3.2-1B-Instruct-GGUF:UD-Q4_K_XL", m.ModelID)
	})

	t.Run("glob no match falls back to fuzzy match", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"fast": {ModelID: "gpt-*"},
			},
		}
		available := []string{"llama-3.2-1b"}
		m, err := cfg.ResolveModel("fast", available)
		require.NoError(t, err)
		// Glob doesn't match, keeps model_id as-is
		assert.Equal(t, "gpt-*", m.ModelID)
	})

	t.Run("glob with similar but non-matching pattern keeps model_id as-is", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"llama3.2:1b": {ModelID: "*Llama-3.2-1B*"},
			},
		}
		available := []string{
			"library_llama3.2_latest",
			"mradermacher_DeepSWE-Preview-i1-GGUF_Q4_K_M",
			"bartowski_ai21labs_AI21-Jamba2-3B-GGUF_latest",
		}
		m, err := cfg.ResolveModel("llama3.2:1b", available)
		require.NoError(t, err)
		// Glob doesn't match, keeps model_id as-is
		assert.Equal(t, "*Llama-3.2-1B*", m.ModelID)
	})

	t.Run("regex no match keeps model_id as-is", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"fast": {ModelID: "gpt-.*", MatchMode: "regex"},
			},
		}
		available := []string{"llama-3.2-1b"}
		m, err := cfg.ResolveModel("fast", available)
		require.NoError(t, err)
		// Regex doesn't match, keeps model_id as-is
		assert.Equal(t, "gpt-.*", m.ModelID)
	})

	t.Run("invalid glob returns model entry name", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"fast": {ModelID: "[invalid"},
			},
		}
		available := []string{"gpt-4o"}
		m, err := cfg.ResolveModel("fast", available)
		require.NoError(t, err)
		// Invalid glob keeps model_id as-is (since we don't fall back)
		assert.Equal(t, "[invalid", m.ModelID)
	})

	t.Run("empty available models returns entry name when pattern provided", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"fast": {ModelID: "*"},
			},
		}
		m, err := cfg.ResolveModel("fast", []string{})
		require.NoError(t, err)
		// With empty models, returns pattern as-is (can't determine if it matches)
		assert.Equal(t, "*", m.ModelID)
	})

	t.Run("multiple available models uses first match", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"gpt": {ModelID: "gpt-*"},
			},
		}
		available := []string{"gpt-3.5-turbo", "gpt-4o", "claude-3"}
		m, err := cfg.ResolveModel("gpt", available)
		require.NoError(t, err)
		assert.Equal(t, "gpt-3.5-turbo", m.ModelID)
	})

	t.Run("model not in config uses modelName as ModelID", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"gpt4o": {ModelID: "gpt-4o"},
			},
		}
		available := []string{"gpt-4o", "gpt-4o-mini"}
		m, err := cfg.ResolveModel("ls/qwen3.5:4b", available)
		require.NoError(t, err)
		assert.Equal(t, "ls/qwen3.5:4b", m.ModelID)
	})

	t.Run("glob question mark matches single char", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"test": {ModelID: "model-?"},
			},
		}
		available := []string{"model-a", "model-12", "model-abc"}
		m, err := cfg.ResolveModel("test", available)
		require.NoError(t, err)
		assert.Equal(t, "model-a", m.ModelID)
	})

	t.Run("glob with no match falls back to entry name", func(t *testing.T) {
		cfg := &config.Config{
			Models: map[string]config.ModelConfig{
				"my-model": {ModelID: "*nonexistent*"},
			},
		}
		available := []string{"gpt-4o", "claude-3"}
		m, err := cfg.ResolveModel("my-model", available)
		require.NoError(t, err)
		// Glob doesn't match, keeps model_id as-is
		assert.Equal(t, "*nonexistent*", m.ModelID)
	})
}

// TestLoadRawOnDefaultConfig is the regression test for H9: the shipped
// default.toml contains scalar-valued sections ([tts] speed = 1.0) that the
// old triple-nested RawConfig could not decode, breaking `zop config` and
// web persistence out of the box.
func TestLoadRawOnDefaultConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if _, err := config.EnsureConfigFile(path); err != nil {
		t.Fatalf("EnsureConfigFile: %v", err)
	}
	raw, err := config.LoadRaw(path)
	if err != nil {
		t.Fatalf("LoadRaw on default config failed: %v", err)
	}
	if len(raw) == 0 {
		t.Fatal("LoadRaw returned empty config")
	}
}

func TestRawConfigLosslessRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if _, err := config.EnsureConfigFile(path); err != nil {
		t.Fatalf("EnsureConfigFile: %v", err)
	}

	raw, err := config.LoadRaw(path)
	if err != nil {
		t.Fatalf("LoadRaw: %v", err)
	}

	// Mutate an agent field through the section helpers.
	agents := raw.EnsureSection("agents")
	acfg, ok := agents["default"].(map[string]interface{})
	if !ok {
		t.Fatalf("default agent missing or not a table: %T", agents["default"])
	}
	acfg["model"] = "mutated-model"
	agents["default"] = acfg

	if err := config.WriteRaw(path, raw); err != nil {
		t.Fatalf("WriteRaw: %v", err)
	}

	// The typed config must still load (valid TOML)...
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("reloading written config: %v", err)
	}
	agent, err := cfg.GetAgent("default")
	if err != nil {
		t.Fatalf("GetAgent after write: %v", err)
	}
	if agent.Model != "mutated-model" {
		t.Errorf("agent.model = %q, want mutated-model", agent.Model)
	}
	// ...and unrelated sections must survive untouched.
	if cfg.TTS.Speed != 1.0 {
		t.Errorf("[tts] speed lost during round trip: got %v, want 1.0", cfg.TTS.Speed)
	}
	if len(cfg.Models) == 0 {
		t.Error("[models] entries lost during round trip")
	}
	if len(cfg.Templates) == 0 {
		t.Error("[templates] entries lost during round trip")
	}
}

func TestSectionTable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `
disable_tools = true

[tts]
speed = 1.5

[agents.alpha]
model = "m1"

[agents.beta]
model = "m2"
`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := config.LoadRaw(path)
	if err != nil {
		t.Fatalf("LoadRaw with scalars and arrays: %v", err)
	}

	entries, ok := raw.SectionTable("agents")
	if !ok || len(entries) != 2 {
		t.Fatalf("SectionTable(agents) = %v, %v; want 2 entries", entries, ok)
	}
	if entries["alpha"]["model"] != "m1" {
		t.Errorf("alpha.model = %v, want m1", entries["alpha"]["model"])
	}

	// Scalar-valued sections are not tables of entries.
	if _, ok := raw.SectionTable("tts"); ok {
		t.Error("SectionTable([tts]) should be false for a scalar section")
	}

	// Top-level scalars survive a rewrite.
	if err := config.WriteRaw(path, raw); err != nil {
		t.Fatalf("WriteRaw: %v", err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "disable_tools") || !strings.Contains(string(data), "[tts]") {
		t.Errorf("top-level scalar keys lost on rewrite:\n%s", data)
	}
}

// A model entry that leaves temperature/top_p out takes the documented
// defaults, so a 0 in a ModelConfig can only mean "the user wrote 0" and
// providers can send it instead of dropping it (ding-5743dac9).
func TestModelGenerationDefaults(t *testing.T) {
	content := `
[providers.openai]
engine = "openai"

[models.absent]
model_id = "gpt-4o"

[models.zero]
model_id    = "gpt-4o"
temperature = 0.0
top_p       = 0.0

[models.partial]
model_id    = "gpt-4o"
temperature = 0.0
`
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))

	cfg, err := config.Load(path)
	require.NoError(t, err)

	absent, err := cfg.GetModel("absent")
	require.NoError(t, err)
	assert.InDelta(t, config.DefaultTemperature, absent.Temperature, 0.0001,
		"absent temperature must default, not decode as 0")
	assert.InDelta(t, config.DefaultTopP, absent.TopP, 0.0001,
		"absent top_p must default, not decode as 0")

	zero, err := cfg.GetModel("zero")
	require.NoError(t, err)
	assert.InDelta(t, 0.0, zero.Temperature, 0.0001, "explicit 0 must survive decoding")
	assert.InDelta(t, 0.0, zero.TopP, 0.0001, "explicit 0 must survive decoding")

	partial, err := cfg.GetModel("partial")
	require.NoError(t, err)
	assert.InDelta(t, 0.0, partial.Temperature, 0.0001, "explicit 0 must survive decoding")
	assert.InDelta(t, config.DefaultTopP, partial.TopP, 0.0001,
		"only the key that is absent gets the default")
}

// Shimmed defaults: a config without a [models] section keeps the shipped
// default models untouched, including their non-1.0 sampling parameters.
func TestDefaultModelsKeepTheirSamplingParams(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte("[providers.openai]\nengine = \"openai\"\n"), 0600))

	cfg, err := config.Load(path)
	require.NoError(t, err)

	llama, err := cfg.GetModel("llama3")
	require.NoError(t, err)
	assert.InDelta(t, 0.8, llama.Temperature, 0.0001)
	assert.InDelta(t, 0.95, llama.TopP, 0.0001)
}

// A model named only on the command line has no config entry; it must carry
// the defaults rather than an implicit 0.
func TestResolveModelFallbackUsesGenerationDefaults(t *testing.T) {
	cfg := &config.Config{}

	m, err := cfg.ResolveModel("literal-model-name", []string{"literal-model-name"})
	require.NoError(t, err)
	assert.Equal(t, "literal-model-name", m.ModelID)
	assert.InDelta(t, config.DefaultTemperature, m.Temperature, 0.0001)
	assert.InDelta(t, config.DefaultTopP, m.TopP, 0.0001)
}
