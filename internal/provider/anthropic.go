package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/peterwwillis/zop/internal/config"
)

const anthropicDefaultBase = "https://api.anthropic.com"
const anthropicAPIVersion = "2023-06-01"

type anthropicProvider struct {
	apiKey  string
	baseURL string
	client  *http.Client
}

func newAnthropic(provCfg config.ProviderConfig) (*anthropicProvider, error) {
	base := provCfg.BaseURL
	if base == "" {
		base = anthropicDefaultBase
	}
	return &anthropicProvider{
		apiKey:  provCfg.APIKey(),
		baseURL: base,
		client:  NewHTTPClient(),
	}, nil
}

func (p *anthropicProvider) Name() string { return "anthropic" }

// anthropicRequest is the JSON body for POST /v1/messages.
//
// Temperature and TopP are pointers so a configured 0 (the deterministic
// setting) reaches the wire: with omitempty on plain floats it was omitted and
// the API applied its own default of 1.0 instead.
type anthropicRequest struct {
	Model       string             `json:"model"`
	MaxTokens   int                `json:"max_tokens"`
	Temperature *float32           `json:"temperature,omitempty"`
	TopP        *float32           `json:"top_p,omitempty"`
	Stream      bool               `json:"stream,omitempty"`
	System      string             `json:"system,omitempty"`
	Messages    []anthropicMessage `json:"messages"`
	Tools       []anthropicTool    `json:"tools,omitempty"`
}

type anthropicTool struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	InputSchema interface{} `json:"input_schema"`
}

type anthropicMessage struct {
	Role    string           `json:"role"`
	Content []anthropicBlock `json:"content"`
}

type anthropicBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`          // For tool_use and tool_result
	Name      string          `json:"name,omitempty"`        // For tool_use
	Input     json.RawMessage `json:"input,omitempty"`       // For tool_use
	ToolUseID string          `json:"tool_use_id,omitempty"` // For tool_result
	Content   string          `json:"content,omitempty"`     // For tool_result
}

type anthropicResponse struct {
	Content []anthropicBlock `json:"content"`
	Error   *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type anthropicModelListResponse struct {
	Data    []anthropicModelInfo `json:"data"`
	FirstID string               `json:"first_id"`
	LastID  string               `json:"last_id"`
	HasMore bool                 `json:"has_more"`
}

type anthropicModelInfo struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	CreatedAt   string `json:"created_at"`
	Description string `json:"description,omitempty"`
}

func (p *anthropicProvider) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	// Combine all system messages instead of last-one-wins.
	var systemParts []string
	var msgs []anthropicMessage
	appendMsg := func(role string, blocks []anthropicBlock) {
		// Anthropic rejects consecutive messages with the same role; merge.
		if n := len(msgs); n > 0 && msgs[n-1].Role == role {
			msgs[n-1].Content = append(msgs[n-1].Content, blocks...)
			return
		}
		msgs = append(msgs, anthropicMessage{Role: role, Content: blocks})
	}
	for _, m := range req.Messages {
		if m.Role == "system" {
			if m.Content != "" {
				systemParts = append(systemParts, m.Content)
			}
			continue
		}

		var blocks []anthropicBlock
		role := m.Role
		switch m.Role {
		case "assistant":
			if m.Content != "" {
				blocks = append(blocks, anthropicBlock{Type: "text", Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				blocks = append(blocks, anthropicBlock{
					Type:  "tool_use",
					ID:    tc.ID,
					Name:  tc.Name,
					Input: json.RawMessage(tc.Arguments),
				})
			}
		case "tool":
			// The Messages API only accepts user/assistant roles; tool_result
			// blocks belong in a user message.
			role = "user"
			blocks = append(blocks, anthropicBlock{
				Type:      "tool_result",
				ToolUseID: m.ToolID,
				Content:   m.Content,
			})
		default:
			blocks = append(blocks, anthropicBlock{Type: "text", Text: m.Content})
		}
		if len(blocks) > 0 {
			appendMsg(role, blocks)
		}
	}

	var tools []anthropicTool
	for _, t := range req.Tools {
		tools = append(tools, anthropicTool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: t.Parameters,
		})
	}

	temperature, topP := req.Model.Temperature, req.Model.TopP
	body := anthropicRequest{
		Model:       req.Model.ModelID,
		Temperature: &temperature,
		TopP:        &topP,
		System:      strings.Join(systemParts, "\n\n"),
		Messages:    msgs,
		Tools:       tools,
	}
	// Anthropic requires max_tokens; a zero value makes the API return 400.
	body.MaxTokens = req.Model.MaxTokens
	if body.MaxTokens <= 0 {
		body.MaxTokens = defaultAnthropicMaxTokens
	}

	if req.Stream && req.StreamFunc != nil {
		body.Stream = true
		return p.streamCompletion(ctx, body, req.StreamFunc)
	}

	data, err := json.Marshal(body)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("anthropic marshal: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		p.baseURL+"/v1/messages", bytes.NewReader(data))
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("anthropic request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", p.apiKey)
	httpReq.Header.Set("anthropic-version", anthropicAPIVersion)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("anthropic http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return CompletionResponse{}, fmt.Errorf("anthropic API status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("anthropic read body: %w", err)
	}

	var aResp anthropicResponse
	if err := json.Unmarshal(raw, &aResp); err != nil {
		return CompletionResponse{}, fmt.Errorf("anthropic unmarshal: %w", err)
	}

	if aResp.Error != nil {
		return CompletionResponse{}, fmt.Errorf("anthropic API error (%s): %s", aResp.Error.Type, aResp.Error.Message)
	}

	var result CompletionResponse
	for _, c := range aResp.Content {
		switch c.Type {
		case "text":
			result.Content += c.Text
		case "tool_use":
			result.ToolCalls = append(result.ToolCalls, ToolCall{
				ID:        c.ID,
				Name:      c.Name,
				Arguments: string(c.Input),
			})
		}
	}
	if result.Content == "" && len(result.ToolCalls) == 0 {
		return CompletionResponse{}, fmt.Errorf("anthropic returned no content")
	}
	return result, nil
}

func (p *anthropicProvider) ListModels(ctx context.Context) ([]ModelInfo, error) {
	ctx, cancel := WithModelListTimeout(ctx)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet,
		p.baseURL+"/v1/models", nil)
	if err != nil {
		return nil, fmt.Errorf("anthropic request: %w", err)
	}
	httpReq.Header.Set("x-api-key", p.apiKey)
	httpReq.Header.Set("anthropic-version", anthropicAPIVersion)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("anthropic http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("anthropic API status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("anthropic read body: %w", err)
	}

	var modelResp anthropicModelListResponse
	if err := json.Unmarshal(raw, &modelResp); err != nil {
		return nil, fmt.Errorf("anthropic unmarshal: %w", err)
	}

	result := make([]ModelInfo, len(modelResp.Data))
	for i, m := range modelResp.Data {
		result[i] = ModelInfo{
			ID:          m.ID,
			Name:        m.ID,
			Description: m.Description,
		}
	}
	return result, nil
}

// defaultAnthropicMaxTokens is used when the model config leaves max_tokens
// unset; the Messages API rejects requests with max_tokens <= 0.
const defaultAnthropicMaxTokens = 4096

// streamCompletion sends an already-built request with stream:true and
// reassembles the SSE event stream into a CompletionResponse, invoking fn
// for each text delta.
func (p *anthropicProvider) streamCompletion(ctx context.Context, body anthropicRequest, fn func(string)) (CompletionResponse, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("anthropic marshal: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		p.baseURL+"/v1/messages", bytes.NewReader(data))
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("anthropic request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", p.apiKey)
	httpReq.Header.Set("anthropic-version", anthropicAPIVersion)
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("anthropic http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return CompletionResponse{}, fmt.Errorf("anthropic API status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	// Blocks are accumulated by content index; text deltas stream out as
	// they arrive and tool_use JSON fragments are stitched back together.
	blocks := make(map[int]*anthropicBlock)
	var order []int

	err = scanSSE(resp.Body, func(event string, payload []byte) error {
		if len(payload) == 0 {
			return nil
		}
		switch event {
		case "content_block_start":
			var ev struct {
				Index        int            `json:"index"`
				ContentBlock anthropicBlock `json:"content_block"`
			}
			if err := json.Unmarshal(payload, &ev); err != nil {
				return fmt.Errorf("anthropic stream block_start: %w", err)
			}
			b := ev.ContentBlock
			if b.Type == "tool_use" && b.Input == nil {
				b.Input = json.RawMessage("")
			}
			blocks[ev.Index] = &b
			order = append(order, ev.Index)
		case "content_block_delta":
			var ev struct {
				Index int `json:"index"`
				Delta struct {
					Type        string `json:"type"`
					Text        string `json:"text"`
					PartialJSON string `json:"partial_json"`
				} `json:"delta"`
			}
			if err := json.Unmarshal(payload, &ev); err != nil {
				return fmt.Errorf("anthropic stream delta: %w", err)
			}
			switch ev.Delta.Type {
			case "text_delta":
				if b, ok := blocks[ev.Index]; ok {
					b.Text += ev.Delta.Text
				}
				fn(ev.Delta.Text)
			case "input_json_delta":
				if b, ok := blocks[ev.Index]; ok {
					b.Input = json.RawMessage(string(b.Input) + ev.Delta.PartialJSON)
				}
			}
		case "error":
			var ev struct {
				Error struct {
					Type    string `json:"type"`
					Message string `json:"message"`
				} `json:"error"`
			}
			_ = json.Unmarshal(payload, &ev)
			return fmt.Errorf("anthropic stream error (%s): %s", ev.Error.Type, ev.Error.Message)
		}
		return nil
	})
	if err != nil {
		// Reassemble whatever text arrived before the failure so the caller
		// can persist the partial reply the user already watched stream.
		if partial := anthropicBlocksText(blocks, order); partial != "" {
			return CompletionResponse{Content: partial}, &PartialError{Content: partial, Err: err}
		}
		return CompletionResponse{}, err
	}

	sort.Ints(order)
	var result CompletionResponse
	for _, idx := range order {
		b := blocks[idx]
		switch b.Type {
		case "text":
			result.Content += b.Text
		case "tool_use":
			input := string(b.Input)
			if input == "" {
				input = "{}"
			}
			result.ToolCalls = append(result.ToolCalls, ToolCall{
				ID:        b.ID,
				Name:      b.Name,
				Arguments: input,
			})
		}
	}
	if result.Content == "" && len(result.ToolCalls) == 0 {
		return CompletionResponse{}, fmt.Errorf("anthropic returned no content")
	}
	return result, nil
}

// anthropicBlocksText concatenates the text of all text blocks recorded so
// far, in stream order. Used to salvage a partial reply after a mid-stream
// failure.
func anthropicBlocksText(blocks map[int]*anthropicBlock, order []int) string {
	var sb strings.Builder
	for _, idx := range order {
		b, ok := blocks[idx]
		if !ok || b.Type != "text" {
			continue
		}
		sb.WriteString(b.Text)
	}
	return sb.String()
}
