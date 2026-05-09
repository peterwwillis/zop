package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"github.com/peterwwillis/zop/internal/config"
)

// mockServer is a reusable HTTP server that simulates AI provider APIs.
type mockServer struct {
	server   *httptest.Server
	baseURL  string
	requests []mockRequest
}

type mockRequest struct {
	Method string
	Path   string
	Body   string
}

// newMockServer creates a mock server with handlers for all supported provider APIs.
func newMockServer() *mockServer {
	m := &mockServer{}
	mux := http.NewServeMux()

	// OpenAI-compatible (go-openai library uses bare paths, BaseURL includes /v1)
	mux.HandleFunc("/chat/completions", m.handleOpenAICompletion)
	// Models: OpenAI uses /models, Anthropic uses /v1/models
	// Register both; /models handler detects Anthropic by x-api-key header
	mux.HandleFunc("/models", m.handleModels)
	mux.HandleFunc("/v1/models", m.handleModels)
	// Ollama /api/tags
	mux.HandleFunc("/api/tags", m.handleOllamaTags)
	// Anthropic /v1/messages
	mux.HandleFunc("/v1/messages", m.handleAnthropicMessages)
	// Google /v1beta/models/{model}:generateContent
	mux.HandleFunc("/v1beta/models/", m.handleGoogleGenerateContent)
	// Google /v1beta/models (model listing)
	mux.HandleFunc("/v1beta/models", m.handleGoogleModels)

	m.server = httptest.NewServer(mux)
	m.baseURL = m.server.URL
	return m
}

func (m *mockServer) Close() {
	m.server.Close()
}

func (m *mockServer) recordRequest(r *http.Request) {
	var body string
	if r.Body != nil {
		data, err := io.ReadAll(r.Body)
		if err == nil {
			body = string(data)
			// Restore the body so downstream handlers can read it
			r.Body = io.NopCloser(bytes.NewReader(data))
		}
	}
	m.requests = append(m.requests, mockRequest{
		Method: r.Method,
		Path:   r.URL.Path,
		Body:   body,
	})
}

// --- OpenAI handlers ---

type openAIChatCompletionRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
	Stream bool `json:"stream"`
}

type openAIChatCompletionResponse struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	Model   string `json:"model"`
	Choices []struct {
		Index   int `json:"index"`
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
		Delta struct {
			Role    string `json:"role,omitempty"`
			Content string `json:"content,omitempty"`
		} `json:"delta,omitempty"`
	} `json:"choices"`
}

type openAIModelsResponse struct {
	Object string `json:"object"`
	Data   []struct {
		ID        string `json:"id"`
		Object    string `json:"object"`
		CreatedAt int64  `json:"created"`
		OwnedBy   string `json:"owned_by"`
	} `json:"data"`
}

func (m *mockServer) handleOpenAICompletion(w http.ResponseWriter, r *http.Request) {
	m.recordRequest(r)
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req openAIChatCompletionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if req.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		chunks := []string{"Hello", " from", " mock", " OpenAI", "!"}
		for _, chunk := range chunks {
			resp := openAIChatCompletionResponse{
				Object:  "chat.completion.chunk",
				Created: time.Now().Unix(),
				Model:   req.Model,
				Choices: []struct {
					Index   int `json:"index"`
					Message struct {
						Role    string `json:"role"`
						Content string `json:"content"`
					} `json:"message"`
					Delta struct {
						Role    string `json:"role,omitempty"`
						Content string `json:"content,omitempty"`
					} `json:"delta,omitempty"`
				}{{
					Delta: struct {
						Role    string `json:"role,omitempty"`
						Content string `json:"content,omitempty"`
					}{Content: chunk},
				}},
			}
			data, _ := json.Marshal(resp)
			fmt.Fprintf(w, "data: %s\n\n", data)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		fmt.Fprintln(w, "data: [DONE]")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return
	}

	resp := openAIChatCompletionResponse{
		ID:      "mock-completion-id",
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   req.Model,
		Choices: []struct {
			Index   int `json:"index"`
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
			Delta struct {
				Role    string `json:"role,omitempty"`
				Content string `json:"content,omitempty"`
			} `json:"delta,omitempty"`
		}{{
			Message: struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			}{
				Role:    "assistant",
				Content: "Hello from mock OpenAI!",
			},
		}},
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func (m *mockServer) handleModels(w http.ResponseWriter, r *http.Request) {
	m.recordRequest(r)
	// Detect Anthropic by the x-api-key header
	if r.Header.Get("x-api-key") != "" {
		m.handleAnthropicModels(w, r)
		return
	}
	// Default to OpenAI
	resp := openAIModelsResponse{
		Object: "list",
		Data: []struct {
			ID        string `json:"id"`
			Object    string `json:"object"`
			CreatedAt int64  `json:"created"`
			OwnedBy   string `json:"owned_by"`
		}{
			{ID: "gpt-4o", Object: "model", CreatedAt: 1700000000, OwnedBy: "openai"},
			{ID: "gpt-4o-mini", Object: "model", CreatedAt: 1700000001, OwnedBy: "openai"},
		},
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// --- Ollama handlers ---

func (m *mockServer) handleOllamaTags(w http.ResponseWriter, r *http.Request) {
	m.recordRequest(r)
	resp := ollamaTagsResponse{
		Models: []struct {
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
		}{
			{
				Name: "llama3.2", Model: "llama3.2", Size: 2000000000,
				Details: struct {
					ParentModel       string   `json:"parent_model"`
					Format            string   `json:"format"`
					Family            string   `json:"family"`
					Families          []string `json:"families"`
					ParameterSize     string   `json:"parameter_size"`
					QuantizationLevel string   `json:"quantization_level"`
				}{ParameterSize: "3B", Family: "llama", QuantizationLevel: "Q4_0"},
			},
		},
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// --- Anthropic handlers ---

type anthropicMessagesRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text,omitempty"`
		} `json:"content"`
	} `json:"messages"`
	MaxTokens int `json:"max_tokens"`
}

func (m *mockServer) handleAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	m.recordRequest(r)
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	resp := map[string]interface{}{
		"id":   "msg_mock_anthropic",
		"type": "message",
		"role": "assistant",
		"content": []map[string]string{
			{"type": "text", "text": "Hello from mock Anthropic!"},
		},
		"model": "claude-3-sonnet",
		"usage": map[string]int{"input_tokens": 10, "output_tokens": 25},
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func (m *mockServer) handleAnthropicModels(w http.ResponseWriter, r *http.Request) {
	m.recordRequest(r)
	resp := map[string]interface{}{
		"data": []map[string]string{
			{"id": "claude-3-opus", "type": "model", "created_at": "2024-01-01T00:00:00Z"},
			{"id": "claude-3-sonnet", "type": "model", "created_at": "2024-02-01T00:00:00Z"},
		},
		"first_id": "claude-3-opus",
		"last_id":  "claude-3-sonnet",
		"has_more": false,
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// --- Google handlers ---

func (m *mockServer) handleGoogleGenerateContent(w http.ResponseWriter, r *http.Request) {
	m.recordRequest(r)
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	resp := map[string]interface{}{
		"candidates": []map[string]interface{}{
			{
				"content": map[string]interface{}{
					"role": "model",
					"parts": []map[string]string{
						{"text": "Hello from mock Google!"},
					},
				},
			},
		},
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func (m *mockServer) handleGoogleModels(w http.ResponseWriter, r *http.Request) {
	m.recordRequest(r)
	resp := map[string]interface{}{
		"models": []map[string]string{
			{"name": "models/gemini-1.5-pro", "version": "001", "displayName": "Gemini 1.5 Pro", "description": "Pro model"},
			{"name": "models/gemini-1.5-flash", "version": "001", "displayName": "Gemini 1.5 Flash", "description": "Flash model"},
		},
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// newMockProviderConfig creates a ProviderConfig that points to the mock server.
// It sets an environment variable for the API key so APIKey() resolves correctly.
func newMockProviderConfig(name string, baseURL string) config.ProviderConfig {
	envVar := "ZOP_MOCK_API_KEY_" + name
	os.Setenv(envVar, "mock-api-key")
	return config.ProviderConfig{
		BaseURL:   baseURL,
		APIKeyEnv: envVar,
	}
}

// newMockProviderConfigWithEngine creates a ProviderConfig with an explicit engine.
func newMockProviderConfigWithEngine(name, engine, baseURL string) config.ProviderConfig {
	cfg := newMockProviderConfig(name, baseURL)
	cfg.Engine = engine
	return cfg
}
