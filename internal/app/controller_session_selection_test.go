package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── Per-session agent/provider/model (ding-7be19635) ─────────────────────
//
// Sessions record the agent, provider and model they were last used with in
// their metadata sidecar. Switching to a session applies those values to the
// live controller, and a session without metadata keeps the current selection.

func sessionSelectionController(t *testing.T) (*Controller, string) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	srvA := fakeModelListServer(t, "model-a")
	srvB := fakeModelListServer(t, "model-b", "slow-id")

	configPath := filepath.Join(t.TempDir(), "config.toml")
	content := fmt.Sprintf(`
[agents.default]
provider = "provA"
model = "fast"

[agents.coder]
provider = "provB"
model = "slow"

[providers.provA]
engine = "openai"
base_url = "%s"

[providers.provB]
engine = "openai"
base_url = "%s"

[models.fast]
model_id = "model-[ab]"
match_mode = "regex"

[models.slow]
model_id = "slow-id"
`, srvA.URL, srvB.URL)
	require.NoError(t, os.WriteFile(configPath, []byte(content), 0600))

	sessionDir := filepath.Join(t.TempDir(), "sessions")
	ctrl, err := NewController(configPath, "mobile", "", WithSessionDir(sessionDir))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ctrl.Close() })
	return ctrl, sessionDir
}

// readMetadataFile decodes the .meta.json sidecar from disk, so tests assert
// the on-disk values and not only in-memory controller state.
func readMetadataFile(t *testing.T, dir, stored string) chat.SessionMetadata {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, stored+".meta.json"))
	require.NoError(t, err, "metadata sidecar missing for %q", stored)
	var meta chat.SessionMetadata
	require.NoError(t, json.Unmarshal(data, &meta))
	return meta
}

func TestSwitchSessionAppliesStoredAgentProviderModel(t *testing.T) {
	ctrl, dir := sessionSelectionController(t)

	// Two sessions with distinct selections. The second belongs to the coder
	// agent, so its stored name carries the coder suffix.
	alpha := "alpha-default"
	beta := "beta-coder"
	require.NoError(t, ctrl.sessionMgr.Save(alpha, []provider.Message{{Role: "user", Content: "alpha chat"}}))
	require.NoError(t, ctrl.sessionMgr.Save(beta, []provider.Message{{Role: "user", Content: "beta chat"}}))
	require.NoError(t, ctrl.sessionMgr.SaveMetadata(alpha, chat.SessionMetadata{
		Agent: "default", Provider: "provA", Model: "fast",
	}))
	require.NoError(t, ctrl.sessionMgr.SaveMetadata(beta, chat.SessionMetadata{
		Agent: "coder", Provider: "provB", Model: "slow",
	}))

	require.Equal(t, "default", ctrl.ActiveAgent())
	require.NoError(t, ctrl.SwitchSession(beta))
	assert.Equal(t, beta, ctrl.CurrentSession())
	assert.Equal(t, "coder", ctrl.ActiveAgent(), "switching must apply the stored agent")
	assert.Equal(t, "provB", ctrl.CurrentProviderName(), "switching must apply the stored provider")
	assert.Equal(t, "slow", ctrl.CurrentModelKey(), "switching must apply the stored model key")
	assert.Equal(t, "slow-id", ctrl.CurrentModelName())
	assert.Contains(t, messagesText(ctrl.Messages()), "beta chat")

	require.NoError(t, ctrl.SwitchSession(alpha))
	assert.Equal(t, alpha, ctrl.CurrentSession())
	assert.Equal(t, "default", ctrl.ActiveAgent())
	assert.Equal(t, "provA", ctrl.CurrentProviderName())
	assert.Equal(t, "fast", ctrl.CurrentModelKey())
	assert.Contains(t, messagesText(ctrl.Messages()), "alpha chat")

	// The sidecars on disk still carry the same values.
	assert.Equal(t, "coder", readMetadataFile(t, dir, beta).Agent)
	assert.Equal(t, "provB", readMetadataFile(t, dir, beta).Provider)
	assert.Equal(t, "slow", readMetadataFile(t, dir, beta).Model)
}

func messagesText(msgs []provider.Message) string {
	out := ""
	for _, m := range msgs {
		out += m.Content + "\n"
	}
	return out
}

func TestSessionSelectionSavedOnDiskAndRestoredAfterSwitch(t *testing.T) {
	ctrl, dir := sessionSelectionController(t)

	require.NoError(t, ctrl.SwitchSession("one"))
	one := ctrl.CurrentSession()
	require.Equal(t, "one-default", one)

	// Pick a provider and model during the session, then persist the session.
	require.NoError(t, ctrl.SetProviderByName("provB"))
	require.NoError(t, ctrl.SetModel("slow"))
	require.NoError(t, ctrl.SaveCurrentSession())
	require.NoError(t, ctrl.SaveSessionMetadata(one))

	meta := readMetadataFile(t, dir, one)
	assert.Equal(t, "default", meta.Agent)
	assert.Equal(t, "provB", meta.Provider)
	assert.Equal(t, "slow", meta.Model)

	// A new session without metadata keeps the current selection.
	require.NoError(t, ctrl.SwitchSession("two"))
	assert.Equal(t, "provB", ctrl.CurrentProviderName(),
		"a session without metadata must keep the current provider")
	assert.Equal(t, "slow", ctrl.CurrentModelKey(),
		"a session without metadata must keep the current model")

	// Change the model in the second session and save it.
	require.NoError(t, ctrl.SetModel("fast"))
	require.NoError(t, ctrl.SaveCurrentSession())
	two := ctrl.CurrentSession()
	metaTwo := readMetadataFile(t, dir, two)
	assert.Equal(t, "fast", metaTwo.Model, "the later choice must be written to disk")
	assert.Equal(t, "provB", metaTwo.Provider)

	// Switching back restores session one's latest choice, not the current one.
	require.NoError(t, ctrl.SwitchSession("one"))
	assert.Equal(t, "provB", ctrl.CurrentProviderName())
	assert.Equal(t, "slow", ctrl.CurrentModelKey(), "switching back must restore the session's own model")
	assert.Equal(t, "slow-id", ctrl.CurrentModelName())

	require.NoError(t, ctrl.SwitchSession("two"))
	assert.Equal(t, "fast", ctrl.CurrentModelKey(), "session two must keep the choice made while in it")
}

// A sent turn records the selection as well, so every session that has a
// transcript also has metadata even if no header selector was changed.
func TestSendPromptPersistsSessionSelectionMetadata(t *testing.T) {
	ctrl, dir := sessionSelectionController(t)
	ctrl.SetProvider(echoMockProvider())

	_, err := ctrl.SendPrompt(context.Background(), "hello", nil)
	require.NoError(t, err)

	meta := readMetadataFile(t, dir, ctrl.CurrentSession())
	assert.Equal(t, ctrl.ActiveAgent(), meta.Agent)
	assert.Equal(t, ctrl.CurrentProviderName(), meta.Provider)
	assert.Equal(t, ctrl.CurrentModelKey(), meta.Model)
}

func TestSessionMetadataPreservesOtherFields(t *testing.T) {
	ctrl, dir := sessionSelectionController(t)

	require.NoError(t, ctrl.SwitchSession("keep"))
	name := ctrl.CurrentSession()
	require.NoError(t, ctrl.sessionMgr.SaveMetadata(name, chat.SessionMetadata{
		Agent: "default", Verbose: true, NoTools: true, TTS: true,
	}))

	require.NoError(t, ctrl.SetModel("slow"))
	require.NoError(t, ctrl.SaveSessionMetadata(name))

	meta := readMetadataFile(t, dir, name)
	assert.Equal(t, "slow", meta.Model)
	assert.True(t, meta.Verbose, "unrelated metadata fields must be preserved")
	assert.True(t, meta.NoTools)
	assert.True(t, meta.TTS)
}
