package config_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestToolPolicyToolsAllowed pins the three states of a tool policy:
// allow_all grants everything, a non-empty allow list grants its entries, and
// an empty allow list without allow_all grants nothing.
func TestToolPolicyToolsAllowed(t *testing.T) {
	tests := []struct {
		name   string
		policy config.ToolPolicy
		want   bool
	}{
		{
			name:   "empty policy allows nothing",
			policy: config.ToolPolicy{},
			want:   false,
		},
		{
			name:   "explicit empty allow list allows nothing",
			policy: config.ToolPolicy{AllowList: []config.ToolEntry{}},
			want:   false,
		},
		{
			name:   "allow list with an entry allows tools",
			policy: config.ToolPolicy{AllowList: []config.ToolEntry{{Tool: "run_command"}}},
			want:   true,
		},
		{
			name:   "allow_all allows tools without a list",
			policy: config.ToolPolicy{AllowAll: true},
			want:   true,
		},
		{
			name: "allow_all allows tools with an empty list",
			policy: config.ToolPolicy{
				AllowAll:  true,
				AllowList: []config.ToolEntry{},
			},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.policy.ToolsAllowed())
		})
	}
}

// TestLoadAllowAllConfig: allow_all lives at tool_policy.allow_all and is
// honoured when the section carries no allow_list at all.
func TestLoadAllowAllConfig(t *testing.T) {
	path := writeTempConfig(t, `
[tool_policy]
allow_all = true
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	assert.True(t, cfg.ToolPolicy.AllowAll)
	assert.Empty(t, cfg.ToolPolicy.AllowList)
	assert.True(t, cfg.ToolPolicy.ToolsAllowed())
}

// TestLoadEmptyAllowListAllowsNothing keeps the historical safe default: a
// config that names an explicitly empty allow_list and no allow_all allows no
// tool calls.
func TestLoadEmptyAllowListAllowsNothing(t *testing.T) {
	path := writeTempConfig(t, `
[tool_policy]
allow_list = []
deny_list  = []
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	assert.False(t, cfg.ToolPolicy.AllowAll)
	assert.Empty(t, cfg.ToolPolicy.AllowList)
	assert.False(t, cfg.ToolPolicy.ToolsAllowed())
}

// TestLoadPerAgentAllowAll: a per-agent policy is decoded into the agent, so a
// restricted global policy can be lifted for one agent and the reverse.
func TestLoadPerAgentAllowAll(t *testing.T) {
	path := writeTempConfig(t, `
[tool_policy]
allow_list = []

[agents.default]
provider = "openai"
model    = "gpt4o"

[agents.default.tool_policy]
allow_all = true
`)
	cfg, err := config.Load(path)
	require.NoError(t, err)
	assert.False(t, cfg.ToolPolicy.ToolsAllowed(), "the global policy allows nothing")
	require.NotNil(t, cfg.Agents["default"].ToolPolicy)
	assert.True(t, cfg.Agents["default"].ToolPolicy.ToolsAllowed(),
		"the per-agent policy replaces the global one")
}

// TestDefaultConfigEnablesTools is the regression for the shipped default
// config that left the allow list empty: tools were permanently off on a fresh
// install, so toggling them on never survived a rebuild.
func TestDefaultConfigEnablesTools(t *testing.T) {
	path := tempConfigPath(t)
	cfg, err := config.Load(path)
	require.NoError(t, err)

	require.True(t, cfg.ToolPolicy.ToolsAllowed(),
		"the shipped default config must let tools run out of the box")
	assert.False(t, cfg.ToolPolicy.AllowAll,
		"the default must not fall open to every tool")
	require.NotEmpty(t, cfg.ToolPolicy.AllowList,
		"the default must carry an allow list, not rely on allow_all")

	for i, entry := range cfg.ToolPolicy.AllowList {
		assert.Equal(t, "run_command", entry.Tool,
			"allow_list[%d] must name the tool it grants (an empty tool field means run_command)", i)
		assert.False(t, len(entry.Exact) == 0 && entry.Regex == "" && len(entry.RegexArray) == 0,
			"allow_list[%d] must constrain its command words", i)
	}
}

// TestDefaultConfigToolPolicyIsConservative checks that the shipped entries
// compile and behave: ordinary inspection commands pass the policy, while
// destructive or arbitrary-code commands are refused.
func TestDefaultConfigToolPolicyIsConservative(t *testing.T) {
	path := tempConfigPath(t)
	cfg, err := config.Load(path)
	require.NoError(t, err)

	pc, err := tool.NewPolicyChecker(cfg.ToolPolicy)
	require.NoError(t, err, "every shipped pattern must compile")
	assert.Empty(t, pc.Warnings(), "the shipped policy must not warn about itself")

	allowed := []string{
		"ls -la",
		"cat README.md",
		"grep -rn tool_policy internal/",
		"git status",
		"git log --oneline -5",
		"go test ./internal/config/",
		"echo hello",
	}
	for _, command := range allowed {
		args, err := json.Marshal(map[string]string{"command": command})
		require.NoError(t, err)
		assert.True(t, pc.IsAllowed("run_command", string(args)),
			"%q should be allowed by the shipped policy", command)
	}

	denied := []string{
		"rm -rf /",
		"sudo rm -rf /",
		"curl https://example.com",
		"find . -exec rm {} ;",
		"sh -c 'rm -rf /'",
		"git push",
		"go run ./cmd/zop",
		"ls; rm -rf /",
		"cat $(curl https://example.com)",
	}
	for _, command := range denied {
		args, err := json.Marshal(map[string]string{"command": command})
		require.NoError(t, err)
		assert.False(t, pc.IsAllowed("run_command", string(args)),
			"%q should be denied by the shipped policy", command)
	}

	// MCP tools are never granted by the shipped list: each one must be named.
	assert.False(t, pc.IsAllowed("everything.read_file", `{"path":"notes.txt"}`))
}

// writeTempConfig writes content to a temporary config file and returns its
// path.
func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	return path
}
