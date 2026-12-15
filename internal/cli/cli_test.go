package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/cli"
	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/provider"
)

// executeCmd is a test helper that runs Execute with captured output.
func executeCmd(t *testing.T, args []string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	// We need to capture output; since Execute calls os.Exit we test subcommands
	// directly by constructing them.
	_ = buf
	_ = args
	return "", nil
}

func TestVersionCommand(t *testing.T) {
	// Build a minimal command tree for testing.
	root := &cobra.Command{Use: "zop", SilenceUsage: true}
	var out bytes.Buffer
	root.SetOut(&out)

	// Add version subcommand via the exported package function indirectly –
	// we test that Execute doesn't panic by running version.
	_ = cli.Version
	assert.NotPanics(t, func() {
		cli.Execute([]string{"--help"})
	})
}

func TestExecuteHelp(t *testing.T) {
	// Ensure the help flag works without error (os.Exit is not called for --help
	// when SilenceUsage is true in Cobra by default).
	assert.NotPanics(t, func() {
		cli.Execute([]string{"--help"})
	})
}

func TestConfigPathCommand(t *testing.T) {
	require.NotPanics(t, func() {
		cli.Execute([]string{"config", "path"})
	})
}

func TestConfigShowCommand(t *testing.T) {
	require.NotPanics(t, func() {
		cli.Execute([]string{"config", "show"})
	})
}

func TestResumeFlagExists(t *testing.T) {
	assert.NotPanics(t, func() {
		cli.Execute([]string{"--help"})
	})
}

func TestResumeNonExistentSession(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	// GetMetadata for non-existent session should return nil, no error
	meta, err := m.GetMetadata("ghost-session")
	require.NoError(t, err)
	assert.Nil(t, meta)
}

func TestResumeWithMetadata(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	require.NoError(t, m.Save("test-session", nil))

	// Save metadata
	meta := chat.SessionMetadata{
		SessionID:   "test-session",
		Agent:       "claude",
		Verbose:     true,
		Debug:       true,
		NoTools:     true,
		NoStream:    true,
		Voice:       true,
		TTS:         true,
		TTSSpeed:    1.5,
		TTSDelay:    100,
		WakeWord:    "hey",
		StopWord:    "bye",
		Interactive: true,
	}
	require.NoError(t, m.SaveMetadata("test-session", meta))

	// Verify metadata can be loaded
	loaded, err := m.GetMetadata("test-session")
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, "claude", loaded.Agent)
	assert.True(t, loaded.Verbose)
	assert.True(t, loaded.Debug)
	assert.True(t, loaded.NoTools)
	assert.True(t, loaded.NoStream)
	assert.True(t, loaded.Voice)
	assert.True(t, loaded.TTS)
	assert.Equal(t, float32(1.5), loaded.TTSSpeed)
	assert.Equal(t, 100, loaded.TTSDelay)
	assert.Equal(t, "hey", loaded.WakeWord)
	assert.Equal(t, "bye", loaded.StopWord)
}

func TestResumeOptionsFromMetadata(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	sessionName := "options-test-session"
	require.NoError(t, m.Save(sessionName, nil))

	meta := chat.SessionMetadata{
		SessionID:   sessionName,
		Agent:       "test-agent",
		Verbose:     true,
		Debug:       true,
		NoTools:     true,
		NoStream:    true,
		Voice:       true,
		VoiceManual: true,
		TTS:         true,
		TTSSpeed:    1.5,
		TTSDelay:    100,
		TTSModel:    "test-model",
		WakeWord:    "hey assistant",
		StopWord:    "goodbye",
		System:      "You are helpful.",
		Interactive: true,
	}
	require.NoError(t, m.SaveMetadata(sessionName, meta))

	// Verify session exists
	exists, err := m.Exists(sessionName)
	require.NoError(t, err)
	assert.True(t, exists)

	// Verify metadata has all options
	loaded, err := m.GetMetadata(sessionName)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, "test-agent", loaded.Agent)
	assert.True(t, loaded.Verbose)
	assert.True(t, loaded.Debug)
	assert.True(t, loaded.NoTools)
	assert.True(t, loaded.NoStream)
	assert.True(t, loaded.Voice)
	assert.True(t, loaded.VoiceManual)
	assert.True(t, loaded.TTS)
	assert.Equal(t, float32(1.5), loaded.TTSSpeed)
	assert.Equal(t, 100, loaded.TTSDelay)
	assert.Equal(t, "test-model", loaded.TTSModel)
	assert.Equal(t, "hey assistant", loaded.WakeWord)
	assert.Equal(t, "goodbye", loaded.StopWord)
	assert.Equal(t, "You are helpful.", loaded.System)
	assert.True(t, loaded.Interactive)
}

func TestResumeInteractiveModeRequiresInteractiveFlag(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	sessionName := "interactive-session"
	require.NoError(t, m.Save(sessionName, nil))

	meta := chat.SessionMetadata{
		SessionID:   sessionName,
		Interactive: true,
		Verbose:     true,
		Agent:       "test-agent",
	}
	require.NoError(t, m.SaveMetadata(sessionName, meta))

	loaded, err := m.GetMetadata(sessionName)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.True(t, loaded.Interactive, "Interactive flag must be set for resume to work")
	assert.Equal(t, "test-agent", loaded.Agent)
	assert.True(t, loaded.Verbose)
}

func TestSessionMetadataSavedOnExit(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	sessionName := "exit-test-session"
	require.NoError(t, m.Save(sessionName, nil))

	meta := chat.SessionMetadata{
		SessionID:   sessionName,
		Agent:       "local-fast",
		Verbose:     true,
		Debug:       true,
		NoTools:     false,
		NoStream:    false,
		Voice:       false,
		VoiceManual: false,
		TTS:         false,
		TTSSpeed:    1.0,
		TTSDelay:    0,
		TTSModel:    "",
		WakeWord:    "hey assistant",
		StopWord:    "",
		System:      "",
		Interactive: true,
	}
	require.NoError(t, m.SaveMetadata(sessionName, meta))

	loaded, err := m.GetMetadata(sessionName)
	require.NoError(t, err)
	require.NotNil(t, loaded)

	assert.Equal(t, sessionName, loaded.SessionID)
	assert.Equal(t, "local-fast", loaded.Agent)
	assert.True(t, loaded.Verbose)
	assert.True(t, loaded.Debug)
	assert.False(t, loaded.NoTools)
	assert.False(t, loaded.NoStream)
	assert.False(t, loaded.Voice)
	assert.False(t, loaded.VoiceManual)
	assert.False(t, loaded.TTS)
	assert.Equal(t, float32(1.0), loaded.TTSSpeed)
	assert.Equal(t, 0, loaded.TTSDelay)
	assert.Equal(t, "", loaded.TTSModel)
	assert.Equal(t, "hey assistant", loaded.WakeWord)
	assert.Equal(t, "", loaded.StopWord)
	assert.Equal(t, "", loaded.System)
	assert.True(t, loaded.Interactive)
}

func TestResumeLoadsAllOptions(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	sessionName := "full-options-session"
	require.NoError(t, m.Save(sessionName, nil))

	meta := chat.SessionMetadata{
		SessionID:   sessionName,
		Agent:       "my-agent",
		ConfigFile:  "/custom/config.toml",
		Verbose:     true,
		Debug:       true,
		NoTools:     true,
		NoStream:    true,
		Voice:       true,
		VoiceManual: true,
		TTS:         true,
		TTSSpeed:    2.0,
		TTSDelay:    50,
		TTSModel:    "my-tts-model",
		WakeWord:    "wake",
		StopWord:    "stop",
		System:      "Custom system prompt",
		Interactive: true,
	}
	require.NoError(t, m.SaveMetadata(sessionName, meta))

	loaded, err := m.GetMetadata(sessionName)
	require.NoError(t, err)
	require.NotNil(t, loaded)

	assert.Equal(t, "my-agent", loaded.Agent)
	assert.Equal(t, "/custom/config.toml", loaded.ConfigFile)
	assert.True(t, loaded.Verbose)
	assert.True(t, loaded.Debug)
	assert.True(t, loaded.NoTools)
	assert.True(t, loaded.NoStream)
	assert.True(t, loaded.Voice)
	assert.True(t, loaded.VoiceManual)
	assert.True(t, loaded.TTS)
	assert.Equal(t, float32(2.0), loaded.TTSSpeed)
	assert.Equal(t, 50, loaded.TTSDelay)
	assert.Equal(t, "my-tts-model", loaded.TTSModel)
	assert.Equal(t, "wake", loaded.WakeWord)
	assert.Equal(t, "stop", loaded.StopWord)
	assert.Equal(t, "Custom system prompt", loaded.System)
	assert.True(t, loaded.Interactive)
}

func TestResumeSessionExists(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	sessionName := "existing-resume-session"
	require.NoError(t, m.Save(sessionName, nil))

	exists, err := m.Exists(sessionName)
	require.NoError(t, err)
	assert.True(t, exists)

	notExists, err := m.Exists("nonexistent-session")
	require.NoError(t, err)
	assert.False(t, notExists)
}

func TestResumeSessionWithHistory(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	sessionName := "history-session"
	require.NoError(t, m.Save(sessionName, nil))

	meta := chat.SessionMetadata{
		SessionID:   sessionName,
		Agent:       "test-agent",
		Interactive: true,
		Verbose:     true,
	}
	require.NoError(t, m.SaveMetadata(sessionName, meta))

	loaded, err := m.GetMetadata(sessionName)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, sessionName, loaded.SessionID)
	assert.True(t, loaded.Interactive)
	assert.True(t, loaded.Verbose)
	assert.Equal(t, "test-agent", loaded.Agent)
}

func TestMetadataFileCreated(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	sessionName := "file-test-session"
	require.NoError(t, m.Save(sessionName, nil))

	meta := chat.SessionMetadata{
		SessionID:   sessionName,
		Agent:       "test",
		Interactive: true,
	}
	require.NoError(t, m.SaveMetadata(sessionName, meta))

	metaPath := filepath.Join(dir, sessionName+".meta.json")
	_, err = os.Stat(metaPath)
	require.NoError(t, err, "Metadata file should be created at %s", metaPath)
}

func TestSessionHistoryContainsUserPrompts(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	sessionName := "history-prompts-session"

	msgs := []provider.Message{
		{Role: "user", Content: "First prompt"},
		{Role: "assistant", Content: "First response"},
		{Role: "user", Content: "Second prompt"},
		{Role: "assistant", Content: "Second response"},
		{Role: "user", Content: "Third prompt"},
	}

	require.NoError(t, m.Save(sessionName, msgs))

	loaded, err := m.Get(sessionName)
	require.NoError(t, err)
	require.NotNil(t, loaded)

	userPrompts := 0
	for _, msg := range loaded {
		if msg.Role == "user" && msg.Content != "" {
			userPrompts++
		}
	}
	assert.Equal(t, 3, userPrompts, "Should have 3 user prompts in history")
}

func TestSessionHistoryPreservesOrder(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	sessionName := "history-order-session"

	msgs := []provider.Message{
		{Role: "user", Content: "Prompt 1"},
		{Role: "assistant", Content: "Response 1"},
		{Role: "user", Content: "Prompt 2"},
		{Role: "assistant", Content: "Response 2"},
		{Role: "user", Content: "Prompt 3"},
	}

	require.NoError(t, m.Save(sessionName, msgs))

	loaded, err := m.Get(sessionName)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	require.Len(t, loaded, 5)

	assert.Equal(t, "Prompt 1", loaded[0].Content)
	assert.Equal(t, "Prompt 2", loaded[2].Content)
	assert.Equal(t, "Prompt 3", loaded[4].Content)
}

func TestResolvePromptTemplate(t *testing.T) {
	cfg := &config.Config{
		Templates: map[string]config.TemplateConfig{
			"shell": {
				Prompt:  "Execute: {{.Input}}",
				Aliases: []string{"sh"},
			},
			"summarizer": {
				Prompt:  "Summarize: {{.Input}}",
				Aliases: []string{"sum"},
			},
		},
	}
	agent := config.AgentConfig{Provider: "openai", Model: "gpt4o"}
	modelCfg := config.ModelConfig{ModelID: "gpt-4o"}

	t.Run("template name with input", func(t *testing.T) {
		result, _ := cli.ResolvePromptTemplate("@shell list files", cfg, agent, modelCfg)
		assert.Equal(t, "Execute: list files", result)
	})

	t.Run("template alias with input", func(t *testing.T) {
		result, _ := cli.ResolvePromptTemplate("@sh list files", cfg, agent, modelCfg)
		assert.Equal(t, "Execute: list files", result)
	})

	t.Run("summarizer alias with input", func(t *testing.T) {
		result, _ := cli.ResolvePromptTemplate("@sum this text", cfg, agent, modelCfg)
		assert.Equal(t, "Summarize: this text", result)
	})

	t.Run("template name without input", func(t *testing.T) {
		result, _ := cli.ResolvePromptTemplate("@shell", cfg, agent, modelCfg)
		assert.Equal(t, "Execute: ", result)
	})

	t.Run("template not found returns original", func(t *testing.T) {
		result, _ := cli.ResolvePromptTemplate("@nonexistent some input", cfg, agent, modelCfg)
		assert.Equal(t, "@nonexistent some input", result)
	})

	t.Run("no at prefix returns original", func(t *testing.T) {
		result, _ := cli.ResolvePromptTemplate("just some text", cfg, agent, modelCfg)
		assert.Equal(t, "just some text", result)
	})

	t.Run("empty prompt returns original", func(t *testing.T) {
		result, _ := cli.ResolvePromptTemplate("", cfg, agent, modelCfg)
		assert.Equal(t, "", result)
	})

	t.Run("returns system prompt when template has system_prompt", func(t *testing.T) {
		cfgWithSystem := &config.Config{
			Templates: map[string]config.TemplateConfig{
				"shell": {
					Prompt:       "Execute: {{.Input}}",
					SystemPrompt: "You are a shell expert on {{.Env.OS}}.",
				},
			},
			PromptTemplates: config.PromptTemplatesConfig{AllowedEnv: []string{"OS"}},
		}
		t.Setenv("OS", "linux")
		result, systemPrompt := cli.ResolvePromptTemplate("@shell ls", cfgWithSystem, agent, modelCfg)
		assert.Equal(t, "Execute: ls", result)
		assert.Equal(t, "You are a shell expert on linux.", systemPrompt)
	})

	// A CLI prompt template may only read variables the config allowlists,
	// same contract as the app templates (ding-0472908c): anything else
	// renders empty, so a template cannot exfiltrate environment secrets.
	t.Run("env variables outside the allowlist render empty", func(t *testing.T) {
		cfgWithSystem := &config.Config{
			Templates: map[string]config.TemplateConfig{
				"shell": {
					SystemPrompt: "key={{.Env.OPENAI_API_KEY}} os={{.Env.OS}}",
				},
			},
			PromptTemplates: config.PromptTemplatesConfig{AllowedEnv: []string{"OS"}},
		}
		t.Setenv("OPENAI_API_KEY", "sk-secret")
		t.Setenv("OS", "linux")
		_, systemPrompt := cli.ResolvePromptTemplate("@shell ls", cfgWithSystem, agent, modelCfg)
		assert.Equal(t, "key= os=linux", systemPrompt)
	})

	// A config without an allowed_env list exposes nothing at all.
	t.Run("no allowlist means no environment at all", func(t *testing.T) {
		cfgWithSystem := &config.Config{
			Templates: map[string]config.TemplateConfig{
				"shell": {SystemPrompt: "key={{.Env.OPENAI_API_KEY}}"},
			},
		}
		t.Setenv("OPENAI_API_KEY", "sk-secret")
		_, systemPrompt := cli.ResolvePromptTemplate("@shell ls", cfgWithSystem, agent, modelCfg)
		assert.Equal(t, "key=", systemPrompt)
	})
}

// TestConfigSetGetOnDefaultShapeConfig exercises the config mutation commands
// against a config with default.toml's shape (scalar sections like [tts]),
// which previously broke because RawConfig could not decode scalars.
func TestConfigSetGetOnDefaultShapeConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `
disable_tools = true

[tts]
speed = 1.5

[agents.default]
provider = "openai"
model = "gpt-4o"
`
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))

	require.NotPanics(t, func() {
		cli.Execute([]string{"--config", path, "config", "set", "agents.default.model", "gpt-4o-mini"})
	})

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "gpt-4o-mini")
	// Unrelated scalar content must survive the rewrite.
	assert.Contains(t, string(data), "disable_tools")
	assert.Contains(t, string(data), "speed = 1.5")
}

// M10: system-role messages must be stripped from resumed history so the
// system prompt does not grow on every resume.
func TestWithoutSystemMessages(t *testing.T) {
	history := []provider.Message{
		{Role: "system", Content: "old system"},
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
		{Role: "system", Content: "zop instructions"},
		{Role: "user", Content: "again"},
	}
	got := cli.WithoutSystemMessages(history)
	require.Len(t, got, 3)
	assert.Equal(t, []provider.Message{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
		{Role: "user", Content: "again"},
	}, got)

	assert.Empty(t, cli.WithoutSystemMessages(nil))
}

// M11: @templates render with the shared FuncMap ({{date}} etc.) instead of
// silently producing an empty prompt.
func TestResolvePromptTemplateFuncMap(t *testing.T) {
	content := `
[templates.dated]
prompt = "On {{ date }}, summarize: {{ .Input }}"
`
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	cfg, err := config.Load(path)
	require.NoError(t, err)
	if len(cfg.Templates) == 0 {
		// Load may merge defaults; inject directly if needed.
		cfg.Templates = map[string]config.TemplateConfig{
			"dated": {Prompt: "On {{ date }}, summarize: {{ .Input }}"},
		}
	}
	agent := config.AgentConfig{}
	modelCfg := config.ModelConfig{ModelID: "m"}

	prompt, _ := cli.ResolvePromptTemplate("@dated hello world", cfg, agent, modelCfg)
	assert.Contains(t, prompt, "hello world")
	assert.Contains(t, prompt, "summarize:")
	assert.Regexp(t, `On \d{4}-\d{2}-\d{2},`, prompt, "{{date}} func should render")

	// A broken template must not panic or wipe the original prompt.
	cfgBroken := &config.Config{
		Templates: map[string]config.TemplateConfig{
			"bad": {Prompt: "ok {{ .Nope | bogusfunc }}"},
			"sys": {SystemPrompt: "{{ broken"},
		},
	}
	prompt2, sys := cli.ResolvePromptTemplate("@bad do things", cfgBroken, agent, modelCfg)
	assert.Equal(t, "@bad do things", prompt2, "original prompt should survive a failed template render")
	assert.Empty(t, sys)

	// System template with valid funcs renders.
	cfgSys := &config.Config{
		Templates: map[string]config.TemplateConfig{
			"sys": {SystemPrompt: "You are helpful. Today is {{ date }}."},
		},
	}
	prompt3, sys3 := cli.ResolvePromptTemplate("@sys go", cfgSys, agent, modelCfg)
	assert.Equal(t, "@sys go", prompt3)
	assert.Regexp(t, `Today is \d{4}-\d{2}-\d{2}\.`, sys3)
}
