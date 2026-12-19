package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	openai "github.com/sashabaranov/go-openai"

	"github.com/peterwwillis/zop/internal/config"
)

// openAICompatibleProvider handles OpenAI, OpenRouter, Ollama, and Azure
// backends, all of which expose an OpenAI-compatible REST API.
type openAICompatibleProvider struct {
	name string
	// modelLister is the go-openai client, used only to list models. Chat
	// completions go through the shared providerHTTP plumbing because the SDK
	// types cannot express the wire contract (see openAIChatRequest).
	modelLister *openai.Client
	cfg         openai.ClientConfig
	*providerHTTP
	azure      bool   // Azure serves models as deployment paths and uses api-key auth
	apiVersion string // sent as ?api-version=N when set
}

func newOpenAICompatible(name string, provCfg config.ProviderConfig) (*openAICompatibleProvider, error) {
	cfg := openai.DefaultConfig(provCfg.APIKey())
	if provCfg.BaseURL != "" {
		cfg.BaseURL = provCfg.BaseURL
	}
	if provCfg.APIVersion != "" {
		cfg.APIVersion = provCfg.APIVersion
	}
	httpClient := NewHTTPClient()
	cfg.HTTPClient = httpClient

	// A bearer token is only sent when one is configured; an empty header
	// would make every unauthenticated endpoint reject the request.
	headers := map[string]string{}
	if provCfg.APIKey() != "" {
		headers["Authorization"] = "Bearer " + provCfg.APIKey()
	}

	return &openAICompatibleProvider{
		name:         name,
		modelLister:  openai.NewClientWithConfig(cfg),
		cfg:          cfg,
		providerHTTP: newProviderHTTP(httpClient, cfg.BaseURL, headers),
		apiVersion:   cfg.APIVersion,
	}, nil
}

// newAzureCompatible builds the shared client state for the Azure engine. It
// differs from the OpenAI path only in URL shape (deployment paths), auth
// header (api-key), and the mandatory api-version query.
func newAzureCompatible(name string, provCfg config.ProviderConfig, clientCfg openai.ClientConfig) *openAICompatibleProvider {
	// The SDK holds the client as an HTTPDoer; the shared plumbing needs the
	// concrete client so connection bounds and per-call deadlines apply.
	httpClient, ok := clientCfg.HTTPClient.(*http.Client)
	if !ok || httpClient == nil {
		httpClient = NewHTTPClient()
	}
	return &openAICompatibleProvider{
		name:        name,
		modelLister: openai.NewClientWithConfig(clientCfg),
		cfg:         clientCfg,
		providerHTTP: newProviderHTTP(httpClient, clientCfg.BaseURL, map[string]string{
			openai.AzureAPIKeyHeader: provCfg.APIKey(),
		}),
		azure:      true,
		apiVersion: clientCfg.APIVersion,
	}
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
	// Bound the metadata call: an unreachable endpoint must not park the
	// caller forever (ding-c79b784d).
	ctx, cancel := WithModelListTimeout(ctx)
	defer cancel()

	// Ollama uses /api/tags instead of /v1/models. Detect it by provider
	// name, the well-known port on any host (localhost, 127.0.0.1, docker
	// hostnames, LAN IPs), or an "ollama" hostname.
	isOllama := looksLikeOllama(p.name, p.cfg.BaseURL)

	if isOllama {
		return p.listModelsOllama(ctx)
	}

	models, err := p.modelLister.ListModels(ctx)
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

	// Native Ollama endpoints live on a different base than the
	// OpenAI-compatible one, so this call gets its own plumbing instead of
	// borrowing the provider's.
	tagsEndpoint := newProviderHTTP(p.client, baseURL, nil)
	resp, err := tagsEndpoint.do(ctx, call{method: http.MethodGet, path: "/api/tags"})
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

// ── Chat completion wire types ───────────────────────────────────────────
//
// These replace go-openai's ChatCompletionRequest / ChatCompletionMessage.
// That struct tags Temperature and TopP with omitempty, so a configured 0
// (the deterministic setting) was dropped from the request and the provider
// applied its own default of 1.0 — the opposite of the configuration. Here
// both are pointers that Complete always fills in, so an explicit 0 reaches
// the wire.

// openAIChatRequest is the POST /chat/completions request body. Field order is
// part of the wire contract captured by testdata/*/request.*.json.
type openAIChatRequest struct {
	Model    string              `json:"model"`
	Messages []openAIChatMessage `json:"messages"`
	// MaxTokens is the legacy field name. Newer OpenAI reasoning models (the
	// o-series and gpt-5 families) reject it and require
	// max_completion_tokens instead, so buildChatRequest fills exactly one of
	// the two per model (see usesMaxCompletionTokens).
	MaxTokens           int                 `json:"max_tokens,omitempty"`
	MaxCompletionTokens int                 `json:"max_completion_tokens,omitempty"`
	Temperature         *float32            `json:"temperature,omitempty"`
	TopP                *float32            `json:"top_p,omitempty"`
	FrequencyPenalty    float32             `json:"frequency_penalty,omitempty"`
	Stream              bool                `json:"stream,omitempty"`
	StreamOptions       *openAIStreamOption `json:"stream_options,omitempty"`
	Tools               []openAITool        `json:"tools,omitempty"`
}

// openAIStreamOption asks a streaming server to report token usage in a final
// chunk. Without it OpenAI-compatible servers send no usage while streaming.
type openAIStreamOption struct {
	IncludeUsage bool `json:"include_usage"`
}

// openAIUsage is the token block of a reply. Classic chat models name the
// counts prompt/completion, newer ones input/output; both are accepted.
type openAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
}

// usage converts the wire block to provider.Usage.
func (u *openAIUsage) usage() Usage {
	if u == nil {
		return Usage{}
	}
	in := u.PromptTokens
	if in == 0 {
		in = u.InputTokens
	}
	out := u.CompletionTokens
	if out == 0 {
		out = u.OutputTokens
	}
	return Usage{InputTokens: in, OutputTokens: out}
}

type openAIChatMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type openAITool struct {
	Type     string            `json:"type"`
	Function openAIFunctionDef `json:"function"`
}

type openAIFunctionDef struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Parameters  interface{} `json:"parameters,omitempty"`
}

type openAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIFunctionCall `json:"function"`
}

type openAIFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAIErrorBody struct {
	Message string      `json:"message"`
	Type    string      `json:"type"`
	Code    interface{} `json:"code"`
}

// openAIText accepts either a JSON string or an array of content parts. Some
// OpenAI-compatible servers reply with the array form; failing the whole turn
// over it would be a regression, so unknown shapes simply yield no text.
type openAIText string

func (t *openAIText) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		*t = openAIText(text)
		return nil
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &parts); err != nil {
		*t = ""
		return nil
	}
	var sb strings.Builder
	for _, p := range parts {
		sb.WriteString(p.Text)
	}
	*t = openAIText(sb.String())
	return nil
}

// openAIChatResponse is the non-streamed reply.
type openAIChatResponse struct {
	Choices []struct {
		Message struct {
			Content   openAIText       `json:"content"`
			ToolCalls []openAIToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage *openAIUsage     `json:"usage,omitempty"`
	Error *openAIErrorBody `json:"error,omitempty"`
}

// openAIChatChunk is one streamed delta.
type openAIChatChunk struct {
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    *int               `json:"index"`
				ID       string             `json:"id"`
				Function openAIFunctionCall `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *openAIUsage     `json:"usage,omitempty"`
	Error *openAIErrorBody `json:"error,omitempty"`
}

// buildChatRequest converts a CompletionRequest into the wire body. The
// sampling parameters are always set: an explicit 0 must be sent, never
// replaced by the provider's default.
func buildChatRequest(req CompletionRequest) openAIChatRequest {
	msgs := make([]openAIChatMessage, len(req.Messages))
	for i, m := range req.Messages {
		var toolCalls []openAIToolCall
		for _, tc := range m.ToolCalls {
			toolCalls = append(toolCalls, openAIToolCall{
				ID:       tc.ID,
				Type:     "function",
				Function: openAIFunctionCall{Name: tc.Name, Arguments: tc.Arguments},
			})
		}
		msgs[i] = openAIChatMessage{
			Role:       m.Role,
			Content:    m.Content,
			ToolCalls:  toolCalls,
			ToolCallID: m.ToolID,
		}
	}

	var tools []openAITool
	for _, t := range req.Tools {
		tools = append(tools, openAITool{
			Type: "function",
			Function: openAIFunctionDef{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  t.Parameters,
			},
		})
	}

	temperature, topP := req.Model.Temperature, req.Model.TopP
	body := openAIChatRequest{
		Model:       req.Model.ModelID,
		Messages:    msgs,
		Temperature: &temperature,
		TopP:        &topP,
		Tools:       tools,
	}
	if req.Model.MaxTokens != 0 {
		if usesMaxCompletionTokens(req.Model.ModelID) {
			body.MaxCompletionTokens = req.Model.MaxTokens
		} else {
			body.MaxTokens = req.Model.MaxTokens
		}
	}
	if req.Model.RepeatPenalty != 0 {
		body.FrequencyPenalty = req.Model.RepeatPenalty
	}
	return body
}

// usesMaxCompletionTokens reports whether the model family rejects the legacy
// max_tokens field and requires max_completion_tokens. The o-series (o1, o3,
// o4-mini, ...) and the gpt-5 family enforce this; classic chat models accept
// both, and local OpenAI-compatible servers (llama.cpp, llama-swap, vLLM) keep
// working with the legacy field, so only the reasoning families switch.
func usesMaxCompletionTokens(modelID string) bool {
	id := strings.ToLower(modelID)
	if strings.HasPrefix(id, "gpt-5") {
		return true
	}
	// o-series: "o" + one family digit, then end, "-", or "." (o3-pro), so
	// names that merely start with o ("olmo", "openrouter/...") do not match.
	rest, ok := strings.CutPrefix(id, "o")
	if !ok || len(rest) == 0 || rest[0] < '1' || rest[0] > '9' {
		return false
	}
	after := rest[1:]
	return after == "" || after[0] == '-' || after[0] == '.'
}

// chatPath builds the path of the /chat/completions endpoint for the
// configured provider. Azure addresses every model as a deployment and carries
// an api-version query; the other engines use the plain OpenAI path.
func (p *openAICompatibleProvider) chatPath(model string) string {
	path := "/chat/completions"
	if p.azure {
		path = "/openai/deployments/" + model + "/chat/completions"
	}
	if p.apiVersion != "" {
		path += "?api-version=" + url.QueryEscape(p.apiVersion)
	}
	return path
}

// postCompletion sends the marshaled request body and returns the open reply.
// Status handling is shared (see providerHTTP.do); the wrapped message keeps
// this adapter's "openai completion" wording.
func (p *openAICompatibleProvider) postCompletion(ctx context.Context, body openAIChatRequest) (*http.Response, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("openai marshal: %w", err)
	}

	resp, err := p.do(ctx, call{method: http.MethodPost, path: p.chatPath(body.Model), body: data})
	if err != nil {
		return nil, fmt.Errorf("openai completion: %w", err)
	}
	return resp, nil
}

func (p *openAICompatibleProvider) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	body := buildChatRequest(req)

	if req.Stream && req.StreamFunc != nil {
		// Only mark the request as streaming when we actually stream; a plain
		// completion with stream:true makes servers return an SSE response that
		// the non-streaming path cannot parse.
		body.Stream = true
		body.StreamOptions = &openAIStreamOption{IncludeUsage: true}
		return p.streamCompletion(ctx, body, req.StreamFunc)
	}
	return p.syncCompletion(ctx, body)
}

func (p *openAICompatibleProvider) syncCompletion(ctx context.Context, body openAIChatRequest) (CompletionResponse, error) {
	resp, err := p.postCompletion(ctx, body)
	if err != nil {
		return CompletionResponse{}, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("openai read body: %w", err)
	}

	var parsed openAIChatResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return CompletionResponse{}, fmt.Errorf("openai completion: unmarshal: %w", err)
	}
	if parsed.Error != nil {
		return CompletionResponse{}, fmt.Errorf("openai completion: %s", providerErrorText(raw, parsed.Error.Message))
	}
	if len(parsed.Choices) == 0 {
		return CompletionResponse{}, fmt.Errorf("openai returned no choices")
	}

	msg := parsed.Choices[0].Message
	var toolCalls []ToolCall
	for _, tc := range msg.ToolCalls {
		toolCalls = append(toolCalls, ToolCall{
			ID:        tc.ID,
			Name:      tc.Function.Name,
			Arguments: tc.Function.Arguments,
		})
	}

	return CompletionResponse{
		Content:   string(msg.Content),
		ToolCalls: toolCalls,
		Usage:     parsed.Usage.usage(),
	}, nil
}

// decodeOpenAIStreamPayload turns one SSE payload into chat chunks. OpenAI and
// compatible servers send one JSON object per data line terminated by a
// literal [DONE] sentinel that is not JSON, but the SSE spec allows an event to
// span several data lines, and some servers omit the blank separator line
// entirely. Feeding every non-sentinel line to one json.Decoder accepts all of
// those shapes.
func decodeOpenAIStreamPayload(payload []byte) ([]openAIChatChunk, error) {
	var lines [][]byte
	for _, line := range bytes.Split(payload, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || bytes.Equal(line, []byte("[DONE]")) {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return nil, nil
	}

	dec := json.NewDecoder(bytes.NewReader(bytes.Join(lines, []byte("\n"))))
	var chunks []openAIChatChunk
	for {
		var chunk openAIChatChunk
		if err := dec.Decode(&chunk); err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
		chunks = append(chunks, chunk)
	}
	return chunks, nil
}

func (p *openAICompatibleProvider) streamCompletion(ctx context.Context, body openAIChatRequest, fn func(string)) (CompletionResponse, error) {
	resp, err := p.postCompletion(ctx, body)
	if err != nil {
		return CompletionResponse{}, err
	}
	defer resp.Body.Close()

	var full strings.Builder
	toolCalls := make(map[int]*ToolCall)
	var toolOrder []int
	var usage Usage

	err = newEventStream(resp.Body).each(func(_ string, payload []byte) error {
		chunks, err := decodeOpenAIStreamPayload(payload)
		if err != nil {
			return fmt.Errorf("openai stream unmarshal: %w", err)
		}
		for _, chunk := range chunks {
			if chunk.Error != nil {
				return fmt.Errorf("openai stream error: %s", chunk.Error.Message)
			}
			// A usage-only final chunk has empty choices; take the block
			// before the choice check or it is dropped.
			if chunk.Usage != nil {
				usage = chunk.Usage.usage()
			}
			if len(chunk.Choices) == 0 {
				continue
			}
			delta := chunk.Choices[0].Delta
			if delta.Content != "" {
				full.WriteString(delta.Content)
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
		return nil
	})
	if err != nil {
		// Keep what the user already saw: report the accumulated text
		// alongside the failure so the caller can persist a partial
		// reply instead of dropping the whole turn.
		if full.Len() > 0 {
			content := full.String()
			return CompletionResponse{Content: content}, &PartialError{Content: content, Err: err}
		}
		return CompletionResponse{}, err
	}

	var calls []ToolCall
	for _, idx := range toolOrder {
		calls = append(calls, *toolCalls[idx])
	}
	return CompletionResponse{Content: full.String(), ToolCalls: calls, Usage: usage}, nil
}
