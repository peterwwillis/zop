package chat_test

import (
	"testing"

	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionRoundtrip(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	msgs := []provider.Message{
		{Role: "user", Content: "Hello"},
		{Role: "assistant", Content: "Hi there!"},
	}

	require.NoError(t, m.Save("test-session", msgs))

	loaded, err := m.Get("test-session")
	require.NoError(t, err)
	assert.Equal(t, msgs, loaded)
}

func TestSessionList(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	require.NoError(t, m.Save("session-a", []provider.Message{{Role: "user", Content: "a"}}))
	require.NoError(t, m.Save("session-b", []provider.Message{{Role: "user", Content: "b"}}))

	names, err := m.List()
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"session-a", "session-b"}, names)
}

func TestSessionDelete(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	require.NoError(t, m.Save("to-delete", []provider.Message{{Role: "user", Content: "bye"}}))

	exists, err := m.Exists("to-delete")
	require.NoError(t, err)
	assert.True(t, exists)

	require.NoError(t, m.Delete("to-delete"))

	exists, err = m.Exists("to-delete")
	require.NoError(t, err)
	assert.False(t, exists)
}

func TestSessionDeleteNonExistent(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)
	assert.Error(t, m.Delete("ghost"))
}

func TestAutoSessionStateByAgent(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	require.NoError(t, m.SetLastAutoSession("default", "auto-default-1"))
	require.NoError(t, m.SetLastAutoSession("claude", "auto-claude-1"))

	gotDefault, err := m.GetLastAutoSession("default")
	require.NoError(t, err)
	assert.Equal(t, "auto-default-1", gotDefault)

	gotClaude, err := m.GetLastAutoSession("claude")
	require.NoError(t, err)
	assert.Equal(t, "auto-claude-1", gotClaude)

	// Clear one mapping and ensure it no longer resolves.
	require.NoError(t, m.SetLastAutoSession("default", ""))
	gotDefault, err = m.GetLastAutoSession("default")
	require.NoError(t, err)
	assert.Equal(t, "", gotDefault)
}

func TestAutoSessionStateValidatesName(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	assert.Error(t, m.SetLastAutoSession("default", "bad name with spaces"))
}

func TestValidateName(t *testing.T) {
	tests := []struct {
		name    string
		wantErr bool
	}{
		{"valid-name", false},
		{"valid_name123", false},
		{"a", false},
		{"", true},
		{"has space", true},
		{"has/slash", true},
		{"toolooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooong", true},
	}
	for _, tc := range tests {
		err := chat.ValidateName(tc.name)
		if tc.wantErr {
			assert.Error(t, err, "expected error for name %q", tc.name)
		} else {
			assert.NoError(t, err, "expected no error for name %q", tc.name)
		}
	}
}

func TestMetadataRoundtrip(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	meta := chat.SessionMetadata{
		SessionID:   "test-session",
		Agent:       "claude",
		ConfigFile:  "/custom/config.toml",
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
		System:      "You are a helpful assistant.",
	}

	require.NoError(t, m.SaveMetadata("test-session", meta))

	loaded, err := m.GetMetadata("test-session")
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, meta.SessionID, loaded.SessionID)
	assert.Equal(t, meta.Agent, loaded.Agent)
	assert.Equal(t, meta.ConfigFile, loaded.ConfigFile)
	assert.Equal(t, meta.Verbose, loaded.Verbose)
	assert.Equal(t, meta.Debug, loaded.Debug)
	assert.Equal(t, meta.NoTools, loaded.NoTools)
	assert.Equal(t, meta.NoStream, loaded.NoStream)
	assert.Equal(t, meta.Voice, loaded.Voice)
	assert.Equal(t, meta.VoiceManual, loaded.VoiceManual)
	assert.Equal(t, meta.TTS, loaded.TTS)
	assert.Equal(t, meta.TTSSpeed, loaded.TTSSpeed)
	assert.Equal(t, meta.TTSDelay, loaded.TTSDelay)
	assert.Equal(t, meta.TTSModel, loaded.TTSModel)
	assert.Equal(t, meta.WakeWord, loaded.WakeWord)
	assert.Equal(t, meta.StopWord, loaded.StopWord)
	assert.Equal(t, meta.System, loaded.System)
}

func TestMetadataNonExistent(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	loaded, err := m.GetMetadata("ghost-session")
	require.NoError(t, err)
	assert.Nil(t, loaded)
}

func TestMetadataInvalidName(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	err = m.SaveMetadata("bad name", chat.SessionMetadata{})
	assert.Error(t, err)

	_, err = m.GetMetadata("bad name")
	assert.Error(t, err)
}
