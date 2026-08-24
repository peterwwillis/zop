package tool

import (
	"context"
	"encoding/json"
	"os/exec"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	tool := &RunCommandTool{}
	r.Register(tool)

	got, ok := r.Get("run_command")
	assert.True(t, ok)
	assert.Equal(t, tool, got)

	_, ok = r.Get("non_existent")
	assert.False(t, ok)

	list := r.List()
	require.Len(t, list, 1)
	assert.Equal(t, "run_command", list[0].Name)
}

func TestRunCommandTool(t *testing.T) {
	pc, err := NewPolicyChecker(config.ToolPolicy{
		AllowList: []config.ToolEntry{{Regex: `.*`}},
	})
	require.NoError(t, err)
	tool := &RunCommandTool{Policy: pc}
	assert.Equal(t, "run_command", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotNil(t, tool.Parameters())

	ctx := context.Background()

	// Success case
	args, _ := json.Marshal(map[string]string{"command": "echo hello"})
	output, err := tool.Execute(ctx, string(args))
	require.NoError(t, err)
	assert.Equal(t, "hello\n", output)

	// Error case (non-zero exit)
	args, _ = json.Marshal(map[string]string{"command": "false"})
	output, err = tool.Execute(ctx, string(args))
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "executing command")

	// Invalid arguments
	_, err = tool.Execute(ctx, "invalid json")
	assert.Error(t, err)
}

// Registry.List must return tools in deterministic (sorted) order so tool
// ordering in LLM prompts does not depend on Go's randomized map iteration.
func TestRegistryListDeterministicOrder(t *testing.T) {
	r := NewRegistry()
	r.Register(&RunCommandTool{}) // name: run_command
	r.Register(&stubTool{name: "alpha"})
	r.Register(&stubTool{name: "zulu"})
	r.Register(&stubTool{name: "mid"})

	var first []string
	for i := 0; i < 20; i++ {
		var names []string
		for _, tl := range r.List() {
			names = append(names, tl.Name)
		}
		if first == nil {
			first = names
			assert.Equal(t, []string{"alpha", "mid", "run_command", "zulu"}, first,
				"List must be sorted by name")
			continue
		}
		assert.Equal(t, first, names, "List order must be stable across calls")
	}
}

type stubTool struct{ name string }

func (s *stubTool) Name() string                                        { return s.name }
func (s *stubTool) Description() string                                 { return "stub" }
func (s *stubTool) Parameters() interface{}                             { return map[string]interface{}{} }
func (s *stubTool) Execute(_ context.Context, _ string) (string, error) { return "", nil }

// Command output capture must be bounded: a chatty command cannot exhaust
// memory via unbounded CombinedOutput().
func TestRunCommandToolBoundedOutput(t *testing.T) {
	pc, err := NewPolicyChecker(config.ToolPolicy{
		AllowList: []config.ToolEntry{{Regex: `.*`}},
	})
	require.NoError(t, err)
	tool := &RunCommandTool{Policy: pc}

	// Normal-sized output still passes through fully.
	out, err := tool.Execute(context.Background(), `{"command":"echo hello"}`)
	require.NoError(t, err)
	assert.Contains(t, out, "hello")

	// Far more than the 1 MiB cap is produced; captured output must stay small
	// and the truncation must be surfaced as an error.
	out, err = tool.Execute(context.Background(), `{"command":"yes x | head -c 5000000"}`)
	require.ErrorIs(t, err, truncatedErr)
	assert.LessOrEqual(t, len(out), maxCommandOutputBytes+100)
}

func TestBoundedCombinedOutputTruncationError(t *testing.T) {
	cmd := exec.CommandContext(context.Background(), "sh", "-c", "yes x | head -c 10000")
	out, err := boundedCombinedOutput(cmd, 1000)
	require.ErrorIs(t, err, truncatedErr, "oversized output must be flagged as truncated")
	assert.Equal(t, 1000, len(out))

	cmd = exec.CommandContext(context.Background(), "sh", "-c", "echo ok")
	out, err = boundedCombinedOutput(cmd, 1000)
	require.NoError(t, err)
	assert.Equal(t, "ok\n", string(out))
}

