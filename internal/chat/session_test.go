package chat_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

	assert.Error(t, m.SetLastAutoSession("default", "bad/name with slash"))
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
		{"The roman republic", false},
		{"has space", false},
		{"it's fine (2024)!", false},
		{"has/slash", true},
		{"has\\backslash", true},
		{".hidden", true},
		{"trailing space ", true},
		{"trailing dot.", true},
		{strings.Repeat("x", 101), true},
		{strings.Repeat("x", 100), false},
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

	err = m.SaveMetadata("bad/name", chat.SessionMetadata{})
	assert.Error(t, err)

	_, err = m.GetMetadata("bad/name")
	assert.Error(t, err)
}

// TestListSkipsMetadataFiles is the regression test for H10: metadata
// sidecars (<name>.meta.json) previously appeared in List() as phantom
// sessions like "foo.meta" that then failed ValidateName.
func TestListSkipsMetadataFiles(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	msgs := []provider.Message{{Role: "user", Content: "hi"}}
	require.NoError(t, m.Save("real-one", msgs))
	require.NoError(t, m.SaveMetadata("real-one", chat.SessionMetadata{Agent: "default"}))

	names, err := m.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"real-one"}, names,
		"List must not include .meta.json sidecars as sessions")
}

func TestDeleteRemovesMetadataSidecar(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	require.NoError(t, m.Save("doomed", []provider.Message{{Role: "user", Content: "hi"}}))
	require.NoError(t, m.SaveMetadata("doomed", chat.SessionMetadata{Agent: "default"}))
	require.NoError(t, m.Delete("doomed"))

	meta, err := m.GetMetadata("doomed")
	require.NoError(t, err, "missing metadata is not an error")
	assert.Nil(t, meta, "metadata should be gone after Delete")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	assert.Empty(t, left, "no files should remain after Delete; got %v", left)
}

func TestAutoSessionStateConcurrentUpdates(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = m.SetLastAutoSession("default", fmt.Sprintf("sess-%02d", i))
		}(i)
	}
	wg.Wait()

	got, err := m.GetLastAutoSession("default")
	require.NoError(t, err)
	assert.NotEmpty(t, got, "a value should survive concurrent updates")

	// The stored state file must be valid JSON (not interleaved writes).
	data, err := os.ReadFile(filepath.Join(dir, ".auto_sessions_state"))
	require.NoError(t, err)
	var state struct {
		LastByAgent map[string]string `json:"last_by_agent"`
	}
	require.NoError(t, json.Unmarshal(data, &state), "state file corrupted by concurrent writes")
}

// TestManagerConcurrentSessionOperations exercises concurrent Save/Get/Delete/
// List/metadata calls on overlapping session names. Under -race it verifies
// that Manager-level locking prevents racing session file operations; the
// final assertions verify no corrupted files were left behind.
func TestManagerConcurrentSessionOperations(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	const workers = 8
	const namesPerWorker = 6
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < namesPerWorker; i++ {
				name := fmt.Sprintf("w%d-s%d", w%2, i) // overlap between worker pairs
				msgs := []provider.Message{
					{Role: "user", Content: fmt.Sprintf("worker %d message %d", w, i)},
				}
				if err := m.Save(name, msgs); err != nil {
					t.Errorf("Save(%q): %v", name, err)
					return
				}
				if err := m.SaveMetadata(name, chat.SessionMetadata{Agent: "test"}); err != nil {
					t.Errorf("SaveMetadata(%q): %v", name, err)
					return
				}
				// Interleave reads, lists, existence checks, and deletes.
				if _, err := m.Get(name); err != nil {
					t.Errorf("Get(%q): %v", name, err)
					return
				}
				if _, err := m.GetMetadata(name); err != nil {
					t.Errorf("GetMetadata(%q): %v", name, err)
					return
				}
				if _, err := m.List(); err != nil {
					t.Errorf("List: %v", err)
					return
				}
				if _, err := m.Exists(name); err != nil {
					t.Errorf("Exists(%q): %v", name, err)
					return
				}
				if i%2 == 0 {
					err := m.Delete(name)
					if err != nil && !errors.Is(err, chat.ErrNotExist) {
						t.Errorf("Delete(%q): %v", name, err)
						return
					}
				}
			}
		}(w)
	}
	wg.Wait()

	// Every surviving session file must parse cleanly (no torn writes) and
	// every deleted one must be gone.
	names, err := m.List()
	require.NoError(t, err)
	survivors := map[string]bool{}
	for _, name := range names {
		got, err := m.Get(name)
		require.NoError(t, err, "session %q corrupted by concurrent writes", name)
		require.NotEmpty(t, got)
		survivors[name] = true
		meta, err := m.GetMetadata(name)
		require.NoError(t, err)
		require.NotNil(t, meta)
	}
	for w := 0; w < workers; w++ {
		for i := 0; i < namesPerWorker; i += 2 {
			name := fmt.Sprintf("w%d-s%d", w%2, i)
			assert.False(t, survivors[name], "deleted session %q still listed", name)
		}
	}
}

// TestManagerIgnoresStaleTempFiles simulates an interrupted write (a leftover
// WriteFileAtomic temp file) and verifies it never shows up as a session nor
// affects reads of the real session file.
func TestManagerIgnoresStaleTempFiles(t *testing.T) {
	dir := t.TempDir()
	m, err := chat.NewManager(dir)
	require.NoError(t, err)

	msgs := []provider.Message{{Role: "user", Content: "real"}}
	require.NoError(t, m.Save("keep", msgs))

	// Leftover temp files from a crashed/interrupted write.
	stale := []string{".keep.json.tmp-123456", ".other.json.tmp-xyz"}
	for _, name := range stale {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("garbage{"), 0600))
	}

	got, err := m.Get("keep")
	require.NoError(t, err)
	assert.Equal(t, msgs, got)

	names, err := m.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"keep"}, names)
}
