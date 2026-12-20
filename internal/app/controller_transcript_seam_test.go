package app

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── Transcript seam (ding-8d857aae) ──────────────────────────────────────
//
// The controller talks to transcript persistence through transcriptStore and
// to session naming through sessionNamer. These tests replace the store with a
// fake: they prove the send path saves through the seam (not through a
// *chat.Manager it reached for itself) and that rename/load flow through it.

// fakeSave is one recorded transcript write.
type fakeSave struct {
	name string
	msgs []provider.Message
}

// fakeRename is one recorded transcript move.
type fakeRename struct{ old, new string }

// fakeTranscriptStore is an in-memory transcriptStore. It implements the whole
// seam, so a controller wired to it needs no filesystem at all.
type fakeTranscriptStore struct {
	mu       sync.Mutex
	saves    []fakeSave
	renames  []fakeRename
	deletes  []string
	exists   map[string]bool
	history  map[string][]provider.Message
	metadata map[string]chat.SessionMetadata
}

func newFakeTranscriptStore() *fakeTranscriptStore {
	return &fakeTranscriptStore{
		exists:   make(map[string]bool),
		history:  make(map[string][]provider.Message),
		metadata: make(map[string]chat.SessionMetadata),
	}
}

func (f *fakeTranscriptStore) Save(name string, msgs []provider.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saves = append(f.saves, fakeSave{name: name, msgs: append([]provider.Message(nil), msgs...)})
	f.history[name] = append([]provider.Message(nil), msgs...)
	return nil
}

func (f *fakeTranscriptStore) Get(name string) ([]provider.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]provider.Message(nil), f.history[name]...), nil
}

func (f *fakeTranscriptStore) GetMetadata(name string) (*chat.SessionMetadata, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	meta, ok := f.metadata[name]
	if !ok {
		return nil, nil
	}
	copy := meta
	return &copy, nil
}

func (f *fakeTranscriptStore) SaveMetadata(name string, meta chat.SessionMetadata) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.metadata[name] = meta
	return nil
}

func (f *fakeTranscriptStore) List() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	names := make([]string, 0, len(f.history))
	for name := range f.history {
		names = append(names, name)
	}
	return names, nil
}

func (f *fakeTranscriptStore) Exists(name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exists[name], nil
}

func (f *fakeTranscriptStore) Rename(oldName, newName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renames = append(f.renames, fakeRename{old: oldName, new: newName})
	delete(f.exists, oldName)
	f.exists[newName] = true
	if meta, ok := f.metadata[oldName]; ok {
		delete(f.metadata, oldName)
		f.metadata[newName] = meta
	}
	return nil
}

func (f *fakeTranscriptStore) Delete(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, name)
	delete(f.metadata, name)
	return nil
}

// lastSave returns the most recent recorded transcript write.
func (f *fakeTranscriptStore) lastSave(t *testing.T) fakeSave {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotEmpty(t, f.saves, "no transcript was saved through the store")
	return f.saves[len(f.saves)-1]
}

// newSeamController returns a controller over a fresh config, with its
// transcript store replaced by a fake. The caller closes the controller.
func newSeamController(t *testing.T, base string) (*Controller, *fakeTranscriptStore) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	configPath := filepath.Join(t.TempDir(), "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)
	// A system prompt proves the store never receives the system prefix.
	setAgentSystemPrompt(t, configPath, "SEAM SYSTEM PROMPT")

	ctrl, err := NewController(configPath, base, "", WithSessionDir(filepath.Join(t.TempDir(), "sessions")))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ctrl.Close() })

	fake := newFakeTranscriptStore()
	ctrl.sessionMgr = fake
	return ctrl, fake
}

// A finished turn must be persisted through the seam, under the stored session
// name, and without the system-role prefix.
func TestSendPromptSavesThroughTranscriptStore(t *testing.T) {
	ctrl, fake := newSeamController(t, "seam")
	ctrl.SetProvider(staticProvider("stored answer"))

	_, err := ctrl.SendPrompt(context.Background(), "hello seam", nil)
	require.NoError(t, err)

	stored := ctrl.CurrentSession()
	require.Equal(t, "seam-"+ctrl.ActiveAgent(), stored)

	save := fake.lastSave(t)
	assert.Equal(t, stored, save.name, "the turn was saved under the wrong session name")
	assert.True(t, hasUserMessage(save.msgs, "hello seam"), "the user message was not persisted")
	assert.True(t, hasAssistantMessage(save.msgs, "stored answer"), "the assistant reply was not persisted")
	for _, msg := range save.msgs {
		assert.NotEqual(t, "system", msg.Role, "the system prefix leaked into the stored transcript")
	}

	// The in-memory transcript keeps its system prefix; only the file omits it.
	msgs := ctrl.Messages()
	require.NotEmpty(t, msgs)
	assert.Equal(t, "system", msgs[0].Role)
}

// A rename must reach the store, under resolved (stored) names, and re-point
// the controller when the renamed session is the active one.
func TestRenameSessionPropagatesToTranscriptStore(t *testing.T) {
	ctrl, fake := newSeamController(t, "work")
	agent := ctrl.ActiveAgent()

	// Renaming a non-current session only moves files.
	src := ctrl.ResolveSessionName("chat")
	require.Equal(t, "chat-"+agent, src)
	fake.exists[src] = true
	require.NoError(t, ctrl.RenameSession("chat", "renamed"))

	fake.mu.Lock()
	require.Len(t, fake.renames, 1)
	assert.Equal(t, fakeRename{old: src, new: "renamed-" + agent}, fake.renames[0])
	fake.mu.Unlock()
	assert.Equal(t, "work-"+agent, ctrl.CurrentSession(), "a non-current rename must not move the controller")

	// Renaming the active session moves the file and the controller.
	current := ctrl.CurrentSession()
	fake.exists[current] = true
	require.NoError(t, ctrl.RenameSession("work", "next"))

	fake.mu.Lock()
	require.Len(t, fake.renames, 2)
	assert.Equal(t, fakeRename{old: current, new: "next-" + agent}, fake.renames[1])
	fake.mu.Unlock()
	assert.Equal(t, "next-"+agent, ctrl.CurrentSession(), "the controller kept the old session name")

	// Saves after the rename go to the new stored name.
	require.NoError(t, ctrl.SaveCurrentSession())
	assert.Equal(t, "next-"+agent, fake.lastSave(t).name)
}

// Loading a session must read the transcript through the seam.
func TestLoadHistoryUsesTranscriptStore(t *testing.T) {
	ctrl, fake := newSeamController(t, "work")
	fake.history["work-"+ctrl.ActiveAgent()] = []provider.Message{
		{Role: "user", Content: "from the store"},
		{Role: "assistant", Content: "stored reply"},
	}

	require.NoError(t, ctrl.SwitchSession("work"))

	assert.True(t, hasUserMessage(ctrl.Messages(), "from the store"),
		"the controller did not load its history from the store")
	assert.True(t, hasAssistantMessage(ctrl.Messages(), "stored reply"))
}

// Every operation the seam declares must be the one the controller calls: a
// store that fails a delete must surface the error instead of a false success.
func TestDeleteSessionPropagatesStoreError(t *testing.T) {
	ctrl, _ := newSeamController(t, "work")
	ctrl.sessionMgr = &failingDeleteStore{fakeTranscriptStore: newFakeTranscriptStore()}

	err := ctrl.DeleteSession("other")
	require.ErrorIs(t, err, errStoreDelete)
}

// errStoreDelete is the failure a store reports for a real filesystem problem.
var errStoreDelete = errors.New("delete failed")

// failingDeleteStore fails every delete: only a missing session may be
// swallowed by the controller.
type failingDeleteStore struct {
	*fakeTranscriptStore
}

func (f *failingDeleteStore) Delete(name string) error {
	f.deletes = append(f.deletes, name)
	return errStoreDelete
}
