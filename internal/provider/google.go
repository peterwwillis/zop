package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/peterwwillis/zop/internal/config"
)

const googleDefaultBase = "https://generativelanguage.googleapis.com"

type googleProvider struct {
	apiKey  string
	baseURL string
	client  *http.Client
}

func newGoogle(provCfg config.ProviderConfig) (*googleProvider, error) {
	base := provCfg.BaseURL
	if base == "" {
		base = googleDefaultBase
	}
	return &googleProvider{
		apiKey:  provCfg.APIKey(),
		baseURL: base,
		client:  NewHTTPClient(),
	}, nil
}

func (p *googleProvider) Name() string { return "google" }

// Google Gemini generateContent types.
type googleRequest struct {
	Contents          []googleContent         `json:"contents"`
	SystemInstruction *googleContent          `json:"systemInstruction,omitempty"`
	GenerationConfig  *googleGenerationConfig `json:"generationConfig,omitempty"`
	Tools             []googleTool            `json:"tools,omitempty"`
}

type googleTool struct {
	FunctionDeclarations []googleFunctionDeclaration `json:"function_declarations,omitempty"`
}

type googleFunctionDeclaration struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Parameters  interface{} `json:"parameters,omitempty"`
}

type googleContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []googlePart `json:"parts"`
}

type googlePart struct {
	Text             string                  `json:"text,omitempty"`
	FunctionCall     *googleFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *googleFunctionResponse `json:"functionResponse,omitempty"`
}

type googleFunctionCall struct {
	Name string                 `json:"name"`
	Args map[string]interface{} `json:"args"`
}

type googleFunctionResponse struct {
	Name     string                 `json:"name"`
	Response map[string]interface{} `json:"response"`
}

// googleGenerationConfig carries the sampling parameters. Temperature, TopP
// and TopK are pointers so a configured 0 reaches the wire: with omitempty on
// plain numbers it was omitted and Gemini applied its own default instead.
// 0 means deterministic sampling for temperature/top_p and "no top-k
// constraint" for top_k, so all three must be sent even when 0.
type googleGenerationConfig struct {
	MaxOutputTokens int      `json:"maxOutputTokens,omitempty"`
	Temperature     *float32 `json:"temperature,omitempty"`
	TopP            *float32 `json:"topP,omitempty"`
	TopK            *int     `json:"topK,omitempty"`
}

type googleResponse struct {
	Candidates []struct {
		Content googleContent `json:"content"`
	} `json:"candidates"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error,omitempty"`
}

type googleModelListResponse struct {
	Models        []googleModelInfo `json:"models"`
	NextPageToken string            `json:"nextPageToken,omitempty"`
}

type googleModelInfo struct {
	Name                       string   `json:"name"`
	Version                    string   `json:"version"`
	DisplayName                string   `json:"displayName"`
	Description                string   `json:"description"`
	InputModalities            []string `json:"inputModalities"`
	OutputModalities           []string `json:"outputModalities"`
	MaximumTokenLimit          int64    `json:"maximumTokenLimit"`
	SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
}

func (p *googleProvider) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	// Combine all system messages instead of last-one-wins. The CLI and web
	// stack several system messages (agent prompt, ZOP.md, tools notice);
	// keeping only the last silently dropped the configured prompt.
	var systemParts []string
	var contents []googleContent

	toolNames := googleToolNames(req.Messages)

	for _, m := range req.Messages {
		if m.Role == "system" {
			if m.Content != "" {
				systemParts = append(systemParts, m.Content)
			}
			continue
		}

		var parts []googlePart
		role := m.Role
		switch m.Role {
		case "assistant":
			role = "model"
			if m.Content != "" {
				parts = append(parts, googlePart{Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				var args map[string]interface{}
				if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
					return CompletionResponse{}, fmt.Errorf("decoding tool call arguments for %q: %w", tc.Name, err)
				}
				parts = append(parts, googlePart{
					FunctionCall: &googleFunctionCall{Name: tc.Name, Args: args},
				})
			}
		case "tool":
			// The generateContent API only accepts user/model roles;
			// functionResponse parts belong in a user-role content.
			role = "user"
			parts = append(parts, googlePart{
				FunctionResponse: &googleFunctionResponse{
					Name:     googleFunctionName(m, toolNames),
					Response: googleFunctionResponseBody(m.Content),
				},
			})
		default:
			parts = append(parts, googlePart{Text: m.Content})
		}
		if len(parts) > 0 {
			contents = append(contents, googleContent{Role: role, Parts: parts})
		}
	}

	var systemInstruction *googleContent
	if len(systemParts) > 0 {
		systemInstruction = &googleContent{
			Parts: []googlePart{{Text: strings.Join(systemParts, "\n\n")}},
		}
	}

	var funcDecls []googleFunctionDeclaration
	for _, t := range req.Tools {
		funcDecls = append(funcDecls, googleFunctionDeclaration{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.Parameters,
		})
	}

	temperature, topP, topK := req.Model.Temperature, req.Model.TopP, req.Model.TopK
	gReq := googleRequest{
		Contents:          contents,
		SystemInstruction: systemInstruction,
		GenerationConfig: &googleGenerationConfig{
			MaxOutputTokens: req.Model.MaxTokens,
			Temperature:     &temperature,
			TopP:            &topP,
			TopK:            &topK,
		},
	}
	if len(funcDecls) > 0 {
		gReq.Tools = []googleTool{{FunctionDeclarations: funcDecls}}
	}

	if req.Stream && req.StreamFunc != nil {
		return p.streamCompletion(ctx, gReq, req.Model.ModelID, req.StreamFunc)
	}

	data, err := json.Marshal(gReq)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("google marshal: %w", err)
	}

	url := fmt.Sprintf("%s/v1beta/models/%s:generateContent", p.baseURL, req.Model.ModelID)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("google request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	p.setAPIKey(httpReq)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("google http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return CompletionResponse{}, fmt.Errorf("google API status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("google read body: %w", err)
	}

	var gResp googleResponse
	if err := json.Unmarshal(raw, &gResp); err != nil {
		return CompletionResponse{}, fmt.Errorf("google unmarshal: %w", err)
	}

	if gResp.Error != nil {
		return CompletionResponse{}, fmt.Errorf("google API error (%s): %s", gResp.Error.Status, gResp.Error.Message)
	}

	var result CompletionResponse
	// Aggregate only the first candidate: with candidateCount > 1 the other
	// candidates are alternative completions and concatenating them
	// duplicated output.
	if len(gResp.Candidates) > 0 {
		for _, part := range gResp.Candidates[0].Content.Parts {
			if part.Text != "" {
				result.Content += part.Text
			}
			if part.FunctionCall != nil {
				argsData, _ := json.Marshal(part.FunctionCall.Args)
				result.ToolCalls = append(result.ToolCalls, ToolCall{
					ID:        part.FunctionCall.Name, // Gemini doesn't always have IDs, uses Name
					Name:      part.FunctionCall.Name,
					Arguments: string(argsData),
				})
			}
		}
	}
	if result.Content == "" && len(result.ToolCalls) == 0 {
		return CompletionResponse{}, fmt.Errorf("google returned no content")
	}
	return result, nil
}

func (p *googleProvider) ListModels(ctx context.Context) ([]ModelInfo, error) {
	ctx, cancel := WithModelListTimeout(ctx)
	defer cancel()

	url := fmt.Sprintf("%s/v1beta/models", p.baseURL)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("google request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	p.setAPIKey(httpReq)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("google http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("google API status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("google read body: %w", err)
	}

	var modelResp googleModelListResponse
	if err := json.Unmarshal(raw, &modelResp); err != nil {
		return nil, fmt.Errorf("google unmarshal: %w", err)
	}

	result := make([]ModelInfo, len(modelResp.Models))
	for i, m := range modelResp.Models {
		result[i] = ModelInfo{
			// The API returns names like "models/gemini-1.5-pro", but
			// request URLs are built from the ID, so keeping the prefix
			// produced models/models/... (404) and broke glob matching.
			ID:          strings.TrimPrefix(m.Name, "models/"),
			Name:        m.DisplayName,
			Description: m.Description,
		}
	}
	return result, nil
}

// googleToolNames indexes the tool-call id -> function name mapping from the
// assistant turns of a transcript. Tool messages recorded before
// Message.ToolName existed (or by another provider's adapter) carry only the
// opaque call id, so the name is recovered from the call that issued it.
func googleToolNames(messages []Message) map[string]string {
	names := make(map[string]string)
	for _, m := range messages {
		if m.Role != "assistant" {
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc.ID != "" && tc.Name != "" {
				names[tc.ID] = tc.Name
			}
		}
	}
	return names
}

// googleFunctionName returns the function name to label a tool result with.
// Gemini matches functionResponse to functionCall by NAME, so sending the
// opaque call id (as this adapter used to) makes the API reject or
// mis-associate the result on the next turn. Explicit names win, then the name
// of the call that produced this result, and finally the id itself: Gemini's
// own ids are the function names.
func googleFunctionName(m Message, toolNames map[string]string) string {
	if m.ToolName != "" {
		return m.ToolName
	}
	if name, ok := toolNames[m.ToolID]; ok {
		return name
	}
	return m.ToolID
}

// googleFunctionResponseBody builds the object Gemini expects in
// functionResponse.response. The API requires a JSON object there, but tool
// errors ("Error: tool ... not found") and MCP tools hand back plain text,
// which used to abort the round with "decoding tool result". Such text is
// wrapped as {"result": <text>} instead.
func googleFunctionResponseBody(content string) map[string]interface{} {
	if strings.TrimSpace(content) == "" {
		return map[string]interface{}{}
	}
	var obj map[string]interface{}
	if err := json.Unmarshal([]byte(content), &obj); err == nil && obj != nil {
		return obj
	}
	return map[string]interface{}{"result": content}
}

// setAPIKey attaches the API key via header rather than a URL query string,
// so the key cannot leak into logs, proxies, or referrer headers.
func (p *googleProvider) setAPIKey(req *http.Request) {
	req.Header.Set("x-goog-api-key", p.apiKey)
}

// streamCompletion calls :streamGenerateContent?alt=sse and reassembles the
// chunked responses into a CompletionResponse, invoking fn for each text
// delta. Only the first candidate of each chunk is used.
func (p *googleProvider) streamCompletion(ctx context.Context, gReq googleRequest, modelID string, fn func(string)) (CompletionResponse, error) {
	data, err := json.Marshal(gReq)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("google marshal: %w", err)
	}

	url := fmt.Sprintf("%s/v1beta/models/%s:streamGenerateContent?alt=sse", p.baseURL, modelID)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("google request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	p.setAPIKey(httpReq)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("google http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return CompletionResponse{}, fmt.Errorf("google API status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var result CompletionResponse
	err = scanSSE(resp.Body, func(event string, payload []byte) error {
		if len(payload) == 0 {
			return nil
		}
		var chunk googleResponse
		if err := json.Unmarshal(payload, &chunk); err != nil {
			return fmt.Errorf("google stream unmarshal: %w", err)
		}
		if chunk.Error != nil {
			return fmt.Errorf("google API error (%s): %s", chunk.Error.Status, chunk.Error.Message)
		}
		if len(chunk.Candidates) == 0 {
			return nil
		}
		for _, part := range chunk.Candidates[0].Content.Parts {
			if part.Text != "" {
				result.Content += part.Text
				fn(part.Text)
			}
			if part.FunctionCall != nil {
				argsData, _ := json.Marshal(part.FunctionCall.Args)
				result.ToolCalls = append(result.ToolCalls, ToolCall{
					ID:        part.FunctionCall.Name,
					Name:      part.FunctionCall.Name,
					Arguments: string(argsData),
				})
			}
		}
		return nil
	})
	if err != nil {
		// Keep the text that already streamed to the caller so a stopped turn
		// persists the partial reply instead of losing it.
		if result.Content != "" {
			return CompletionResponse{Content: result.Content}, &PartialError{Content: result.Content, Err: err}
		}
		return CompletionResponse{}, err
	}
	if result.Content == "" && len(result.ToolCalls) == 0 {
		return CompletionResponse{}, fmt.Errorf("google returned no content")
	}
	return result, nil
}
