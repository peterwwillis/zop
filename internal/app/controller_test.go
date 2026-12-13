package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/server"

	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/mcp"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestControllerDefaults(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	controller, err := NewController(configPath, "mobile", "")
	require.NoError(t, err)

	assert.NotEmpty(t, controller.ActiveAgent())
	assert.Equal(t, configPath, controller.ConfigPath())
	assert.NotEmpty(t, controller.AgentNames())
	_ = controller.MissingAPIKeyWarning()
}

func TestControllerSetAgent(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	controller, err := NewController(configPath, "mobile", "")
	require.NoError(t, err)

	err = controller.SetAgent("does-not-exist")
	assert.Error(t, err)
}

func TestControllerProviderNames(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	controller, err := NewController(configPath, "mobile", "")
	require.NoError(t, err)

	names := controller.ProviderNames()
	require.NotEmpty(t, names)
	require.Contains(t, names, "openai")

	providerName := controller.CurrentProviderName()
	require.NotEmpty(t, providerName)

	cfg := controller.Config()
	require.NotNil(t, cfg)
	require.NotEmpty(t, cfg.Agents)
}

type MockProvider struct {
	CompleteFunc func(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error)
	Calls        []provider.CompletionRequest
}

func (m *MockProvider) Complete(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error) {
	m.Calls = append(m.Calls, req)
	return m.CompleteFunc(ctx, req)
}

func (m *MockProvider) Name() string { return "mock" }

func (m *MockProvider) ListModels(ctx context.Context) ([]provider.ModelInfo, error) {
	return []provider.ModelInfo{}, nil
}

func TestControllerToolCalling(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	confContent := `
[tool_policy]
allow_list = [{ tool = "run_command", regex = "echo tool_success" }]
`
	require.NoError(t, os.WriteFile(configPath, []byte(confContent), 0600))

	controller, err := NewController(configPath, "test-session", "")
	require.NoError(t, err)

	callCount := 0
	mockProv := &MockProvider{
		CompleteFunc: func(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error) {
			callCount++
			if callCount == 1 {
				// First call returns a tool call
				return provider.CompletionResponse{
					ToolCalls: []provider.ToolCall{
						{
							ID:        "call_1",
							Name:      "run_command",
							Arguments: `{"command": "echo tool_success"}`,
						},
					},
				}, nil
			}
			// Second call returns final answer
			return provider.CompletionResponse{
				Content: "The tool said tool_success",
			}, nil
		},
	}
	controller.SetProvider(mockProv)

	ctx := context.Background()
	resp, err := controller.SendPrompt(ctx, "run a tool", nil)
	require.NoError(t, err)
	assert.Equal(t, "The tool said tool_success", resp)
	assert.Equal(t, 2, callCount)

	msgs := controller.Messages()
	// system, user, assistant (tool call), tool (result), assistant (final)
	// Actually controller might not have system prompt if not configured.
	// In NewController it adds system prompt if defined.
	// Let's check how many messages we have.
	assert.True(t, len(msgs) >= 4)

	lastMsg := msgs[len(msgs)-1]
	assert.Equal(t, "assistant", lastMsg.Role)
	assert.Equal(t, "The tool said tool_success", lastMsg.Content)

	toolResMsg := msgs[len(msgs)-2]
	assert.Equal(t, "tool", toolResMsg.Role)
	assert.Contains(t, toolResMsg.Content, "tool_success")
}

func TestCombineSystemMessages(t *testing.T) {
	messages := []provider.Message{
		{Role: "system", Content: "You are a helpful assistant."},
		{Role: "system", Content: "You have access to tools."},
		{Role: "user", Content: "Hello"},
		{Role: "assistant", Content: "Hi there!"},
	}

	result := CombineSystemMessages(messages)

	assert.Len(t, result, 3)
	assert.Equal(t, "system", result[0].Role)
	assert.Contains(t, result[0].Content, "You are a helpful assistant.")
	assert.Contains(t, result[0].Content, "You have access to tools.")
	assert.Equal(t, "user", result[1].Role)
	assert.Equal(t, "Hi there!", result[2].Content)
}

func TestCombineSystemMessagesEmptySystem(t *testing.T) {
	messages := []provider.Message{
		{Role: "system", Content: ""},
		{Role: "user", Content: "Hello"},
	}

	result := CombineSystemMessages(messages)

	assert.Len(t, result, 1)
	assert.Equal(t, "user", result[0].Role)
	assert.Equal(t, "Hello", result[0].Content)
}

func TestCombineSystemMessagesNoSystem(t *testing.T) {
	messages := []provider.Message{
		{Role: "user", Content: "Hello"},
		{Role: "assistant", Content: "Hi there!"},
	}

	result := CombineSystemMessages(messages)

	assert.Len(t, result, 2)
	assert.Equal(t, "user", result[0].Role)
	assert.Equal(t, "assistant", result[1].Role)
}

// TestSendPromptRejectsConcurrent verifies that a second SendPrompt while one
// is in flight fails with ErrSendInProgress instead of interleaving history
// mutations (H6 lost-update fix).
func TestSendPromptRejectsConcurrent(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	controller, err := NewController(configPath, "race-test", "")
	require.NoError(t, err)
	defer func() { _ = controller.Close() }()

	release := make(chan struct{})
	mockProv := &MockProvider{
		CompleteFunc: func(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error) {
			<-release
			return provider.CompletionResponse{Content: "done"}, nil
		},
	}
	controller.SetProvider(mockProv)

	finished := make(chan error, 1)
	go func() {
		_, err := controller.SendPrompt(context.Background(), "first", nil)
		finished <- err
	}()

	// Wait until the first send is actually inside the provider call.
	time.Sleep(100 * time.Millisecond)

	_, err = controller.SendPrompt(context.Background(), "second", nil)
	require.ErrorIs(t, err, ErrSendInProgress,
		"concurrent SendPrompt must be rejected, not interleaved")

	close(release)
	select {
	case err := <-finished:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("first SendPrompt did not complete")
	}
}

// TestReplaceAutoLoadedModels verifies auto-loaded models are swapped
// atomically per provider and manual models are preserved.
func TestReplaceAutoLoadedModels(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	controller, err := NewController(configPath, "models-test", "")
	require.NoError(t, err)
	defer func() { _ = controller.Close() }()

	controller.mu.Lock()
	controller.cfg.Models["manual-model"] = config.ModelConfig{ModelID: "manual-model"}
	controller.cfg.Models["old-auto"] = config.ModelConfig{ModelID: "old-auto", AutoLoaded: true, Provider: "provA"}
	controller.mu.Unlock()

	// Replacing provA's autos with an empty list clears its previous autos.
	controller.ReplaceAutoLoadedModels("provA", nil)
	cfg := controller.Config()
	if _, ok := cfg.Models["old-auto"]; ok {
		t.Error("previous auto-loaded model of provA should have been removed")
	}

	// Replacing for provB adds its models without touching manual entries.
	controller.ReplaceAutoLoadedModels("provB", []provider.ModelInfo{
		{ID: "new-auto-1", Provider: "provB"},
		{ID: "new-auto-2", Provider: "provB"},
	})
	cfg = controller.Config()
	for _, name := range []string{"new-auto-1", "new-auto-2"} {
		m, ok := cfg.Models[name]
		if !ok || !m.AutoLoaded || m.Provider != "provB" {
			t.Errorf("model %q missing or wrong: %+v", name, m)
		}
	}
	if _, ok := cfg.Models["manual-model"]; !ok {
		t.Error("manually configured model must be preserved")
	}

	// Replacing again for provB removes its previous autos but keeps manual.
	controller.ReplaceAutoLoadedModels("provB", []provider.ModelInfo{{ID: "new-auto-3"}})
	cfg = controller.Config()
	for _, gone := range []string{"new-auto-1", "new-auto-2"} {
		if _, ok := cfg.Models[gone]; ok {
			t.Errorf("%q should have been replaced", gone)
		}
	}
	if _, ok := cfg.Models["new-auto-3"]; !ok {
		t.Error("new-auto-3 should be present")
	}
	if _, ok := cfg.Models["manual-model"]; !ok {
		t.Error("manual model lost after replace")
	}
}

// TestConfigSnapshotIsIndependent verifies Config() returns a copy whose map
// mutations do not affect live controller state (H6 shared-config fix).
func TestConfigSnapshotIsIndependent(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	controller, err := NewController(configPath, "snap-test", "")
	require.NoError(t, err)
	defer func() { _ = controller.Close() }()

	snap := controller.Config()
	before := len(snap.Agents)
	if before == 0 {
		t.Fatal("expected at least one agent in config")
	}
	names := snap.SortedAgentNames()
	delete(snap.Agents, names[0])

	live := controller.Config()
	if len(live.Agents) != before {
		t.Fatalf("mutating the snapshot changed live state: %d -> %d agents", before, len(live.Agents))
	}
}

func agentNameForTest(cfg *config.Config) string {
	names := cfg.SortedAgentNames()
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// TestConcurrentSwitchAndPrompt is a -race smoke test: agent switches racing
// in-flight prompts must not produce data races (H6). Template resolution now
// operates on snapshots taken under the controller lock.
func TestConcurrentSwitchAndPrompt(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	controller, err := NewController(configPath, "switch-race", "")
	require.NoError(t, err)
	defer func() { _ = controller.Close() }()

	mockProv := &MockProvider{
		CompleteFunc: func(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error) {
			return provider.CompletionResponse{Content: "ok"}, nil
		},
	}
	controller.SetProvider(mockProv)

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = controller.SendPrompt(context.Background(), "prompt", nil)
		}()
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			names := controller.AgentNames()
			if len(names) > 0 {
				_ = controller.SetAgent(names[i%len(names)])
			}
		}(i)
	}
	wg.Wait()
}

// newMCPTestServer starts an in-process MCP SSE server for client tests.
func newMCPTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := server.NewMCPServer("test", "0.1.0")
	ts := server.NewTestServer(srv)
	t.Cleanup(ts.Close)
	return ts
}

func TestControllerCloseClosesMCPClients(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	ctrl, err := NewController(configPath, "mobile", "")
	require.NoError(t, err)

	ts := newMCPTestServer(t)
	client, err := mcp.NewClient(context.Background(), ts.URL+"/sse", "")
	require.NoError(t, err)

	ctrl.mu.Lock()
	ctrl.mcpClients = []*mcp.Client{client}
	ctrl.mu.Unlock()

	require.NoError(t, ctrl.Close())

	// Close must clear the tracking slice...
	ctrl.mu.Lock()
	assert.Empty(t, ctrl.mcpClients)
	ctrl.mu.Unlock()

	// ...and actually close the underlying connection: using the client
	// afterwards fails.
	_, err = client.ListTools(context.Background())
	assert.Error(t, err)
}

func TestReloadProviderClosesPreviousMCPClients(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	ctrl, err := NewController(configPath, "mobile", "")
	require.NoError(t, err)
	defer func() { _ = ctrl.Close() }()

	ts := newMCPTestServer(t)
	oldClient, err := mcp.NewClient(context.Background(), ts.URL+"/sse", "")
	require.NoError(t, err)

	ctrl.mu.Lock()
	ctrl.mcpClients = []*mcp.Client{oldClient}
	err = ctrl.reloadProviderLocked()
	ctrl.mu.Unlock()
	require.NoError(t, err)

	// The previous provider load's clients must have been released.
	_, err = oldClient.ListTools(context.Background())
	assert.Error(t, err, "expected previous MCP client to be closed after reload")
}

func TestControllerCloseIdempotent(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	ctrl, err := NewController(configPath, "mobile", "", WithTTS(true))
	require.NoError(t, err)

	require.NoError(t, ctrl.Close())
	// A second Close must not panic or error.
	require.NoError(t, ctrl.Close())
}

func TestControllerWithSessionDir(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	dirA := filepath.Join(t.TempDir(), "user-a", "sessions")
	dirB := filepath.Join(t.TempDir(), "user-b", "sessions")

	ctrlA, err := NewController(configPath, "work", "", WithSessionDir(dirA))
	require.NoError(t, err)
	defer func() { _ = ctrlA.Close() }()
	ctrlB, err := NewController(configPath, "work", "", WithSessionDir(dirB))
	require.NoError(t, err)
	defer func() { _ = ctrlB.Close() }()

	// Same session name in each controller; each persists to its own dir.
	require.NoError(t, ctrlA.SwitchSession("shared"))
	require.NoError(t, ctrlB.SwitchSession("shared"))
	require.NoError(t, ctrlA.SaveCurrentSession())

	sessionsA, err := ctrlA.ListSessions()
	require.NoError(t, err)
	sessionsB, err := ctrlB.ListSessions()
	require.NoError(t, err)

	foundA := false
	for _, s := range sessionsA {
		if strings.HasPrefix(s, "shared") {
			foundA = true
		}
	}
	require.True(t, foundA, "session not listed in override dir A")
	for _, s := range sessionsB {
		require.NotContains(t, s, "shared",
			"controller B sees controller A's session despite separate session dirs")
	}

	// The default (no override) still lands next to the config file.
	ctrlC, err := NewController(configPath, "mobile", "")
	require.NoError(t, err)
	defer func() { _ = ctrlC.Close() }()
	require.NoError(t, ctrlC.SaveCurrentSession())
	entries, err := os.ReadDir(filepath.Join(configDir, "sessions"))
	require.NoError(t, err)
	require.NotEmpty(t, entries, "default session dir should be next to config")
}

// Renaming must resolve agent-suffixed session names consistently: the
// renamed history file and all subsequent saves must land in ONE file, and
// renaming a nonexistent session must fail instead of silently creating a
// duplicate (ding-d0f9be7d).
func TestRenameSessionResolvesAgentSuffix(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	sessionDir := filepath.Join(t.TempDir(), "sessions")
	ctrl, err := NewController(configPath, "work", "", WithSessionDir(sessionDir))
	require.NoError(t, err)
	defer func() { _ = ctrl.Close() }()

	current := ctrl.CurrentSession()
	require.NotEmpty(t, current)

	// Persist something under the current (possibly suffixed) name.
	require.NoError(t, ctrl.SaveCurrentSession())

	// Rename by base name; the stored file must move to the resolved target.
	require.NoError(t, ctrl.RenameSession("work", "renamed"))
	sessions, err := ctrl.ListSessions()
	require.NoError(t, err)
	want := ctrl.CurrentSession()
	assert.Equal(t, "renamed", trimmedBase(want), "current session should keep the requested base name")
	foundOld := false
	foundNew := false
	for _, s := range sessions {
		if s == current {
			foundOld = true
		}
		if s == want {
			foundNew = true
		}
	}
	assert.True(t, foundNew, "renamed session %q should exist", want)
	assert.False(t, foundOld, "old session %q should be gone", current)
	assert.NotContains(t, sessions, "renamed",
		"bare unsuffixed duplicate must not be created when an agent is active")

	// Renaming by the RESOLVED (suffixed) current name must also re-point the
	// active session: web handlers pass CurrentSession() back as old.
	require.NoError(t, ctrl.RenameSession(want, "renamed-again"))
	assert.True(t,
		strings.HasPrefix(ctrl.CurrentSession(), "renamed-again"),
		"current session should follow a rename issued with the resolved name %q, got %q",
		want, ctrl.CurrentSession())

	// Renaming a nonexistent session is an error, not a silent create.
	err = ctrl.RenameSession("does-not-exist", "ghost")
	assert.Error(t, err)
	sessions, err = ctrl.ListSessions()
	require.NoError(t, err)
	for _, s := range sessions {
		assert.NotContains(t, s, "ghost", "failed rename must not create the target")
	}
}

// trimmedBase strips a trailing -<agent> suffix heuristically for assertions:
// it returns the part of the name before the last dash-separated segment that
// follows the requested base word. Good enough for these tests only.
func trimmedBase(name string) string {
	if i := strings.Index(name, "-"); i >= 0 {
		return name[:i]
	}
	return name
}

// M13: SetProviderByName must resolve the model against the NEW provider's
// model list instead of leaving the previous provider's model config.
func TestSetProviderByNameResolvesModel(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	// Two mock OpenAI-compatible servers exposing different model lists.
	newProvSrv := func(models ...string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/models" {
				http.NotFound(w, r)
				return
			}
			type mdl struct {
				ID string `json:"id"`
			}
			type list struct {
				Object string `json:"object"`
				Data   []mdl  `json:"data"`
			}
			data := make([]mdl, len(models))
			for i, m := range models {
				data[i] = mdl{ID: m}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(list{Object: "list", Data: data})
		}))
	}
	srvA := newProvSrv("model-a")
	defer srvA.Close()
	srvB := newProvSrv("model-b")
	defer srvB.Close()

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	content := fmt.Sprintf(`
[agents.default]
provider = "provA"
model = "m"

[providers.provA]
engine = "openai"
base_url = "%s"

[providers.provB]
engine = "openai"
base_url = "%s"

[models.m]
model_id = "model-[ab]"
match_mode = "regex"
`, srvA.URL, srvB.URL)
	require.NoError(t, os.WriteFile(configPath, []byte(content), 0600))

	ctrl, err := NewController(configPath, "mobile", "")
	require.NoError(t, err)
	defer func() { _ = ctrl.Close() }()

	assert.Equal(t, "model-a", ctrl.CurrentModelName())

	require.NoError(t, ctrl.SetProviderByName("provB"))
	assert.Equal(t, "model-b", ctrl.CurrentModelName(),
		"switching provider must re-resolve the model against the new provider")
}

// Deleting/clearing a never-persisted session must not surface an error:
// Manager.Delete failures are matched via the chat.ErrNotExist sentinel
// (previously a string comparison on the error text).
func TestControllerDeleteNonexistentSessionIgnored(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	// Sentinel wraps correctly and matches with errors.Is.
	err = fmt.Errorf("session %q %w", "ghost", chat.ErrNotExist)
	assert.ErrorIs(t, err, chat.ErrNotExist)

	controller, err := NewController(configPath, "in-memory-only", "")
	require.NoError(t, err)

	// Session exists only in memory; Delete must be a no-op, not an error.
	assert.NoError(t, controller.ClearSession())
	assert.NoError(t, controller.DeleteSession("never-persisted"))
}

// TestControllerBootsWithCorruptCurrentSessionFile covers ding-f632aa62: a
// corrupt current session file used to fail NewController and 500 every web
// API request for that user. The controller must construct, start with a fresh
// transcript, and keep working (list + save) with the damaged file preserved
// under a quarantine name.
func TestControllerBootsWithCorruptCurrentSessionFile(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	sessionDir := filepath.Join(t.TempDir(), "sessions")

	// Discover the stored (agent-suffixed) session name, then damage its file.
	probe, err := NewController(configPath, "work", "", WithSessionDir(sessionDir))
	require.NoError(t, err)
	sessionName := probe.CurrentSession()
	require.NotEmpty(t, sessionName)
	require.NoError(t, probe.Close())

	corruptBody := []byte("garbage that is not a json message\n")
	sessionPath := filepath.Join(sessionDir, sessionName+".json")
	require.NoError(t, os.MkdirAll(sessionDir, 0700))
	require.NoError(t, os.WriteFile(sessionPath, corruptBody, 0600))

	ctrl, err := NewController(configPath, "work", "", WithSessionDir(sessionDir))
	require.NoError(t, err, "a corrupt session file must not fail controller construction")
	defer func() { _ = ctrl.Close() }()

	// Fresh transcript: no restored user/assistant turns.
	for _, msg := range ctrl.Messages() {
		assert.NotEqual(t, "user", msg.Role, "corrupt history must not appear in a fresh transcript")
	}

	// The damaged file is preserved for later inspection.
	preserved, err := os.ReadFile(sessionPath + ".corrupt")
	require.NoError(t, err)
	assert.Equal(t, corruptBody, preserved)
	_, statErr := os.Stat(sessionPath)
	assert.True(t, os.IsNotExist(statErr), "corrupt file should be moved out of the live path")

	// The controller is usable: listing and saving a new transcript work.
	require.NoError(t, ctrl.SaveCurrentSession())
	sessions, err := ctrl.ListSessions()
	require.NoError(t, err)
	assert.Contains(t, sessions, sessionName)
	assert.NotContains(t, sessions, sessionName+".json.corrupt")
}

// TestControllerSwitchToCorruptSessionFile verifies the recovery also happens
// on a session switch, not only at boot.
func TestControllerSwitchToCorruptSessionFile(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	sessionDir := filepath.Join(t.TempDir(), "sessions")
	ctrl, err := NewController(configPath, "work", "", WithSessionDir(sessionDir))
	require.NoError(t, err)
	defer func() { _ = ctrl.Close() }()

	stored := ctrl.ResolveSessionName("damaged")
	require.NotEmpty(t, stored)
	require.NoError(t, os.WriteFile(filepath.Join(sessionDir, stored+".json"), []byte("{oops\n"), 0600))

	require.NoError(t, ctrl.SwitchSession("damaged"), "switching to a corrupt session must not error")
	for _, msg := range ctrl.Messages() {
		assert.NotEqual(t, "user", msg.Role)
	}
	require.NoError(t, ctrl.SaveCurrentSession())
	_, err = os.Stat(filepath.Join(sessionDir, stored+".json.corrupt"))
	require.NoError(t, err, "damaged file should be quarantined after the switch")
}

// A turn stopped mid-stream must persist what the user already watched: the
// session file ends with the user message plus the partial assistant reply,
// so a reload does not show a dangling unanswered user turn
// (ding-04926f62).
func TestSendPromptAbortedTurnPersistsPartialReply(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	sessionDir := filepath.Join(t.TempDir(), "sessions")
	controller, err := NewController(configPath, "stop-test", "", WithSessionDir(sessionDir))
	require.NoError(t, err)
	defer func() { _ = controller.Close() }()

	mockProv := &MockProvider{
		CompleteFunc: func(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error) {
			// Simulate the client aborting a stream after some text arrived.
			if req.StreamFunc != nil {
				req.StreamFunc("partial ")
				req.StreamFunc("answer")
			}
			return provider.CompletionResponse{Content: "partial answer"},
				&provider.PartialError{Content: "partial answer", Err: context.Canceled}
		},
	}
	controller.SetProvider(mockProv)

	resp, err := controller.SendPrompt(context.Background(), "hello", func(string) {})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, "partial answer", resp)

	// In-memory transcript ends with user + partial assistant.
	msgs := controller.Messages()
	require.GreaterOrEqual(t, len(msgs), 2)
	last := msgs[len(msgs)-1]
	assert.Equal(t, "assistant", last.Role)
	assert.Equal(t, "partial answer", last.Content)
	assert.Equal(t, "user", msgs[len(msgs)-2].Role)
	assert.Equal(t, "hello", msgs[len(msgs)-2].Content)

	// The same must be on disk.
	path := filepath.Join(sessionDir, controller.CurrentSession()+".json")
	raw, err := os.ReadFile(path)
	require.NoError(t, err, "session file should exist after an aborted turn")

	var onDisk []provider.Message
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var m provider.Message
		require.NoError(t, json.Unmarshal([]byte(line), &m))
		onDisk = append(onDisk, m)
	}
	require.GreaterOrEqual(t, len(onDisk), 2)
	assert.Equal(t, "user", onDisk[len(onDisk)-2].Role)
	assert.Equal(t, "hello", onDisk[len(onDisk)-2].Content)
	assert.Equal(t, "assistant", onDisk[len(onDisk)-1].Role)
	assert.Equal(t, "partial answer", onDisk[len(onDisk)-1].Content)
}

// --- ding-c85c8a9d: mid-send session/agent switches -------------------------

// writeTwoAgentConfig writes a config with two agents sharing one (mock)
// OpenAI-compatible provider, so agent switches can be exercised without
// touching the network.
func writeTwoAgentConfig(t *testing.T) string {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"object": "list",
			"data":   []map[string]string{{"id": "model-a"}},
		})
	}))
	t.Cleanup(srv.Close)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	content := fmt.Sprintf(`
[agents.alpha]
provider = "provA"
model = "m"

[agents.beta]
provider = "provA"
model = "m"

[providers.provA]
engine = "openai"
base_url = "%s"

[models.m]
model_id = "model-a"
`, srv.URL)
	require.NoError(t, os.WriteFile(configPath, []byte(content), 0600))
	return configPath
}

// echoMockProvider replies to the last user message so a transcript can be
// attributed to the session it came from.
func echoMockProvider() *MockProvider {
	return &MockProvider{
		CompleteFunc: func(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error) {
			last := ""
			for _, m := range req.Messages {
				if m.Role == "user" {
					last = m.Content
				}
			}
			return provider.CompletionResponse{Content: "reply to " + last}, nil
		},
	}
}

// newBlockingMockProvider signals reached when the completion starts and waits
// for release before answering, so a test can act while a send is in flight.
func newBlockingMockProvider(reached chan<- struct{}, release <-chan struct{}, reply string) *MockProvider {
	var once sync.Once
	return &MockProvider{
		CompleteFunc: func(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error) {
			once.Do(func() { close(reached) })
			<-release
			return provider.CompletionResponse{Content: reply}, nil
		},
	}
}

func waitSendDone(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("SendPrompt did not complete")
		return nil
	}
}

// readSessionMessages parses a session file straight from disk so assertions
// are made against persisted transcript content, not just in-memory state.
func readSessionMessages(t *testing.T, dir, name string) []provider.Message {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, name+".json"))
	require.NoError(t, err, "reading session file for %q", name)
	var msgs []provider.Message
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var m provider.Message
		require.NoError(t, json.Unmarshal([]byte(line), &m))
		msgs = append(msgs, m)
	}
	return msgs
}

func hasUserMessage(msgs []provider.Message, content string) bool {
	for _, m := range msgs {
		if m.Role == "user" && m.Content == content {
			return true
		}
	}
	return false
}

func hasAssistantMessage(msgs []provider.Message, content string) bool {
	for _, m := range msgs {
		if m.Role == "assistant" && m.Content == content {
			return true
		}
	}
	return false
}

// A switch mid-send must fail fast (ErrSendInProgress), the streaming turn must
// stay in the session it started in, and the two session files must never
// contain each other's conversation (ding-c85c8a9d).
func TestSwitchSessionMidSendKeepsTranscriptsSeparate(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	sessionDir := filepath.Join(t.TempDir(), "sessions")
	ctrl, err := NewController(configPath, "alpha-chat", "", WithSessionDir(sessionDir))
	require.NoError(t, err)
	defer func() { _ = ctrl.Close() }()

	reached := make(chan struct{})
	release := make(chan struct{})
	ctrl.SetProvider(newBlockingMockProvider(reached, release, "reply to first question"))

	done := make(chan error, 1)
	go func() {
		_, sendErr := ctrl.SendPrompt(context.Background(), "first question", nil)
		done <- sendErr
	}()

	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("send never reached the provider")
	}

	firstSession := ctrl.CurrentSession()
	require.ErrorIs(t, ctrl.SwitchSession("second"), ErrSendInProgress,
		"switching session while a turn streams must be refused")
	assert.Equal(t, firstSession, ctrl.CurrentSession(), "refused switch must not move the controller")

	close(release)
	require.NoError(t, waitSendDone(t, done))

	// The turn landed in the session it started in and nowhere else.
	firstMsgs := readSessionMessages(t, sessionDir, firstSession)
	assert.True(t, hasUserMessage(firstMsgs, "first question"))
	assert.True(t, hasAssistantMessage(firstMsgs, "reply to first question"))

	secondSession := ctrl.ResolveSessionName("second")
	_, statErr := os.Stat(filepath.Join(sessionDir, secondSession+".json"))
	assert.True(t, os.IsNotExist(statErr), "the refused switch must not create a session file")

	// Once the turn is over the switch works, and the sessions stay separate.
	require.NoError(t, ctrl.SwitchSession("second"))
	for _, msg := range ctrl.Messages() {
		assert.NotEqual(t, "user", msg.Role, "fresh session must not inherit the previous transcript")
	}

	ctrl.SetProvider(echoMockProvider())
	_, err = ctrl.SendPrompt(context.Background(), "second question", nil)
	require.NoError(t, err)

	firstMsgs = readSessionMessages(t, sessionDir, firstSession)
	assert.True(t, hasUserMessage(firstMsgs, "first question"))
	assert.False(t, hasUserMessage(firstMsgs, "second question"),
		"first session file was overwritten with the second conversation")

	secondMsgs := readSessionMessages(t, sessionDir, secondSession)
	assert.True(t, hasUserMessage(secondMsgs, "second question"))
	assert.False(t, hasUserMessage(secondMsgs, "first question"),
		"second session file inherited the first conversation")
}

// The commit hook must persist the turn to the snapshotted session but adopt
// the transcript in memory only while the controller still points there. A
// switch that slips past the gate must not overwrite the new session's state.
func TestCommitDoesNotOverwriteSwitchedSession(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	sessionDir := filepath.Join(t.TempDir(), "sessions")
	ctrl, err := NewController(configPath, "first", "", WithSessionDir(sessionDir))
	require.NoError(t, err)
	defer func() { _ = ctrl.Close() }()

	reached := make(chan struct{})
	release := make(chan struct{})
	ctrl.SetProvider(newBlockingMockProvider(reached, release, "reply in first"))

	done := make(chan error, 1)
	go func() {
		_, sendErr := ctrl.SendPrompt(context.Background(), "question in first", nil)
		done <- sendErr
	}()

	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("send never reached the provider")
	}

	firstSession := ctrl.CurrentSession()
	secondSession := ctrl.ResolveSessionName("second")

	// Force the switch the send gate normally rejects, so the commit path's
	// identity check is what protects the new session.
	ctrl.mu.Lock()
	ctrl.sessionBase = "second"
	require.NoError(t, ctrl.loadHistoryLocked())
	ctrl.mu.Unlock()

	close(release)
	require.NoError(t, waitSendDone(t, done))

	// The turn is persisted where it started...
	firstMsgs := readSessionMessages(t, sessionDir, firstSession)
	assert.True(t, hasUserMessage(firstMsgs, "question in first"))
	assert.True(t, hasAssistantMessage(firstMsgs, "reply in first"))

	// ...and the live transcript still belongs to the new session.
	for _, msg := range ctrl.Messages() {
		assert.NotEqual(t, "user", msg.Role,
			"the finished turn overwrote the switched-to session's transcript")
		assert.NotEqual(t, "reply in first", msg.Content)
	}

	_, statErr := os.Stat(filepath.Join(sessionDir, secondSession+".json"))
	assert.True(t, os.IsNotExist(statErr),
		"the switched-to session must not gain the other session's transcript")

	// And saving the new session does not carry the old turn over.
	require.NoError(t, ctrl.SaveCurrentSession())
	for _, msg := range readSessionMessages(t, sessionDir, secondSession) {
		assert.NotEqual(t, "user", msg.Role)
	}
}

// Agent switches must re-point the session namespace: each agent keeps its own
// suffixed file, the controller continues in the new agent's session, and a
// base name that already carries the old agent's suffix is not compounded
// (ding-c85c8a9d).
func TestSetAgentRepointsSessionNamespace(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configPath := writeTwoAgentConfig(t)
	sessionDir := filepath.Join(t.TempDir(), "sessions")

	ctrl, err := NewController(configPath, "work", "alpha", WithSessionDir(sessionDir))
	require.NoError(t, err)
	defer func() { _ = ctrl.Close() }()

	ctrl.SetProvider(echoMockProvider())
	_, err = ctrl.SendPrompt(context.Background(), "alpha question", nil)
	require.NoError(t, err)

	alphaSession := ctrl.CurrentSession()
	require.Equal(t, "work-alpha", alphaSession)
	alphaBefore := readSessionMessages(t, sessionDir, alphaSession)
	require.True(t, hasUserMessage(alphaBefore, "alpha question"))

	// Switch agents: same base, new namespace, fresh history.
	require.NoError(t, ctrl.SetAgent("beta"))
	assert.Equal(t, "work-beta", ctrl.CurrentSession(),
		"agent switch must land in the new agent's own session namespace")
	for _, msg := range ctrl.Messages() {
		assert.NotEqual(t, "user", msg.Role, "the new agent must not inherit the old agent's transcript")
	}

	// SetAgent rebuilds the provider from config, so re-install the mock.
	ctrl.SetProvider(echoMockProvider())
	_, err = ctrl.SendPrompt(context.Background(), "beta question", nil)
	require.NoError(t, err)
	assert.Equal(t, "work-beta", ctrl.CurrentSession())

	assert.Equal(t, alphaBefore, readSessionMessages(t, sessionDir, alphaSession),
		"the previous agent's transcript file must stay untouched")

	betaMsgs := readSessionMessages(t, sessionDir, "work-beta")
	assert.True(t, hasUserMessage(betaMsgs, "beta question"))
	assert.False(t, hasUserMessage(betaMsgs, "alpha question"),
		"the old agent's transcript leaked into the new agent's file")

	// Switching back loads alpha's own conversation again.
	require.NoError(t, ctrl.SetAgent("alpha"))
	assert.Equal(t, "work-alpha", ctrl.CurrentSession())
	assert.True(t, hasUserMessage(ctrl.Messages(), "alpha question"),
		"switching back must restore the agent's own transcript")

	// A base carrying the stored (suffixed) name must not accumulate suffixes.
	require.NoError(t, ctrl.SwitchSession(alphaSession))
	require.Equal(t, alphaSession, ctrl.CurrentSession())
	require.NoError(t, ctrl.SetAgent("beta"))
	assert.Equal(t, "work-beta", ctrl.CurrentSession(),
		"agent switch compounded the previous agent's suffix onto the base name")
	assert.True(t, hasUserMessage(ctrl.Messages(), "beta question"),
		"the new agent's transcript should be loaded, not a fresh one")
}

// Mutations of the CURRENT session must fail fast while a turn streams;
// mutations that only touch other session files must still succeed.
func TestSessionMutationsDuringSend(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configPath := writeTwoAgentConfig(t)
	sessionDir := filepath.Join(t.TempDir(), "sessions")

	ctrl, err := NewController(configPath, "work", "alpha", WithSessionDir(sessionDir))
	require.NoError(t, err)
	defer func() { _ = ctrl.Close() }()

	current := ctrl.CurrentSession()
	require.Equal(t, "work-alpha", current)

	// Two other sessions exist on disk.
	otherSession := ctrl.ResolveSessionName("other")
	spareSession := ctrl.ResolveSessionName("spare")
	require.NoError(t, ctrl.sessionMgr.Save(otherSession, []provider.Message{{Role: "user", Content: "other chat"}}))
	require.NoError(t, ctrl.sessionMgr.Save(spareSession, []provider.Message{{Role: "user", Content: "spare chat"}}))

	reached := make(chan struct{})
	release := make(chan struct{})
	ctrl.SetProvider(newBlockingMockProvider(reached, release, "reply"))

	done := make(chan error, 1)
	go func() {
		_, sendErr := ctrl.SendPrompt(context.Background(), "in flight", nil)
		done <- sendErr
	}()

	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("send never reached the provider")
	}

	// Current-session mutations are refused.
	assert.ErrorIs(t, ctrl.SwitchSession("elsewhere"), ErrSendInProgress)
	assert.ErrorIs(t, ctrl.ResetSession(), ErrSendInProgress)
	assert.ErrorIs(t, ctrl.ClearSession(), ErrSendInProgress)
	assert.ErrorIs(t, ctrl.SetAgent("beta"), ErrSendInProgress)
	assert.ErrorIs(t, ctrl.ReloadConfig(), ErrSendInProgress)
	assert.ErrorIs(t, ctrl.RenameSession(current, "renamed"), ErrSendInProgress)
	assert.ErrorIs(t, ctrl.DeleteSession(current), ErrSendInProgress)

	// None of those refusals may have changed controller state.
	assert.Equal(t, "alpha", ctrl.ActiveAgent())
	assert.Equal(t, current, ctrl.CurrentSession())
	_, statErr := os.Stat(filepath.Join(sessionDir, current+".json"))
	assert.False(t, os.IsNotExist(statErr), "a refused delete must not lose the session file")

	// Non-current file operations stay available mid-send.
	assert.NoError(t, ctrl.RenameSession(otherSession, "other-renamed"),
		"renaming a non-current session must not be blocked by a send")
	assert.NoError(t, ctrl.DeleteSession(spareSession),
		"deleting a non-current session must not be blocked by a send")
	sessions, err := ctrl.ListSessions()
	require.NoError(t, err)
	assert.Contains(t, sessions, ctrl.ResolveSessionName("other-renamed"))
	assert.NotContains(t, sessions, spareSession)

	close(release)
	require.NoError(t, waitSendDone(t, done))

	// With the turn finished the same mutations succeed again.
	require.NoError(t, ctrl.SwitchSession("elsewhere"))
	assert.Equal(t, ctrl.ResolveSessionName("elsewhere"), ctrl.CurrentSession())
}
