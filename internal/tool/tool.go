package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"sync"

	"github.com/peterwwillis/zop/internal/provider"
)

// Definition is the interface that a tool must implement.
type Definition interface {
	Name() string
	Description() string
	Parameters() interface{} // JSON schema
	Execute(ctx context.Context, args string) (string, error)
}

// Registry manages available tools.
type Registry struct {
	mu    sync.RWMutex
	tools map[string]Definition
}

// NewRegistry creates a new tool registry.
func NewRegistry() *Registry {
	return &Registry{
		tools: make(map[string]Definition),
	}
}

// Register adds a tool to the registry.
func (r *Registry) Register(tool Definition) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools[tool.Name()] = tool
}

// Get retrieves a tool by name.
func (r *Registry) Get(name string) (Definition, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	tool, ok := r.tools[name]
	return tool, ok
}

// List returns all registered tools as provider.Tool, sorted by name so the
// order is deterministic (map iteration is randomized in Go, which made tool
// ordering in LLM prompts nondeterministic).
func (r *Registry) List() []provider.Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	sort.Strings(names)
	list := make([]provider.Tool, 0, len(names))
	for _, name := range names {
		tool := r.tools[name]
		list = append(list, provider.Tool{
			Name:        tool.Name(),
			Description: tool.Description(),
			Parameters:  tool.Parameters(),
		})
	}
	return list
}

// RunCommandTool executes a shell command.
type RunCommandTool struct {
	Policy *PolicyChecker
}

func (t *RunCommandTool) Name() string {
	return "run_command"
}

func (t *RunCommandTool) Description() string {
	return "Execute a shell command. Returns the command output (stdout and stderr)."
}

func (t *RunCommandTool) Parameters() interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"command": map[string]interface{}{
				"type":        "string",
				"description": "The command to execute.",
			},
		},
		"required": []string{"command"},
	}
}

func (t *RunCommandTool) Execute(ctx context.Context, args string) (string, error) {
	var input struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(args), &input); err != nil {
		return "", fmt.Errorf("unmarshaling arguments: %w", err)
	}

	// Deny by default when no policy is configured: an unpoliced command
	// execution tool must never fall open.
	if t.Policy == nil {
		return "", fmt.Errorf("run_command requires a tool policy (deny by default)")
	}
	if !t.Policy.IsAllowed(t.Name(), args) {
		return "", fmt.Errorf("command is denied by tool policy")
	}

	// For safety, in a real tool we might want to ask the user, but for now we'll just execute.
	// Actually, the user asked for CLI tool calling support.
	cmd := exec.CommandContext(ctx, "sh", "-c", input.Command)
	output, err := boundedCombinedOutput(cmd, maxCommandOutputBytes)
	if err != nil {
		return string(output), fmt.Errorf("executing command: %w (output: %s)", err, string(output))
	}
	return string(output), nil
}

// maxCommandOutputBytes caps how much command output is captured. Unbounded
// CombinedOutput() capture let a chatty command exhaust memory.
const maxCommandOutputBytes = 1 << 20 // 1 MiB

// truncatedErr is returned when output exceeds the capture cap.
var truncatedErr = errors.New("output truncated (capture limit reached)")

// boundedCombinedOutput runs cmd capturing at most limit bytes of combined
// stdout+stderr. If the command writes more, the captured data is cut off and
// a truncation error is recorded; the process is not killed.
func boundedCombinedOutput(cmd *exec.Cmd, limit int64) ([]byte, error) {
	buf := limitedBuffer{limit: limit}
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	if err == nil && buf.truncated {
		err = truncatedErr
	}
	return buf.data, err
}

// limitedBuffer is an io.Writer that keeps at most limit bytes and marks any
// excess as truncated instead of growing without bound.
type limitedBuffer struct {
	data      []byte
	limit     int64
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if int64(len(b.data))+int64(len(p)) > b.limit {
		room := int(b.limit) - len(b.data)
		if room > 0 {
			b.data = append(b.data, p[:room]...)
		}
		b.truncated = true
		// Swallow the remainder so the writer never returns an error that could
		// kill the command's stdout pipe copy.
		return len(p), nil
	}
	b.data = append(b.data, p...)
	return len(p), nil
}
