package engine_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/engine"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/peterwwillis/zop/internal/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeProvider returns scripted responses in order.
type fakeProvider struct {
	responses []provider.CompletionResponse
	requests  []provider.CompletionRequest
	err       error
}

func (f *fakeProvider) Complete(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error) {
	f.requests = append(f.requests, req)
	if f.err != nil {
		return provider.CompletionResponse{}, f.err
	}
	if len(f.responses) == 0 {
		return provider.CompletionResponse{}, fmt.Errorf("no scripted responses left")
	}
	resp := f.responses[0]
	f.responses = f.responses[1:]
	return resp, nil
}

func (f *fakeProvider) Name() string { return "fake" }
func (f *fakeProvider) ListModels(ctx context.Context) ([]provider.ModelInfo, error) {
	return nil, nil
}

// fakeTool is a controllable tool.Definition.
type fakeTool struct {
	name   string
	result string
	err    error
	calls  int
}

func (t *fakeTool) Name() string            { return t.name }
func (t *fakeTool) Description() string     { return "fake tool" }
func (t *fakeTool) Parameters() interface{} { return map[string]interface{}{} }
func (t *fakeTool) Execute(ctx context.Context, args string) (string, error) {
	t.calls++
	if t.err != nil {
		return "", t.err
	}
	return t.result, nil
}

func newRegistry(tools ...*fakeTool) *tool.Registry {
	reg := tool.NewRegistry()
	for _, t := range tools {
		reg.Register(t)
	}
	return reg
}

func TestRunSingleTurnNoTools(t *testing.T) {
	base := []provider.Message{
		{Role: "system", Content: "sys1"},
		{Role: "user", Content: "old"},
		{Role: "assistant", Content: "old reply"},
	}
	fp := &fakeProvider{responses: []provider.CompletionResponse{{Content: "hello"}}}

	content, msgs, err := engine.Run(context.Background(), fp, nil, base, " hi ", engine.Options{
		Model: config.ModelConfig{ModelID: "m"},
	})
	require.NoError(t, err)
	assert.Equal(t, "hello", content)

	// Transcript: combined system + history + user + assistant.
	require.Len(t, msgs, 5)
	assert.Equal(t, "system", msgs[0].Role)
	assert.Equal(t, "sys1", msgs[0].Content)
	assert.Equal(t, "user", msgs[3].Role)
	assert.Equal(t, "hi", msgs[3].Content) // trimmed
	assert.Equal(t, "assistant", msgs[4].Role)
	assert.Equal(t, "hello", msgs[4].Content)

	// Base slice untouched.
	require.Len(t, base, 3)

	// One completion request carrying the assembled transcript.
	require.Len(t, fp.requests, 1)
	assert.Equal(t, 4, len(fp.requests[0].Messages)) // assistant reply lands after the request
	assert.Equal(t, "m", fp.requests[0].Model.ModelID)
	assert.False(t, fp.requests[0].Stream)
	assert.Empty(t, fp.requests[0].Tools)
}

func TestRunCombinesSystemMessages(t *testing.T) {
	base := []provider.Message{
		{Role: "system", Content: "a"},
		{Role: "user", Content: "q"},
		{Role: "system", Content: "b"},
		{Role: "system", Content: ""}, // empty system messages are dropped
	}
	fp := &fakeProvider{responses: []provider.CompletionResponse{{Content: "ok"}}}

	_, msgs, err := engine.Run(context.Background(), fp, nil, base, "q2", engine.Options{})
	require.NoError(t, err)
	var systems []string
	for _, m := range msgs {
		if m.Role == "system" {
			systems = append(systems, m.Content)
		}
	}
	require.Len(t, systems, 1)
	assert.Equal(t, "a\n\nb", systems[0])
}

func TestRunLoopWithToolCalls(t *testing.T) {
	ft := &fakeTool{name: "echo", result: "ECHOED"}
	reg := newRegistry(ft)
	fp := &fakeProvider{responses: []provider.CompletionResponse{
		{Content: "", ToolCalls: []provider.ToolCall{{ID: "t1", Name: "echo", Arguments: `{"x":1}`}}},
		{Content: "final answer"},
	}}

	var assistantTurns []string
	var toolCalls [][]string
	var toolResults []int
	var rounds int
	content, msgs, err := engine.Run(context.Background(), fp, reg,
		[]provider.Message{{Role: "user", Content: "prev"}}, "use the tool",
		engine.Options{
			ToolsEnabled: true,
			Hooks: engine.Hooks{
				OnAssistantTurn: func(c string) { assistantTurns = append(assistantTurns, c) },
				OnToolCall:      func(name, args string) { toolCalls = append(toolCalls, []string{name, args}) },
				OnToolResult:    func(n int) { toolResults = append(toolResults, n) },
				OnToolRound:     func() { rounds++ },
			},
		})
	require.NoError(t, err)
	assert.Equal(t, "final answer", content)
	assert.Equal(t, []string{"", "final answer"}, assistantTurns)
	require.Len(t, toolCalls, 1)
	assert.Equal(t, "echo", toolCalls[0][0])
	assert.Equal(t, `{"x":1}`, toolCalls[0][1])
	assert.Equal(t, []int{len("ECHOED")}, toolResults)
	assert.Equal(t, 1, rounds)
	assert.Equal(t, 1, ft.calls)

	// user(prev), user(prompt), assistant(toolcall), tool(result), assistant(final)
	require.Len(t, msgs, 5)
	assert.Equal(t, "tool", msgs[3].Role)
	assert.Equal(t, "t1", msgs[3].ToolID)
	assert.Equal(t, "ECHOED", msgs[3].Content)

	// Second request must carry the tool result back to the provider.
	require.Len(t, fp.requests, 2)
	last := fp.requests[1]
	require.Len(t, last.Messages, 4)
	assert.Equal(t, "tool", last.Messages[3].Role)
	require.Len(t, last.Tools, 1)
	assert.True(t, last.Tools[0].Name == "echo")
}

func TestRunToolNotFoundAndToolError(t *testing.T) {
	bad := &fakeTool{name: "boom", err: errors.New("exploded")}
	reg := newRegistry(bad)
	fp := &fakeProvider{responses: []provider.CompletionResponse{
		{ToolCalls: []provider.ToolCall{
			{ID: "1", Name: "missing", Arguments: "{}"},
			{ID: "2", Name: "boom", Arguments: "{}"},
		}},
		{Content: "done"},
	}}

	_, msgs, err := engine.Run(context.Background(), fp, reg, nil, "go", engine.Options{ToolsEnabled: true})
	require.NoError(t, err)
	// user, assistant(toolcalls), tool(missing), tool(boom), assistant
	require.Len(t, msgs, 5)
	assert.Contains(t, msgs[2].Content, `tool "missing" not found`)
	assert.Contains(t, msgs[3].Content, "Error: exploded")
}

func TestRunRoundCapExceeded(t *testing.T) {
	reg := newRegistry(&fakeTool{name: "loop", result: "x"})
	always := &fakeProvider{}
	always.responses = nil
	// Script unbounded tool-call responses by wrapping: use many entries.
	for i := 0; i < 50; i++ {
		always.responses = append(always.responses, provider.CompletionResponse{
			ToolCalls: []provider.ToolCall{{ID: fmt.Sprint(i), Name: "loop"}},
		})
	}

	_, _, err := engine.Run(context.Background(), always, reg, nil, "go",
		engine.Options{ToolsEnabled: true, MaxToolRounds: 3})
	require.Error(t, err)
	assert.True(t, errors.Is(err, engine.ErrTooManyToolRounds))
}

func TestRunEmptyPromptNoOp(t *testing.T) {
	fp := &fakeProvider{}
	base := []provider.Message{{Role: "user", Content: "keep"}}
	content, msgs, err := engine.Run(context.Background(), fp, nil, base, "   ", engine.Options{})
	require.NoError(t, err)
	assert.Empty(t, content)
	assert.Equal(t, base, msgs)
	assert.Empty(t, fp.requests)
}

func TestRunPersistenceHooks(t *testing.T) {
	fp := &fakeProvider{responses: []provider.CompletionResponse{{Content: "reply"}}}
	var savedAtStart, savedAtEnd [][]provider.Message

	_, _, err := engine.Run(context.Background(), fp, nil,
		[]provider.Message{{Role: "user", Content: "old"}}, "new",
		engine.Options{
			OnUserMessage: func(msgs []provider.Message) error {
				savedAtStart = append(savedAtStart, msgs)
				return nil
			},
			OnTurnEnd: func(msgs []provider.Message) error {
				savedAtEnd = append(savedAtEnd, msgs)
				return errors.New("disk full")
			},
		})
	assert.ErrorContains(t, err, "disk full")
	require.Len(t, savedAtStart, 1)
	require.Len(t, savedAtStart[0], 2) // user old + user new (no assistant yet)
	require.Len(t, savedAtEnd, 1)
	require.Len(t, savedAtEnd[0], 3) // + assistant reply
}

func TestCombineSystemMessagesEmpty(t *testing.T) {
	assert.Empty(t, engine.CombineSystemMessages(nil))
	got := engine.CombineSystemMessages([]provider.Message{{Role: "user", Content: "u"}})
	assert.Equal(t, []provider.Message{{Role: "user", Content: "u"}}, got)
}

func TestWithoutSystemMessagesDirect(t *testing.T) {
	in := []provider.Message{
		{Role: "system", Content: "s"},
		{Role: "user", Content: "u"},
	}
	got := engine.WithoutSystemMessages(in)
	assert.Equal(t, []provider.Message{{Role: "user", Content: "u"}}, got)
	assert.Empty(t, engine.WithoutSystemMessages(nil))
}

// A stream that fails after producing text must keep that text as an
// assistant message: the user's turn is not left dangling and OnTurnAborted
// fires instead of OnTurnEnd.
func TestRunAbortedTurnKeepsPartialReply(t *testing.T) {
	base := []provider.Message{
		{Role: "user", Content: "earlier"},
		{Role: "assistant", Content: "old reply"},
	}
	fp := &fakeProvider{err: &provider.PartialError{
		Content: "half an ans",
		Err:     context.Canceled,
	}}

	var (
		abortedMsgs  []provider.Message
		abortedErr   error
		abortedCalls int
		endCalls     int
	)

	content, msgs, err := engine.Run(context.Background(), fp, nil, base, "hello", engine.Options{
		Model: config.ModelConfig{ModelID: "m"},
		OnTurnEnd: func(msgs []provider.Message) error {
			endCalls++
			return nil
		},
		OnTurnAborted: func(msgs []provider.Message, runErr error) error {
			abortedCalls++
			abortedMsgs = msgs
			abortedErr = runErr
			return nil
		},
	})

	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, "half an ans", content)

	// Transcript: history + user message + partial assistant reply.
	require.Len(t, msgs, 4)
	assert.Equal(t, "user", msgs[2].Role)
	assert.Equal(t, "hello", msgs[2].Content)
	assert.Equal(t, "assistant", msgs[3].Role)
	assert.Equal(t, "half an ans", msgs[3].Content)

	// Abort hook fired with that transcript; the success hook did not.
	assert.Equal(t, 1, abortedCalls)
	assert.Equal(t, 0, endCalls)
	assert.Equal(t, msgs, abortedMsgs)
	assert.ErrorIs(t, abortedErr, context.Canceled)

	// Base slice untouched.
	require.Len(t, base, 2)
}

// A failure with no partial content keeps the old behaviour: plain error, no
// assistant message, no abort hook.
func TestRunAbortedTurnWithoutPartialContent(t *testing.T) {
	fp := &fakeProvider{err: errors.New("connection refused")}
	abortedCalls := 0

	content, msgs, err := engine.Run(context.Background(), fp, nil, nil, "hello", engine.Options{
		OnTurnAborted: func(msgs []provider.Message, runErr error) error {
			abortedCalls++
			return nil
		},
	})

	require.Error(t, err)
	assert.Empty(t, content)
	require.Len(t, msgs, 1) // user message only
	assert.Equal(t, "user", msgs[0].Role)
	assert.Equal(t, 0, abortedCalls)
}

// The original failure must survive a failing abort hook.
func TestRunAbortedHookErrorKeepsOriginalError(t *testing.T) {
	fp := &fakeProvider{err: &provider.PartialError{
		Content: "part",
		Err:     context.Canceled,
	}}

	content, msgs, err := engine.Run(context.Background(), fp, nil, nil, "hello", engine.Options{
		OnTurnAborted: func(msgs []provider.Message, runErr error) error {
			return errors.New("disk full")
		},
	})

	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.ErrorContains(t, err, "disk full")
	assert.Equal(t, "part", content)
	require.Len(t, msgs, 2)
	assert.Equal(t, "part", msgs[1].Content)
}

// Usage reported by each completion round is passed to OnUsage; rounds without
// usage report nothing.
func TestRunReportsUsage(t *testing.T) {
	prov := &fakeProvider{responses: []provider.CompletionResponse{
		{Content: "checking", ToolCalls: []provider.ToolCall{{ID: "1", Name: "echo", Arguments: "{}"}},
			Usage: provider.Usage{InputTokens: 10, OutputTokens: 4}},
		{Content: "done", Usage: provider.Usage{InputTokens: 12, OutputTokens: 6}},
	}}
	reg := tool.NewRegistry()
	reg.Register(&fakeTool{name: "echo", result: "ok"})

	var total provider.Usage
	var calls int
	_, _, err := engine.Run(context.Background(), prov, reg, nil, "hi", engine.Options{
		ToolsEnabled: true,
		Hooks: engine.Hooks{OnUsage: func(u provider.Usage) {
			calls++
			total = total.Add(u)
		}},
	})
	require.NoError(t, err)
	assert.Equal(t, 2, calls)
	assert.Equal(t, provider.Usage{InputTokens: 22, OutputTokens: 10}, total)
}
