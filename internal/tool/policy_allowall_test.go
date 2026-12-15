package tool

import (
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/stretchr/testify/assert"
)

// TestPolicyChecker_AllowAllWithoutList: allow_all on its own grants every
// tool call, including tools the policy never names.
func TestPolicyChecker_AllowAllWithoutList(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{AllowAll: true})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la")))
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "rm -rf /")))
	assert.True(t, pc.IsAllowed("anything.read_file", `{"path":"notes.txt"}`))
}

// TestPolicyChecker_AllowAllWinsOverAllowList: allow_all wins over a list that
// would otherwise restrict the same call.
func TestPolicyChecker_AllowAllWinsOverAllowList(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowAll:  true,
		AllowList: []config.ToolEntry{{Tool: "run_command", Exact: []string{"ls"}}},
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "rm -rf /")),
		"allow_all must win over a narrower allow list")
	assert.True(t, pc.IsAllowed("mcp.list_files", `{"path":"."}`),
		"allow_all must grant tools the allow list never names")
}

// TestPolicyChecker_AllowAllDenyStillBlocks: allow_all never overrides a deny
// rule, whether the deny matches the tool name or the command text.
func TestPolicyChecker_AllowAllDenyStillBlocks(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowAll: true,
		DenyList: []config.ToolEntry{
			{Tool: "run_command", Regex: `^rm\b`},
			{Tool: "everything.delete_file"},
		},
	})

	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "rm -rf /")),
		"a deny rule must still block under allow_all")
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "sudo rm -rf /")),
		"deny matching still walks shell segments under allow_all")
	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "ls -la")))
	assert.False(t, pc.IsAllowed("everything.delete_file", `{"path":"x"}`))
	assert.True(t, pc.IsAllowed("everything.read_file", `{"path":"x"}`))
}

// TestPolicyChecker_AllowAllIgnoresTagFilters documents that allow_tags has no
// effect under allow_all: the filters only annotate list entries, and there are
// no entries to filter. deny_list is the tool for narrowing allow_all.
func TestPolicyChecker_AllowAllIgnoresTagFilters(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowAll:  true,
		AllowTags: []string{"safe"},
		DenyTags:  []string{"dangerous"},
		AllowList: []config.ToolEntry{{Tool: "run_command", Tags: []string{"dangerous"}}},
		DenyList:  nil,
	})

	assert.True(t, pc.IsAllowed("run_command", commandArgs(t, "anything at all")))
}

// TestPolicyChecker_EmptyAllowListNeverAllowsTools pins state 3 of the policy:
// no allow list and no allow_all means every tool call is refused, even when a
// deny list exists (a deny list grants nothing).
func TestPolicyChecker_EmptyAllowListNeverAllowsTools(t *testing.T) {
	pc := newSilentChecker(t, config.ToolPolicy{
		AllowList: []config.ToolEntry{},
		DenyList:  []config.ToolEntry{{Tool: "run_command", Exact: []string{"ls"}}},
	})

	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "ls")))
	assert.False(t, pc.IsAllowed("run_command", commandArgs(t, "echo hi")))
	assert.False(t, pc.IsAllowed("mcp.list_files", `{}`))
}
