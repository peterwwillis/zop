// Package engine implements the shared prompt/tool-call loop used by both the
// CLI (internal/cli/root.go) and the web Controller
// (internal/app/controller.go). Historically both sides hand-rolled this loop
// with drifting semantics, which produced whole classes of bugs (M9-M11, H6).
// The engine owns message assembly (system-message combination), the
// completion/tool-call loop with a round cap, and optional persistence hooks;
// CLI and web are thin adapters supplying options and side effects.
package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/peterwwillis/zop/internal/tool"
)

// DefaultMaxToolRounds bounds the tool-call loop when Options.MaxToolRounds
// is not set. Without a cap a misbehaving model that never stops requesting
// tools would loop forever.
const DefaultMaxToolRounds = 25

// ErrTooManyToolRounds is returned (wrapped) when the tool-call loop exceeds
// the configured round cap.
var ErrTooManyToolRounds = errors.New("tool call round limit exceeded")

// Registry is the subset of *tool.Registry the engine depends on.
type Registry interface {
	List() []provider.Tool
	Get(name string) (tool.Definition, bool)
}

// Hooks let adapters observe engine progress without owning the loop.
type Hooks struct {
	// OnAssistantTurn fires after each successful completion response,
	// before tool dispatch. Used e.g. to print non-streamed content.
	OnAssistantTurn func(content string)
	// OnToolCall fires before each tool execution.
	OnToolCall func(name, args string)
	// OnToolResult fires after each tool execution with the result length.
	OnToolResult func(numChars int)
	// OnToolRound fires once per completed tool round, before the next
	// completion request (used for "[tool calling...]" separators).
	OnToolRound func()
	// OnUsage fires once per completion response that reported token counts.
	// The caller sums the values across rounds and turns.
	OnUsage func(usage provider.Usage)
}

// Options configures a Run.
type Options struct {
	// Model is the model configuration passed to every completion request.
	Model config.ModelConfig
	// Stream enables streaming in completion requests; StreamFunc receives
	// streamed chunks when non-nil.
	Stream     bool
	StreamFunc func(chunk string)
	// ToolsEnabled controls whether registry tools are offered to the model.
	ToolsEnabled bool
	// MaxToolRounds caps tool-call rounds; <=0 selects DefaultMaxToolRounds.
	MaxToolRounds int

	// OnUserMessage, when non-nil, is called with the assembled transcript
	// (history + user message, system messages combined) before the first
	// completion request. Returning an error aborts the run.
	OnUserMessage func(messages []provider.Message) error
	// OnTurnEnd, when non-nil, is called with the final transcript after a
	// successful turn. Returning an error fails the run.
	OnTurnEnd func(messages []provider.Message) error
	// OnTurnAborted, when non-nil, is called with the transcript after a
	// turn failed mid-stream, once the partial assistant reply has been
	// appended to it. Returning an error is reported to the caller together
	// with the original failure. OnTurnEnd is NOT called in that case.
	OnTurnAborted func(messages []provider.Message, err error) error

	Hooks
}

// CombineSystemMessages merges all system-role messages into a single leading
// system message joined by blank lines, preserving the order of the rest.
func CombineSystemMessages(messages []provider.Message) []provider.Message {
	var systemParts []string
	var others []provider.Message

	for _, m := range messages {
		if m.Role == "system" {
			if m.Content != "" {
				systemParts = append(systemParts, m.Content)
			}
		} else {
			others = append(others, m)
		}
	}

	var result []provider.Message
	if len(systemParts) > 0 {
		var combined string
		for i, part := range systemParts {
			if i > 0 {
				combined += "\n\n"
			}
			combined += part
		}
		result = append(result, provider.Message{Role: "system", Content: combined})
	}
	result = append(result, others...)
	return result
}

// WithoutSystemMessages returns history minus system-role messages.
func WithoutSystemMessages(history []provider.Message) []provider.Message {
	out := make([]provider.Message, 0, len(history))
	for _, msg := range history {
		if msg.Role == "system" {
			continue
		}
		out = append(out, msg)
	}
	return out
}

// Run executes one user turn against prov: it assembles the transcript from
// base history plus prompt (combining system messages), runs the
// completion/tool-call loop under the round cap, and returns the final
// assistant content together with the full updated transcript. The base slice
// is never mutated. maxRounds semantics follow Options.MaxToolRounds.
//
// When a streaming completion fails after producing text, the returned
// transcript includes that partial text as an assistant message (the run still
// returns an error) so the caller can persist a stopped turn.
func Run(ctx context.Context, prov provider.Provider, reg Registry, base []provider.Message, prompt string, opts Options) (string, []provider.Message, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return "", base, nil
	}

	maxRounds := opts.MaxToolRounds
	if maxRounds <= 0 {
		maxRounds = DefaultMaxToolRounds
	}

	messages := CombineSystemMessages(append(append([]provider.Message(nil), base...), provider.Message{Role: "user", Content: prompt}))

	if opts.OnUserMessage != nil {
		if err := opts.OnUserMessage(messages); err != nil {
			return "", messages, err
		}
	}

	var lastContent string
	for round := 0; ; round++ {
		if round >= maxRounds {
			return lastContent, messages, fmt.Errorf("%w (%d rounds)", ErrTooManyToolRounds, maxRounds)
		}

		var tools []provider.Tool
		if opts.ToolsEnabled && reg != nil {
			tools = reg.List()
		}
		resp, err := prov.Complete(ctx, provider.CompletionRequest{
			Messages:   messages,
			Model:      opts.Model,
			Stream:     opts.Stream,
			StreamFunc: opts.StreamFunc,
			Tools:      tools,
		})
		if err != nil {
			// A stream that failed after producing text reports a
			// PartialError. Keep that text as an assistant message so the
			// user's turn is not left dangling and the reply they already
			// watched survives a reload.
			var partial *provider.PartialError
			if errors.As(err, &partial) && strings.TrimSpace(partial.Content) != "" {
				messages = append(messages, provider.Message{
					Role:    "assistant",
					Content: partial.Content,
				})
				lastContent = partial.Content
				if opts.OnTurnAborted != nil {
					if hookErr := opts.OnTurnAborted(messages, err); hookErr != nil {
						return lastContent, messages, fmt.Errorf("%w (persisting partial turn: %v)", err, hookErr)
					}
				}
			}
			return lastContent, messages, err
		}

		if opts.OnUsage != nil && !resp.Usage.IsZero() {
			opts.OnUsage(resp.Usage)
		}

		messages = append(messages, provider.Message{
			Role:      "assistant",
			Content:   resp.Content,
			ToolCalls: resp.ToolCalls,
		})
		lastContent = resp.Content
		if opts.OnAssistantTurn != nil {
			opts.OnAssistantTurn(resp.Content)
		}

		if len(resp.ToolCalls) == 0 {
			break
		}

		// Execute tool calls.
		for _, tc := range resp.ToolCalls {
			var toolResult string
			t, ok := reg.Get(tc.Name)
			if !ok {
				toolResult = fmt.Sprintf("Error: tool %q not found", tc.Name)
			} else {
				if opts.OnToolCall != nil {
					opts.OnToolCall(tc.Name, tc.Arguments)
				}
				res, err := t.Execute(ctx, tc.Arguments)
				if err != nil {
					toolResult = fmt.Sprintf("Error: %v", err)
				} else {
					toolResult = res
				}
			}
			// ToolName is recorded alongside the call id: providers that match
			// results by function name (Gemini) cannot recover it otherwise.
			messages = append(messages, provider.Message{
				Role:     "tool",
				ToolID:   tc.ID,
				ToolName: tc.Name,
				Content:  toolResult,
			})
			if opts.OnToolResult != nil {
				opts.OnToolResult(len(toolResult))
			}
		}
		if opts.OnToolRound != nil {
			opts.OnToolRound()
		}
	}

	if opts.OnTurnEnd != nil {
		if err := opts.OnTurnEnd(messages); err != nil {
			return lastContent, messages, err
		}
	}
	return lastContent, messages, nil
}
