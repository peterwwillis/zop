package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	openai "github.com/sashabaranov/go-openai"

	"github.com/peterwwillis/zop/internal/config"
)

// openAICompatibleProvider handles OpenAI, OpenRouter, and Ollama backends
// all of which expose an OpenAI-compatible REST API.
type openAICompatibleProvider struct {
	name   string
	client *openai.Client
	cfg    openai.ClientConfig
}

func newOpenAICompatible(name string, provCfg config.ProviderConfig) (*openAICompatibleProvider, error) {
	cfg := openai.DefaultConfig(provCfg.APIKey())
	if provCfg.BaseURL != "" {
		cfg.BaseURL = provCfg.BaseURL
	}
	if provCfg.APIVersion != "" {
		cfg.APIVersion = provCfg.APIVersion
	}
	cfg.HTTPClient = &http.Client{}
	return &openAICompatibleProvider{
		name:   name,
		client: openai.NewClientWithConfig(cfg),
		cfg:    cfg,
	}, nil
}

func (p *openAICompatibleProvider) Name() string { return p.name }

// looksLikeOllama reports whether a provider name/base URL pair refers to an
// Ollama server, which needs /api/tags for model listing.
func looksLikeOllama(name, baseURL string) bool {
	if name == "ollama" {
		return true
	}
	u := strings.ToLower(baseURL)
	if u == "" {
		return false
	}
	if strings.Contains(u, ":11434") {
		return true
	}
	if strings.Contains(u, "ollama") {
		return true
	}
	return false
}

// ollamaTagsResponse is the response from Ollama's /api/tags endpoint.
type ollamaTagsResponse struct {
	Models []struct {
		Name        string `json:"name"`
		Model       string `json:"model"`
		Size        int64  `json:"size"`
		Digest      string `json:"digest"`
		Description string `json:"description,omitempty"`
		Details     struct {
			ParentModel       string   `json:"parent_model"`
			Format            string   `json:"format"`
			Family            string   `json:"family"`
			Families          []string `json:"families"`
			ParameterSize     string   `json:"parameter_size"`
			QuantizationLevel string   `json:"quantization_level"`
		} `json:"details"`
	} `json:"models"`
}

func (p *openAICompatibleProvider) ListModels(ctx context.Context) ([]ModelInfo, error) {
	// Ollama uses /api/tags instead of /v1/models. Detect it by provider
	// name, the well-known port on any host (localhost, 127.0.0.1, docker
	// hostnames, LAN IPs), or an "ollama" hostname.
	isOllama := looksLikeOllama(p.name, p.cfg.BaseURL)

	if isOllama {
		return p.listModelsOllama(ctx)
	}

	models, err := p.client.ListModels(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing models: %w", err)
	}

	result := make([]ModelInfo, len(models.Models))
	for i, m := range models.Models {
		result[i] = ModelInfo{
			ID:      m.ID,
			Name:    m.ID,
			Created: m.CreatedAt,
			OwnedBy: m.OwnedBy,
		}
	}
	return result, nil
}

// ollamaBaseURL normalizes an OpenAI-compatible base URL for native Ollama
// API endpoints (/api/tags). Ollama providers are commonly configured with
// the OpenAI-compatible endpoint "http://host:11434/v1"; appending /api/tags
// to that yields /v1/api/tags, which 404s and made model discovery report
// zero models. Strip any /v1 suffix (with optional trailing slash).
func ollamaBaseURL(baseURL string) string {
	u := strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(u, "/v1") {
		u = strings.TrimSuffix(u, "/v1")
	}
	return u
}

func (p *openAICompatibleProvider) listModelsOllama(ctx context.Context) ([]ModelInfo, error) {
	baseURL := ollamaBaseURL(p.cfg.BaseURL)
	if baseURL == "" {
		baseURL = "http://localhost:11434"
	}

	url := baseURL + "/api/tags"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("ollama request: %w", err)
	}

	resp, err := p.cfg.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("ollama http: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("ollama read body: %w", err)
	}

	var tagsResp ollamaTagsResponse
	if err := json.Unmarshal(raw, &tagsResp); err != nil {
		return nil, fmt.Errorf("ollama unmarshal: %w", err)
	}

	result := make([]ModelInfo, len(tagsResp.Models))
	for i, m := range tagsResp.Models {
		result[i] = ModelInfo{
			ID:          m.Name,
			Name:        m.Name,
			Description: m.Details.ParameterSize + " " + m.Details.Family,
		}
	}
	return result, nil
}

func (p *openAICompatibleProvider) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	msgs := make([]openai.ChatCompletionMessage, len(req.Messages))
	for i, m := range req.Messages {
		var toolCalls []openai.ToolCall
		for _, tc := range m.ToolCalls {
			toolCalls = append(toolCalls, openai.ToolCall{
				ID:       tc.ID,
				Type:     openai.ToolTypeFunction,
				Function: openai.FunctionCall{Name: tc.Name, Arguments: tc.Arguments},
			})
		}
		msgs[i] = openai.ChatCompletionMessage{
			Role:       m.Role,
			Content:    m.Content,
			ToolCalls:  toolCalls,
			ToolCallID: m.ToolID,
		}
	}

	var tools []openai.Tool
	for _, t := range req.Tools {
		tools = append(tools, openai.Tool{
			Type: openai.ToolTypeFunction,
			Function: &openai.FunctionDefinition{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  t.Parameters,
			},
		})
	}

	oaiReq := openai.ChatCompletionRequest{
		Model:       req.Model.ModelID,
		Messages:    msgs,
		MaxTokens:   req.Model.MaxTokens,
		Temperature: req.Model.Temperature,
		TopP:        req.Model.TopP,
		Tools:       tools,
	}

	if req.Model.RepeatPenalty != 0 {
		oaiReq.FrequencyPenalty = req.Model.RepeatPenalty
	}

	if req.Stream && req.StreamFunc != nil {
		return p.streamCompletion(ctx, oaiReq, req.StreamFunc)
	}
	// Only mark the request as streaming when we actually stream; a plain
	// completion with stream:true makes servers return an SSE response that
	// the non-streaming client cannot parse.
	return p.syncCompletion(ctx, oaiReq)
}

func (p *openAICompatibleProvider) syncCompletion(ctx context.Context, req openai.ChatCompletionRequest) (CompletionResponse, error) {
	resp, err := p.client.CreateChatCompletion(ctx, req)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("openai completion: %w", err)
	}
	if len(resp.Choices) == 0 {
		return CompletionResponse{}, fmt.Errorf("openai returned no choices")
	}

	var toolCalls []ToolCall
	for _, tc := range resp.Choices[0].Message.ToolCalls {
		toolCalls = append(toolCalls, ToolCall{
			ID:        tc.ID,
			Name:      tc.Function.Name,
			Arguments: tc.Function.Arguments,
		})
	}

	return CompletionResponse{
		Content:   resp.Choices[0].Message.Content,
		ToolCalls: toolCalls,
	}, nil
}

func (p *openAICompatibleProvider) streamCompletion(ctx context.Context, req openai.ChatCompletionRequest, fn func(string)) (CompletionResponse, error) {
	stream, err := p.client.CreateChatCompletionStream(ctx, req)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("openai stream: %w", err)
	}
	defer stream.Close()

	var full string
	toolCalls := make(map[int]*ToolCall)
	var toolOrder []int
	for {
		chunk, err := stream.Recv()
		if err != nil {
			if err == io.EOF {
				break
			}
			err = fmt.Errorf("openai stream recv: %w", err)
			// Keep what the user already saw: report the accumulated text
			// alongside the failure so the caller can persist a partial
			// reply instead of dropping the whole turn.
			if full != "" {
				return CompletionResponse{Content: full}, &PartialError{Content: full, Err: err}
			}
			return CompletionResponse{}, err
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta
		if delta.Content != "" {
			full += delta.Content
			fn(delta.Content)
		}
		// Accumulate streamed tool-call fragments keyed by their index;
		// dropping these silently broke tool calling while streaming.
		for _, tc := range delta.ToolCalls {
			idx := 0
			if tc.Index != nil {
				idx = *tc.Index
			}
			cur, ok := toolCalls[idx]
			if !ok {
				cur = &ToolCall{}
				toolCalls[idx] = cur
				toolOrder = append(toolOrder, idx)
			}
			if tc.ID != "" {
				cur.ID = tc.ID
			}
			if tc.Function.Name != "" {
				cur.Name += tc.Function.Name
			}
			cur.Arguments += tc.Function.Arguments
		}
	}

	var calls []ToolCall
	for _, idx := range toolOrder {
		calls = append(calls, *toolCalls[idx])
	}
	return CompletionResponse{Content: full, ToolCalls: calls}, nil
}
