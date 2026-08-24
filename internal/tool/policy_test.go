package tool

import (
	"context"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPolicyChecker(t *testing.T) {
	policy := config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Exact: []string{"ls", "-la"}},
			{Tool: "run_command", Regex: `^echo\s+.*$`},
			{Tool: "run_command", RegexArray: []string{"cat", `.*\.txt$`}, Tags: []string{"safe"}},
			{Tool: "run_command", Exact: []string{"rm", "-rf", "/tmp/safe"}, Tags: []string{"dangerous"}},
			{Tool: "mcp.list_files", Tags: []string{"safe"}},
			{Tool: "mcp.read_file", Regex: "notes.txt"},
		},
		DenyList: []config.ToolEntry{
			{Tool: "run_command", Exact: []string{"ls", "/"}},
			{Tool: "run_command", Regex: `.*;.*`}, // Deny shell chaining
			{Tool: "mcp.delete_file"},
		},
		DenyTags: []string{"dangerous"},
	}

	pc, err := NewPolicyChecker(policy)
	require.NoError(t, err)

	// run_command checks
	assert.True(t, pc.IsAllowed("run_command", `{"command": "ls -la"}`))
	assert.False(t, pc.IsAllowed("run_command", `{"command": "ls /"}`))
	assert.True(t, pc.IsAllowed("run_command", `{"command": "echo hello"}`))
	assert.False(t, pc.IsAllowed("run_command", `{"command": "rm -rf /tmp/safe"}`)) // denied by tag

	// MCP checks
	assert.True(t, pc.IsAllowed("mcp.list_files", `{"path": "."}`))
	assert.True(t, pc.IsAllowed("mcp.read_file", `{"path": "notes.txt"}`))
	assert.False(t, pc.IsAllowed("mcp.read_file", `{"path": "secrets.env"}`))
	assert.False(t, pc.IsAllowed("mcp.delete_file", `{"path": "notes.txt"}`))

	// Implicit run_command (Tool="")
	assert.True(t, pc.IsAllowed("run_command", `{"command": "ls -la"}`))
}

func TestPolicyChecker_RestrictiveByDefault(t *testing.T) {
	// Empty AllowList should deny everything
	policy := config.ToolPolicy{
		DenyList: []config.ToolEntry{
			{Tool: "run_command", Exact: []string{"rm", "-rf", "/"}},
		},
	}
	pc, err := NewPolicyChecker(policy)
	require.NoError(t, err)

	assert.False(t, pc.IsAllowed("run_command", `{"command": "ls"}`))
	assert.False(t, pc.IsAllowed("mcp.list_files", `{}`))
}

func TestPolicyChecker_Detokenize(t *testing.T) {
	pc := &PolicyChecker{}
	assert.Equal(t, []string{"ls", "-la", "/tmp"}, pc.detokenize("ls -la /tmp"))
	assert.Equal(t, []string{"echo", "hello world"}, pc.detokenize("echo 'hello world'"))
}

func TestNewPolicyCheckerRejectsInvalidRegex(t *testing.T) {
	policy := config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Regex: `^ls(`}, // invalid regex
		},
	}
	_, err := NewPolicyChecker(policy)
	assert.Error(t, err, "invalid deny/allow regex must be reported at construction")

	policy = config.ToolPolicy{
		AllowList: []config.ToolEntry{{Tool: "run_command", Exact: []string{"ls"}}},
		DenyList:  []config.ToolEntry{{Tool: "run_command", Regex: `[unclosed`}},
	}
	_, err = NewPolicyChecker(policy)
	assert.Error(t, err)
}

func TestRunCommandToolNilPolicyDenied(t *testing.T) {
	tl := &RunCommandTool{}
	out, err := tl.Execute(context.Background(), `{"command": "echo hi"}`)
	assert.Error(t, err, "unpoliced RunCommandTool must deny by default")
	assert.Empty(t, out)
}

func TestDenyRuleNotEvadedByShellPrefix(t *testing.T) {
	// A deny rule anchored at the start ("no sudo") must not be defeated by
	// prefixing an innocuous command or by quoting tricks.
	policy := config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Regex: `.*`},
		},
		DenyList: []config.ToolEntry{
			{Tool: "run_command", Regex: `^sudo\b`},
		},
	}
	pc, err := NewPolicyChecker(policy)
	require.NoError(t, err)

	// Direct sudo is denied.
	assert.False(t, pc.IsAllowed("run_command", `{"command": "sudo rm -rf /"}`))
	// Chained sudo is denied via segment matching.
	assert.False(t, pc.IsAllowed("run_command", `{"command": "true; sudo rm -rf /"}`))
	assert.False(t, pc.IsAllowed("run_command", `{"command": "echo hi && sudo cat /etc/shadow"}`))
	// Prefixed-token evasion is denied via token matching.
	assert.False(t, pc.IsAllowed("run_command", `{"command": "true sudo rm -rf /"}`))
	// Piped evasion is denied.
	assert.False(t, pc.IsAllowed("run_command", `{"command": "echo foo | sudo tee /tmp/x"}`))

	pc2, err := NewPolicyChecker(config.ToolPolicy{
		AllowList: []config.ToolEntry{{Tool: "run_command", Regex: `.*`}},
	})
	require.NoError(t, err)
	// Without a matching deny rule these stay allowed.
	assert.True(t, pc2.IsAllowed("run_command", `{"command": "true; ls -la"}`))
}

func TestSplitShellSegments(t *testing.T) {
	got := splitShellSegments("true; sudo rm -rf / && echo hi | tee out\nuname")
	assert.Equal(t,
		[]string{"true", "sudo rm -rf /", "echo hi", "tee out", "uname"}, got)
}
