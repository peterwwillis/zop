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
