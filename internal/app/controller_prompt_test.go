package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── System prompt / transcript hygiene (ding-3739bb9e) ───────────────────
//
// The system-role messages (agent system prompt, ZOP.md, tools notice) belong
// to the in-memory transcript only. They must never be written to a session
// file: a saved copy froze the prompt captured at the first send, so editing
// an agent's prompt (or ZOP.md) never reached existing sessions.

// setAgentSystemPrompt persists a system prompt for the default agent, the
// way the settings UI does it (load-mutate-save of the raw config).
func setAgentSystemPrompt(t *testing.T, path, systemPrompt string) {
	t.Helper()
	require.NoError(t, config.UpdateRaw(path, func(raw config.RawConfig) error {
		agents := raw.EnsureSection("agents")
		acfg, ok := agents["default"].(map[string]interface{})
		if !ok {
			acfg = make(map[string]interface{})
		}
		acfg["system_prompt"] = systemPrompt
		agents["default"] = acfg
		return nil
	}))
}

// allowRunCommand persists a tool policy that lets run_command execute the
// harmless echo this file uses.
func allowRunCommand(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, config.UpdateRaw(path, func(raw config.RawConfig) error {
		policy := raw.EnsureSection("tool_policy")
		policy["allow_list"] = []interface{}{
			map[string]interface{}{"tool": "run_command", "regex": "echo tool_success"},
		}
		return nil
	}))
}

// disableTools persists the global disable_tools switch, so a test controller
// runs without tools even though the shipped default config grants a set of
// read-only commands.
func disableTools(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, config.UpdateRaw(path, func(raw config.RawConfig) error {
		raw["disable_tools"] = true
		return nil
	}))
}

// newPromptTestController builds a controller over a fresh config + sessions
// dir. withTools false turns tools off explicitly: the shipped default policy
// allows tools, and an enabled tool set adds a system notice to the prompt.
// The caller closes the controller.
func newPromptTestController(t *testing.T, systemPrompt string, withTools bool) (*Controller, string, string) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)
	setAgentSystemPrompt(t, configPath, systemPrompt)
	if withTools {
		allowRunCommand(t, configPath)
	} else {
		disableTools(t, configPath)
	}

	sessionDir := filepath.Join(t.TempDir(), "sessions")
	ctrl, err := NewController(configPath, "prompt-test", "", WithSessionDir(sessionDir))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ctrl.Close() })
	return ctrl, configPath, sessionDir
}

// staticProvider always answers with content.
func staticProvider(content string) *MockProvider {
	return &MockProvider{
		CompleteFunc: func(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error) {
			return provider.CompletionResponse{Content: content}, nil
		},
	}
}

func TestSessionFileHasNoSystemMessages(t *testing.T) {
	ctrl, _, sessionDir := newPromptTestController(t, "FIRST SYSTEM PROMPT", false)
	ctrl.SetProvider(staticProvider("the answer"))

	_, err := ctrl.SendPrompt(context.Background(), "hello there", nil)
	require.NoError(t, err)

	// The in-memory transcript keeps the system prefix for the next send.
	msgs := ctrl.Messages()
	require.NotEmpty(t, msgs)
	require.Equal(t, "system", msgs[0].Role, "in-memory transcript lost its system prefix")
	require.Contains(t, msgs[0].Content, "FIRST SYSTEM PROMPT")

	// The session file must not contain it.
	stored := ctrl.CurrentSession()
	fileMsgs := readSessionMessages(t, sessionDir, stored)
	require.NotEmpty(t, fileMsgs)
	for _, m := range fileMsgs {
		require.NotEqual(t, "system", m.Role,
			"session file %q persisted a system-role message", stored)
	}
	raw, err := os.ReadFile(filepath.Join(sessionDir, stored+".json"))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "FIRST SYSTEM PROMPT",
		"the system prompt was baked into the session file")
	require.NotContains(t, string(raw), `"role":"system"`)
}

// TestReloadUsesEditedSystemPrompt is the regression that matters: after the
// agent's system_prompt changes in config, reopening the session must use the
// NEW prompt while keeping the conversation.
func TestReloadUsesEditedSystemPrompt(t *testing.T) {
	ctrl, configPath, _ := newPromptTestController(t, "FIRST SYSTEM PROMPT", false)
	ctrl.SetProvider(staticProvider("first answer"))

	_, err := ctrl.SendPrompt(context.Background(), "remember me", nil)
	require.NoError(t, err)

	setAgentSystemPrompt(t, configPath, "SECOND SYSTEM PROMPT")
	require.NoError(t, ctrl.ReloadConfig())

	msgs := ctrl.Messages()
	require.NotEmpty(t, msgs)
	require.Equal(t, "system", msgs[0].Role)
	assert.Contains(t, msgs[0].Content, "SECOND SYSTEM PROMPT",
		"reload kept the system prompt captured at the first send")
	assert.NotContains(t, msgs[0].Content, "FIRST SYSTEM PROMPT")
	assert.True(t, hasUserMessage(msgs, "remember me"), "reload lost the conversation")
	assert.True(t, hasAssistantMessage(msgs, "first answer"))

	// A rebuilt controller over the same session dir behaves identically.
	ctrl2, err := NewController(configPath, "prompt-test", "", WithSessionDir(ctrl.sessionDir))
	require.NoError(t, err)
	defer func() { _ = ctrl2.Close() }()
	ctrl2Msgs := ctrl2.Messages()
	require.NotEmpty(t, ctrl2Msgs)
	assert.Contains(t, ctrl2Msgs[0].Content, "SECOND SYSTEM PROMPT")
	assert.True(t, hasUserMessage(ctrl2Msgs, "remember me"))
}

// TestLegacySessionSystemLineIsReplaced loads a session file written by an
// older version (system line included) and checks the loaded transcript holds
// ONE fresh prefix, not the stale saved one.
func TestLegacySessionSystemLineIsReplaced(t *testing.T) {
	ctrl, _, sessionDir := newPromptTestController(t, "FRESH PROMPT", false)

	stored := ctrl.CurrentSession()
	legacy := `{"role":"system","content":"STALE SAVED PROMPT"}` + "\n" +
		`{"role":"user","content":"old question"}` + "\n" +
		`{"role":"assistant","content":"old answer"}` + "\n"
	path := filepath.Join(sessionDir, stored+".json")
	require.NoError(t, os.WriteFile(path, []byte(legacy), 0600))

	require.NoError(t, ctrl.SwitchSession(stored))

	var systemMsgs []provider.Message
	for _, m := range ctrl.Messages() {
		if m.Role == "system" {
			systemMsgs = append(systemMsgs, m)
		}
	}
	require.Len(t, systemMsgs, 1, "expected exactly one rebuilt system message")
	assert.Contains(t, systemMsgs[0].Content, "FRESH PROMPT")
	assert.NotContains(t, systemMsgs[0].Content, "STALE SAVED PROMPT")
	assert.True(t, hasUserMessage(ctrl.Messages(), "old question"))

	// Saving that loaded transcript must not write the system prefix back.
	require.NoError(t, ctrl.SaveCurrentSession())
	for _, m := range readSessionMessages(t, sessionDir, stored) {
		assert.NotEqual(t, "system", m.Role)
	}
}

// TestToolRoundIsReportedOutOfBandAndNotPersisted drives a tool-call round and
// checks the progress notice reaches the caller's status callback only: it is
// not part of the streamed assistant text and never reaches the session file.
func TestToolRoundIsReportedOutOfBandAndNotPersisted(t *testing.T) {
	ctrl, _, sessionDir := newPromptTestController(t, "SYSTEM PROMPT", true)

	callCount := 0
	ctrl.SetProvider(&MockProvider{
		CompleteFunc: func(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error) {
			callCount++
			if callCount == 1 {
				return provider.CompletionResponse{
					ToolCalls: []provider.ToolCall{{
						ID:        "call_1",
						Name:      "run_command",
						Arguments: `{"command": "echo tool_success"}`,
					}},
				}, nil
			}
			return provider.CompletionResponse{Content: "final answer"}, nil
		},
	})

	var chunks []string
	var statuses []string
	streamFunc := func(chunk string) { chunks = append(chunks, chunk) }
	statusFunc := func(status string) { statuses = append(statuses, status) }

	resp, err := ctrl.SendPromptWithStatus(context.Background(), "run a tool", streamFunc, statusFunc)
	require.NoError(t, err)
	assert.Equal(t, "final answer", resp)
	assert.Equal(t, []string{"tool round"}, statuses, "the tool round must be reported out of band")

	streamed := strings.Join(chunks, "")
	assert.NotContains(t, streamed, "[tool calling...]",
		"the tool-round marker still leaked into the streamed assistant text")

	stored := ctrl.CurrentSession()
	raw, err := os.ReadFile(filepath.Join(sessionDir, stored+".json"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "[tool calling...]",
		"the tool-round marker was persisted into the session file")
	assert.NotContains(t, string(raw), `"role":"system"`)

	for _, m := range ctrl.Messages() {
		assert.NotContains(t, m.Content, "[tool calling...]",
			"the marker is in the in-memory transcript")
	}
}
