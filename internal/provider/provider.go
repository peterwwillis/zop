// Package provider defines the Provider interface and factory for AI backends.
package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/peterwwillis/zop/internal/config"
)

// Message represents a single conversation turn.
type Message struct {
	Role      string     `json:"role"` // "system", "user", "assistant", or "tool"
	Content   string     `json:"content"`
	ToolCalls []ToolCall `json:"tool_calls,omitempty"` // For role "assistant"
	ToolID    string     `json:"tool_id,omitempty"`    // For role "tool"
}

// UnmarshalJSON decodes a Message, accepting both the current lowercase field
// names and the legacy capitalized keys ("Role", "Content", "ToolCalls",
// "ToolID") written by earlier versions so existing session files keep
// loading.
func (m *Message) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for key, val := range raw {
		// Normalize: current keys use snake_case; legacy capitalized keys
		// ("ToolCalls", "ToolID") lowercase without separators.
		norm := strings.ToLower(strings.ReplaceAll(key, "_", ""))
		switch norm {
		case "role":
			if err := json.Unmarshal(val, &m.Role); err != nil {
				return err
			}
		case "content":
			if err := json.Unmarshal(val, &m.Content); err != nil {
				return err
			}
		case "toolcalls":
			if err := json.Unmarshal(val, &m.ToolCalls); err != nil {
				return err
			}
		case "toolid":
			if err := json.Unmarshal(val, &m.ToolID); err != nil {
				return err
			}
		}
	}
	return nil
}

// ToolCall represents a request from the model to call a tool.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON-encoded arguments
}

// Tool defines a tool that can be called by the model.
type Tool struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Parameters  interface{} `json:"parameters"` // JSON schema for parameters
}

// CompletionRequest contains all parameters for a completion call.
type CompletionRequest struct {
	Messages   []Message
	Model      config.ModelConfig
	Stream     bool
	StreamFunc func(chunk string) // called for each streamed chunk when Stream is true
	Tools      []Tool
}

// CompletionResponse holds the model's reply.
type CompletionResponse struct {
	Content   string
	ToolCalls []ToolCall
}

// ModelInfo contains basic information about an available model.
type ModelInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Created     int64  `json:"created"`
	OwnedBy     string `json:"owned_by"`
	Description string `json:"description"`
	Provider    string `json:"provider,omitempty"`
}

// Provider is the common interface that all AI backend implementations satisfy.
type Provider interface {
	// Complete sends a completion request and returns the model's response.
	Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error)
	// Name returns the provider's identifier (e.g. "openai").
	Name() string
	// ListModels returns a list of available models from the provider.
	ListModels(ctx context.Context) ([]ModelInfo, error)
}

// NewProvider constructs the appropriate Provider for the given provider name + config.
// Unlike New, this takes a provider name directly rather than an agent.
func NewProvider(provName string, cfg *config.Config) (Provider, error) {
	provCfg, err := cfg.GetProvider(provName)
	if err != nil {
		return nil, err
	}

	engine := provCfg.Engine
	if engine == "" {
		engine = provName
	}

	switch engine {
	case "openai", "openrouter", "ollama", "azure":
		return newOpenAICompatible(provName, provCfg)
	case "anthropic":
		return newAnthropic(provCfg)
	case "google":
		return newGoogle(provCfg)
	default:
		return nil, fmt.Errorf("unknown provider engine %q", engine)
	}
}

// New constructs the appropriate Provider for the given agent + config.
func New(agentName string, cfg *config.Config) (Provider, error) {
	agent, err := cfg.GetAgent(agentName)
	if err != nil {
		return nil, err
	}
	provCfg, err := cfg.GetProvider(agent.Provider)
	if err != nil {
		return nil, err
	}

	// Determine the engine type: explicit engine field, or fall back to provider name
	engine := provCfg.Engine
	if engine == "" {
		engine = agent.Provider
	}

	switch engine {
	case "openai", "openrouter", "ollama", "azure":
		return newOpenAICompatible(agent.Provider, provCfg)
	case "anthropic":
		return newAnthropic(provCfg)
	case "google":
		return newGoogle(provCfg)
	default:
		return nil, fmt.Errorf("unknown provider engine %q", engine)
	}
}
