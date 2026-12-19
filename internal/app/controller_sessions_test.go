package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── Session lifecycle (ding-6443c6a2) ────────────────────────────────────
//
// Controller-level coverage of delete-by-base-name resolution, the rename
// collision guard, atomic rename with the metadata sidecar, and the
// delete-current-then-reset sequence handlers rely on.

// newSessionLifecycleController returns a controller whose sessions live in an
// isolated directory, plus that directory.
func newSessionLifecycleController(t *testing.T, base string) (*Controller, string) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	sessionDir := filepath.Join(t.TempDir(), "sessions")
	ctrl, err := NewController(configPath, base, "", WithSessionDir(sessionDir))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ctrl.Close() })
	return ctrl, sessionDir
}

// sessionFileExists reports whether the transcript file for a STORED session
// name is on disk.
func sessionFileExists(t *testing.T, dir, stored string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, stored+".json"))
	if err == nil {
		return true
	}
	require.True(t, os.IsNotExist(err), "unexpected stat error: %v", err)
	return false
}

func sessionHasContent(t *testing.T, ctrl *Controller, stored, want string) bool {
	t.Helper()
	msgs, err := ctrl.sessionMgr.Get(stored)
	require.NoError(t, err)
	for _, m := range msgs {
		if m.Content == want {
			return true
		}
	}
	return false
}

// Deleting by BASE name must delete the agent-suffixed file. The unresolved
// delete targeted a file that does not exist, swallowed the ErrNotExist and
// reported success while the session survived.
func TestDeleteSessionResolvesAgentSuffix(t *testing.T) {
	ctrl, dir := newSessionLifecycleController(t, "work")
	agent := ctrl.ActiveAgent()
	require.NotEmpty(t, agent)

	stored := ctrl.ResolveSessionName("victim")
	require.Equal(t, "victim-"+agent, stored)
	require.NoError(t, ctrl.sessionMgr.Save(stored, []provider.Message{{Role: "user", Content: "hi"}}))
	require.True(t, sessionFileExists(t, dir, stored))
	// The bare, unsuffixed name must not exist: a delete targeting it is a no-op.
	require.False(t, sessionFileExists(t, dir, "victim"))

	require.NoError(t, ctrl.DeleteSession("victim"))
	assert.False(t, sessionFileExists(t, dir, stored),
		"deleting by base name left the suffixed session file behind")

	// Deleting by the already-suffixed name works too (suffix not doubled).
	require.NoError(t, ctrl.sessionMgr.Save(stored, []provider.Message{{Role: "user", Content: "again"}}))
	require.NoError(t, ctrl.DeleteSession(stored))
	assert.False(t, sessionFileExists(t, dir, stored))
}

// Renaming onto an existing session must fail with chat.ErrExists and must
// leave both transcripts intact — the old code overwrote the target.
func TestRenameSessionRefusesExistingTarget(t *testing.T) {
	ctrl, dir := newSessionLifecycleController(t, "work")

	src := ctrl.ResolveSessionName("source")
	dst := ctrl.ResolveSessionName("target")
	require.NoError(t, ctrl.sessionMgr.Save(src, []provider.Message{{Role: "user", Content: "source chat"}}))
	require.NoError(t, ctrl.sessionMgr.Save(dst, []provider.Message{{Role: "user", Content: "target chat"}}))

	err := ctrl.RenameSession("source", "target")
	require.Error(t, err)
	assert.ErrorIs(t, err, chat.ErrExists, "a rename collision must be a typed error the web layer can map")

	// Both transcripts survive, unchanged.
	assert.True(t, sessionHasContent(t, ctrl, src, "source chat"), "source transcript was lost")
	assert.True(t, sessionHasContent(t, ctrl, dst, "target chat"), "target transcript was overwritten")
	assert.True(t, sessionFileExists(t, dir, src))
	assert.True(t, sessionFileExists(t, dir, dst))

	// A refused rename must not re-point the active session.
	assert.Equal(t, ctrl.ResolveSessionName("work"), ctrl.CurrentSession())
}

// Rename is a single os.Rename per file: one transcript out, one in, no
// window where the history exists twice or not at all — and the metadata
// sidecar travels with it.
func TestRenameSessionMovesTranscriptAndSidecar(t *testing.T) {
	ctrl, dir := newSessionLifecycleController(t, "work")

	src := ctrl.ResolveSessionName("with-meta")
	require.NoError(t, ctrl.sessionMgr.Save(src, []provider.Message{{Role: "user", Content: "hello"}}))
	// Metadata sidecars are not part of the transcript seam (the controller
	// never writes them), so write one with a manager of the test's own.
	store, err := chat.NewManager(dir)
	require.NoError(t, err)
	require.NoError(t, store.SaveMetadata(src, chat.SessionMetadata{Agent: ctrl.ActiveAgent()}))
	require.FileExists(t, filepath.Join(dir, src+".meta.json"))

	require.NoError(t, ctrl.RenameSession("with-meta", "renamed-meta"))
	dst := ctrl.ResolveSessionName("renamed-meta")
	require.NotEqual(t, src, dst)

	assert.True(t, sessionFileExists(t, dir, dst), "renamed transcript is missing")
	assert.False(t, sessionFileExists(t, dir, src), "old transcript is still on disk")
	assert.FileExists(t, filepath.Join(dir, dst+".meta.json"),
		"metadata sidecar did not follow the transcript")
	assert.NoFileExists(t, filepath.Join(dir, src+".meta.json"))

	sessions, err := ctrl.ListSessions()
	require.NoError(t, err)
	assert.Contains(t, sessions, dst)
	assert.NotContains(t, sessions, src)
}

// Renaming a session to its own stored name is a no-op, never a move onto
// itself (which would delete the transcript).
func TestRenameSessionToSameNameKeepsTranscript(t *testing.T) {
	ctrl, dir := newSessionLifecycleController(t, "work")

	current := ctrl.CurrentSession()
	require.NoError(t, ctrl.sessionMgr.Save(current, []provider.Message{{Role: "user", Content: "stay"}}))

	require.NoError(t, ctrl.RenameSession(current, current))
	require.NoError(t, ctrl.RenameSession("work", "work"))
	assert.True(t, sessionFileExists(t, dir, current), "no-op rename destroyed the transcript")
	assert.True(t, sessionHasContent(t, ctrl, current, "stay"))
}

// Deleting the ACTIVE session and then resetting must leave the deleted file
// deleted: the next save writes the fresh default session, not the old one.
func TestDeleteCurrentThenResetDoesNotResurrect(t *testing.T) {
	ctrl, dir := newSessionLifecycleController(t, "work")

	current := ctrl.CurrentSession()
	require.NoError(t, ctrl.sessionMgr.Save(current, []provider.Message{{Role: "user", Content: "gone"}}))
	require.True(t, sessionFileExists(t, dir, current))

	require.NoError(t, ctrl.DeleteSession(current))
	require.NoError(t, ctrl.ResetSession())
	require.NotEqual(t, current, ctrl.CurrentSession(),
		"the controller still points at the deleted session")

	require.NoError(t, ctrl.SaveCurrentSession())
	assert.False(t, sessionFileExists(t, dir, current),
		"a save after delete+reset resurrected the deleted session")
}

// ── Legacy (unsuffixed) session files ────────────────────────────────────
//
// Sessions saved before agent suffixing have a plain file name ("legacy").
// They still appear in the sidebar under that name, and every action on them
// must target that file: an action that resolved to "legacy-<agent>" reported
// success while the real file stayed behind.

func saveLegacySession(t *testing.T, ctrl *Controller, dir, name string) {
	t.Helper()
	require.NoError(t, ctrl.sessionMgr.Save(name, []provider.Message{
		{Role: "user", Content: "old message"},
		{Role: "assistant", Content: "old reply"},
	}))
	require.True(t, sessionFileExists(t, dir, name))
}

func TestDeleteLegacyUnSuffixedSession(t *testing.T) {
	ctrl, dir := newSessionLifecycleController(t, "work")
	agent := ctrl.ActiveAgent()
	require.NotEmpty(t, agent)

	saveLegacySession(t, ctrl, dir, "legacy")
	require.Equal(t, "legacy", ctrl.ResolveSessionName("legacy"),
		"an existing unsuffixed file must resolve to itself")

	require.NoError(t, ctrl.DeleteSession("legacy"))
	assert.False(t, sessionFileExists(t, dir, "legacy"),
		"the legacy session file must be deleted")
	assert.False(t, sessionFileExists(t, dir, "legacy-"+agent),
		"a delete must not create or target a suffixed twin")
}

func TestSwitchLegacySessionLoadsAndKeepsItsFile(t *testing.T) {
	ctrl, dir := newSessionLifecycleController(t, "work")

	saveLegacySession(t, ctrl, dir, "legacy")
	require.NoError(t, ctrl.SwitchSession("legacy"))
	assert.Equal(t, "legacy", ctrl.CurrentSession(),
		"switching to a legacy session must keep its stored name")
	assert.True(t, sessionHasContent(t, ctrl, "legacy", "old message"),
		"the legacy history must be loaded")

	require.NoError(t, ctrl.SaveCurrentSession())
	assert.True(t, sessionFileExists(t, dir, "legacy"))
	assert.False(t, sessionFileExists(t, dir, "legacy-"+ctrl.ActiveAgent()),
		"saving must not fork the legacy session into a suffixed file")
}

func TestRenameLegacyUnSuffixedSession(t *testing.T) {
	ctrl, dir := newSessionLifecycleController(t, "work")
	agent := ctrl.ActiveAgent()

	saveLegacySession(t, ctrl, dir, "legacy")
	require.NoError(t, ctrl.RenameSession("legacy", "renamed"))
	assert.False(t, sessionFileExists(t, dir, "legacy"))
	assert.True(t, sessionFileExists(t, dir, "renamed-"+agent),
		"a rename moves the legacy file to the suffixed form of the new name")
}
