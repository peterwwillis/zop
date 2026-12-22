// Package provider defines the Provider interface and factory for AI backends.
package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	openai "github.com/sashabaranov/go-openai"

	"github.com/peterwwillis/zop/internal/config"
)

// Message represents a single conversation turn.
type Message struct {
	Role      string     `json:"role"` // "system", "user", "assistant", or "tool"
	Content   string     `json:"content"`
	ToolCalls []ToolCall `json:"tool_calls,omitempty"` // For role "assistant"
	ToolID    string     `json:"tool_id,omitempty"`    // For role "tool"
	// ToolName is the name of the tool a "tool" message answers. Some
	// providers (Gemini) match results by function name, not by the opaque
	// call id, so the name has to survive the round trip.
	ToolName string `json:"tool_name,omitempty"`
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
		case "toolname":
			if err := json.Unmarshal(val, &m.ToolName); err != nil {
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
	// Usage holds the token counts the provider reported for this reply. It
	// is the zero value when the provider sent no usage block.
	Usage Usage
}

// Usage reports the token counts of one completion.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// IsZero reports whether no token count is known.
func (u Usage) IsZero() bool {
	return u.InputTokens == 0 && u.OutputTokens == 0
}

// Add returns the sum of two usage values.
func (u Usage) Add(other Usage) Usage {
	return Usage{
		InputTokens:  u.InputTokens + other.InputTokens,
		OutputTokens: u.OutputTokens + other.OutputTokens,
	}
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

// engineConstructor builds a Provider for one engine name.
type engineConstructor func(providerName string, provCfg config.ProviderConfig) (Provider, error)

// engineConstructors is the dispatch table: one entry per engine accepted by
// config.ValidEngines(). TestEngineTableMatchesConfig fails when this table and
// config's engine set disagree, so validation can never reject an engine that
// dispatch supports (or accept one that dispatch does not).
var engineConstructors = map[string]engineConstructor{
	config.EngineOpenAI:     newOpenAIEngine,
	config.EngineOpenRouter: newOpenAIEngine,
	config.EngineOllama:     newOpenAIEngine,
	config.EngineAzure:      newAzureEngine,
	config.EngineAnthropic: func(_ string, provCfg config.ProviderConfig) (Provider, error) {
		return newAnthropic(provCfg)
	},
	config.EngineGoogle: func(_ string, provCfg config.ProviderConfig) (Provider, error) {
		return newGoogle(provCfg)
	},
}

// newOpenAIEngine wraps the OpenAI-compatible constructor for the table.
func newOpenAIEngine(providerName string, provCfg config.ProviderConfig) (Provider, error) {
	return newOpenAICompatible(providerName, provCfg)
}

// azureProvider reuses the OpenAI-compatible implementation with Azure's URL
// and header conventions (deployment path plus api-version query, api-key
// header). Only model listing differs: Azure has no public list-models API.
type azureProvider struct {
	*openAICompatibleProvider
}

// ListModels reports why Azure cannot enumerate models instead of returning a
// misleading 404 from an endpoint Azure does not serve.
func (p *azureProvider) ListModels(_ context.Context) ([]ModelInfo, error) {
	return nil, fmt.Errorf("azure: model listing is not supported; use the deployment name from the Azure portal as the model id")
}

// azureEndpointSuffixes are path suffixes users commonly include when they
// paste an Azure endpoint. The client appends /openai/deployments/<name>
// itself, so these must be stripped or every request 404s.
var azureEndpointSuffixes = []string{"/openai/deployments", "/openai", "/v1"}

// normalizeAzureBaseURL reduces a configured base_url to the bare resource
// endpoint (https://<resource>.openai.azure.com).
func normalizeAzureBaseURL(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	for changed := true; changed; {
		changed = false
		for _, suffix := range azureEndpointSuffixes {
			if strings.HasSuffix(base, suffix) {
				base = strings.TrimSuffix(base, suffix)
				changed = true
			}
		}
	}
	return base
}

// newAzureEngine builds an Azure OpenAI provider. The deployment name is the
// model id, so the SDK's default model->deployment mapper is replaced with an
// identity function.
func newAzureEngine(providerName string, provCfg config.ProviderConfig) (Provider, error) {
	base := normalizeAzureBaseURL(provCfg.BaseURL)
	if base == "" {
		return nil, fmt.Errorf("provider %q: engine \"azure\" requires base_url set to the Azure resource endpoint (https://<resource>.openai.azure.com)", providerName)
	}
	clientCfg := openai.DefaultAzureConfig(provCfg.APIKey(), base)
	clientCfg.AzureModelMapperFunc = func(model string) string { return model }
	if provCfg.APIVersion != "" {
		clientCfg.APIVersion = provCfg.APIVersion
	}
	clientCfg.HTTPClient = NewHTTPClient()
	return &azureProvider{openAICompatibleProvider: newAzureCompatible(providerName, provCfg, clientCfg)}, nil
}

// NewProvider constructs the appropriate Provider for the given provider name + config.
// Unlike New, this takes a provider name directly rather than an agent.
func NewProvider(provName string, cfg *config.Config) (Provider, error) {
	provCfg, err := cfg.GetProvider(provName)
	if err != nil {
		return nil, err
	}

	engine := provCfg.EffectiveEngine(provName)
	constructor, ok := engineConstructors[engine]
	if !ok {
		return nil, fmt.Errorf("unknown provider engine %q for provider %q (valid engines: %s)",
			engine, provName, strings.Join(config.ValidEngines(), ", "))
	}
	return constructor(provName, provCfg)
}

// New constructs the appropriate Provider for the given agent + config.
func New(agentName string, cfg *config.Config) (Provider, error) {
	agent, err := cfg.GetAgent(agentName)
	if err != nil {
		return nil, err
	}

	// NewProvider owns the engine dispatch so both entry points stay in sync.
	return NewProvider(agent.Provider, cfg)
}
