package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runCommandArgs builds the JSON arguments a run_command call carries.
func runCommandArgs(t *testing.T, command string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"command": command})
	require.NoError(t, err)
	return string(b)
}

// loadConfig writes content to a temporary config file and loads it.
func loadConfig(t *testing.T, content string) *config.Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	cfg, err := config.Load(path)
	require.NoError(t, err)
	return cfg
}

// defaultAgent returns the agent the built-in config resolves by default.
func defaultAgent(t *testing.T, cfg *config.Config) config.AgentConfig {
	t.Helper()
	agent, ok := cfg.Agents["default"]
	require.True(t, ok, "the config must define a default agent")
	return agent
}

// TestBuildToolsDefaultConfigEnablesTools is the regression for ding-65e315df:
// on the shipped default config tools were disabled, so switching the UI
// toggle on wrote disable_tools = false and the next rebuild still reported
// tools off. With the shipped allow list, tools are on from the first build.
func TestBuildToolsDefaultConfigEnablesTools(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	_, err := config.EnsureConfigFile(path)
	require.NoError(t, err)
	cfg, err := config.Load(path)
	require.NoError(t, err)

	registry, enabled, clients, err := buildTools(context.Background(), cfg, defaultAgent(t, cfg))
	require.NoError(t, err)
	defer closeMCPClients(clients)

	assert.True(t, enabled, "tools must be enabled on the shipped default config")

	runTool, ok := registry.Get("run_command")
	require.True(t, ok)
	_, execErr := runTool.Execute(context.Background(), runCommandArgs(t, "rm -rf /"))
	require.Error(t, execErr, "the default allow list must not permit destructive commands")
	assert.Contains(t, execErr.Error(), "denied by tool policy")
}

// TestBuildToolsPolicyStates covers the three states of the policy as
// buildTools sees them, including the empty allow list that allows nothing.
func TestBuildToolsPolicyStates(t *testing.T) {
	tests := []struct {
		name string
		toml string
		want bool
	}{
		{
			name: "empty allow list allows nothing",
			toml: "[tool_policy]\nallow_list = []\n",
			want: false,
		},
		{
			name: "absent allow list allows nothing",
			toml: "[tool_policy]\ndeny_list = []\n",
			want: false,
		},
		{
			name: "allow_all with no list enables tools",
			toml: "[tool_policy]\nallow_all = true\n",
			want: true,
		},
		{
			name: "allow_all with an empty list enables tools",
			toml: "[tool_policy]\nallow_all = true\nallow_list = []\n",
			want: true,
		},
		{
			name: "allow list alone enables tools",
			toml: "[[tool_policy.allow_list]]\ntool = \"run_command\"\nexact = [\"ls\"]\n",
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := loadConfig(t, tc.toml)
			_, enabled, clients, err := buildTools(context.Background(), cfg, defaultAgent(t, cfg))
			require.NoError(t, err)
			defer closeMCPClients(clients)
			assert.Equal(t, tc.want, enabled)
		})
	}
}

// TestBuildToolsAllowAllGrantsEveryRegisteredTool checks that allow_all flows
// through the same policy checker the tool executes with: every tool in the
// registry accepts a call the allow list would have refused.
func TestBuildToolsAllowAllGrantsEveryRegisteredTool(t *testing.T) {
	cfg := loadConfig(t, "[tool_policy]\nallow_all = true\n")
	registry, enabled, clients, err := buildTools(context.Background(), cfg, defaultAgent(t, cfg))
	require.NoError(t, err)
	defer closeMCPClients(clients)
	require.True(t, enabled)

	// Every registered tool must be reachable by name under allow_all. The
	// registry only carries tools, so checking the policy directly is enough.
	pc, err := tool.NewPolicyChecker(cfg.ToolPolicy)
	require.NoError(t, err)
	registered := registry.List()
	require.NotEmpty(t, registered)
	for _, def := range registered {
		assert.True(t, pc.IsAllowed(def.Name, runCommandArgs(t, "rm -rf /")),
			"allow_all must grant registered tool %q", def.Name)
	}

	// The registry carries run_command by default; its checker must agree with
	// the policy that enabled the tool in the first place.
	runTool, ok := registry.Get("run_command")
	require.True(t, ok)
	concrete, ok := runTool.(*tool.RunCommandTool)
	require.True(t, ok)
	require.NotNil(t, concrete.Policy)
	assert.True(t, concrete.Policy.IsAllowed("run_command", runCommandArgs(t, "rm -rf /")),
		"the installed checker must carry allow_all")
}

// TestBuildToolsPerAgentPolicyOverride: a per-agent policy replaces the global
// one wholesale, allow_all included, in both directions.
func TestBuildToolsPerAgentPolicyOverride(t *testing.T) {
	t.Run("agent allow_all lifts a restricted global policy", func(t *testing.T) {
		cfg := loadConfig(t, `
[tool_policy]
allow_list = []

[agents.default]
provider = "openai"
model    = "gpt4o"

[agents.default.tool_policy]
allow_all = true
`)
		_, enabled, clients, err := buildTools(context.Background(), cfg, defaultAgent(t, cfg))
		require.NoError(t, err)
		defer closeMCPClients(clients)
		assert.True(t, enabled)
	})

	t.Run("agent empty policy disables tools despite a global allow_all", func(t *testing.T) {
		cfg := loadConfig(t, `
[tool_policy]
allow_all = true

[agents.default]
provider = "openai"
model    = "gpt4o"

[agents.default.tool_policy]
allow_all = false
allow_list = []
`)
		_, enabled, clients, err := buildTools(context.Background(), cfg, defaultAgent(t, cfg))
		require.NoError(t, err)
		defer closeMCPClients(clients)
		assert.False(t, enabled, "the per-agent policy replaces the global allow_all")
	})
}

// TestBuildToolsDisableToolsStillWins: disable_tools (global or per agent)
// switches tools off whatever the policy grants.
func TestBuildToolsDisableToolsStillWins(t *testing.T) {
	cfg := loadConfig(t, "disable_tools = true\n[tool_policy]\nallow_all = true\n")
	_, enabled, clients, err := buildTools(context.Background(), cfg, defaultAgent(t, cfg))
	require.NoError(t, err)
	defer closeMCPClients(clients)
	assert.False(t, enabled)

	cfg = loadConfig(t, "disable_tools = false\n[tool_policy]\nallow_all = true\n\n[agents.default]\nprovider = \"openai\"\nmodel = \"gpt4o\"\ndisable_tools = true\n")
	_, enabled, clients, err = buildTools(context.Background(), cfg, defaultAgent(t, cfg))
	require.NoError(t, err)
	defer closeMCPClients(clients)
	assert.False(t, enabled)
}
