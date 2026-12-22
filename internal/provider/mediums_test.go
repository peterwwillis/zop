package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func anthropicRequestForTest(t *testing.T, baseURL string, req CompletionRequest) (CompletionResponse, string) {
	t.Helper()
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"ok"}]}`))
	}))
	defer srv.Close()
	_ = baseURL
	prov, err := newAnthropic(newMockProviderConfig("anthropic-param-test", srv.URL))
	require.NoError(t, err)
	resp, err := prov.Complete(context.Background(), req)
	require.NoError(t, err)
	return resp, gotBody
}

// M5: temperature/top_p honored; max_tokens defaults instead of 400; system
// messages combined rather than last-one-wins.
func TestAnthropicRequestParams(t *testing.T) {
	req := CompletionRequest{
		Model: config.ModelConfig{
			ModelID:     "claude-3",
			Temperature: 0.7,
			TopP:        0.9,
			MaxTokens:   123,
		},
		Messages: []Message{
			{Role: "system", Content: "first"},
			{Role: "system", Content: "second"},
			{Role: "user", Content: "hi"},
		},
	}
	_, body := anthropicRequestForTest(t, "", req)

	var sent struct {
		MaxTokens   int     `json:"max_tokens"`
		Temperature float32 `json:"temperature"`
		TopP        float32 `json:"top_p"`
		System      string  `json:"system"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &sent))
	assert.Equal(t, 123, sent.MaxTokens)
	assert.InDelta(t, 0.7, sent.Temperature, 0.001)
	assert.InDelta(t, 0.9, sent.TopP, 0.001)
	assert.Equal(t, "first\n\nsecond", sent.System)
}

func TestAnthropicDefaultMaxTokens(t *testing.T) {
	req := CompletionRequest{
		Model:    config.ModelConfig{ModelID: "claude-3", MaxTokens: 0},
		Messages: []Message{{Role: "user", Content: "hi"}},
	}
	_, body := anthropicRequestForTest(t, "", req)
	assert.Contains(t, body, `"max_tokens":4096`, "unset max_tokens must default, not serialize as 0")
}

// M5: HTTP status codes are surfaced instead of producing unmarshal errors.
func TestAnthropicStatusError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<html>proxy exploded</html>"))
	}))
	defer srv.Close()

	prov, err := newAnthropic(newMockProviderConfig("anthropic-status-test", srv.URL))
	require.NoError(t, err)

	_, err = prov.Complete(context.Background(), CompletionRequest{
		Model:    config.ModelConfig{ModelID: "claude-3"},
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status 502")
	assert.NotContains(t, err.Error(), "unmarshal")

	_, err = prov.ListModels(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status 502")
}

// M5: streaming via the Messages API SSE protocol.
func TestAnthropicStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("event: message_start\ndata: {}\n\n"))
		w.Write([]byte("event: content_block_start\ndata: {\"index\":0,\"content_block\":{\"type\":\"text\"}}\n\n"))
		w.Write([]byte("event: content_block_delta\ndata: {\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hel\"}}\n\n"))
		w.Write([]byte("event: content_block_delta\ndata: {\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"lo\"}}\n\n"))
		w.Write([]byte("event: content_block_stop\ndata: {\"index\":0}\n\n"))
		w.Write([]byte("event: content_block_start\ndata: {\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"get_weather\"}}\n\n"))
		w.Write([]byte("event: content_block_delta\ndata: {\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"city\\\":\\\"Par\"}}\n\n"))
		w.Write([]byte("event: content_block_delta\ndata: {\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"is\\\"}\"}}\n\n"))
		w.Write([]byte("event: message_stop\ndata: {}\n\n"))
	}))
	defer srv.Close()

	prov, err := newAnthropic(newMockProviderConfig("anthropic-stream-test", srv.URL))
	require.NoError(t, err)

	var chunks []string
	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Model:      config.ModelConfig{ModelID: "claude-3"},
		Messages:   []Message{{Role: "user", Content: "hi"}},
		Stream:     true,
		StreamFunc: func(chunk string) { chunks = append(chunks, chunk) },
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello", resp.Content)
	assert.Equal(t, []string{"Hel", "lo"}, chunks)
	require.Len(t, resp.ToolCalls, 1)
	assert.Equal(t, "toolu_1", resp.ToolCalls[0].ID)
	assert.Equal(t, "get_weather", resp.ToolCalls[0].Name)
	assert.JSONEq(t, `{"city":"Paris"}`, resp.ToolCalls[0].Arguments)
}

// M6: only the first candidate contributes to the response.
func TestGoogleFirstCandidateOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[
			{"content":{"parts":[{"text":"primary"}]}},
			{"content":{"parts":[{"text":"DUPLICATE"}]}}
		]}`))
	}))
	defer srv.Close()

	prov, err := newGoogle(newMockProviderConfig("google-cand-test", srv.URL))
	require.NoError(t, err)

	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Model:    config.ModelConfig{ModelID: "gemini-pro"},
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	require.NoError(t, err)
	assert.Equal(t, "primary", resp.Content)
	assert.NotContains(t, resp.Content, "DUPLICATE")
}

// M6: HTTP status codes are surfaced.
func TestGoogleStatusError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("backend down"))
	}))
	defer srv.Close()

	prov, err := newGoogle(newMockProviderConfig("google-status-test", srv.URL))
	require.NoError(t, err)

	_, err = prov.Complete(context.Background(), CompletionRequest{
		Model:    config.ModelConfig{ModelID: "gemini-pro"},
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status 503")

	_, err = prov.ListModels(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status 503")
}

// M6: streaming via streamGenerateContent?alt=sse.
func TestGoogleStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Contains(t, r.URL.Path, ":streamGenerateContent")
		assert.Equal(t, "sse", r.URL.Query().Get("alt"))
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"He\"}]}}]}\n\n"))
		w.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"y\"},{\"functionCall\":{\"name\":\"f\",\"args\":{\"a\":1}}}]}}]}\n\n"))
	}))
	defer srv.Close()

	prov, err := newGoogle(newMockProviderConfig("google-stream-test", srv.URL))
	require.NoError(t, err)

	var chunks []string
	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Model:      config.ModelConfig{ModelID: "gemini-pro"},
		Messages:   []Message{{Role: "user", Content: "hi"}},
		Stream:     true,
		StreamFunc: func(chunk string) { chunks = append(chunks, chunk) },
	})
	require.NoError(t, err)
	assert.Equal(t, "Hey", resp.Content)
	assert.Equal(t, []string{"He", "y"}, chunks)
	require.Len(t, resp.ToolCalls, 1)
	assert.Equal(t, "f", resp.ToolCalls[0].Name)
}

// M7: Ollama detection covers ports/hostnames beyond localhost.
func TestLooksLikeOllama(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
		want    bool
	}{
		{"ollama", "", true},
		{"localhost port", "http://localhost:11434", true},
		{"loopback IP port", "http://127.0.0.1:11434", true},
		{"docker host", "http://host.docker.internal:11434", true},
		{"lan host", "http://192.168.1.10:11434", true},
		{"ollama hostname", "http://ollama.internal:8080/v1", true},
		{"uppercase URL", "http://OLLAMA:11434", true},
		{"openai", "https://api.openai.com/v1", false},
		{"other local", "http://localhost:8080", false},
		{"empty everything", "", false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, looksLikeOllama(tc.name, tc.baseURL),
			"name=%q baseURL=%q", tc.name, tc.baseURL)
	}
}

// M8: Validate catches broken cross-references and empty model IDs.
func TestConfigValidate(t *testing.T) {
	cfg := &config.Config{
		Agents: map[string]config.AgentConfig{
			"default": {Provider: "missing-provider", Model: "gpt-4o"},
		},
		Providers: map[string]config.ProviderConfig{
			"openai": {Engine: "openai"},
		},
		Models: map[string]config.ModelConfig{
			"empty-model": {},
		},
	}
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `agent "default" references undefined provider "missing-provider"`)
	assert.Contains(t, err.Error(), `model "empty-model" has empty model_id`)

	ok := &config.Config{
		Agents: map[string]config.AgentConfig{
			"default": {Provider: "openai", Model: "literal-model-name"},
		},
		Providers: map[string]config.ProviderConfig{"openai": {}},
	}
	assert.NoError(t, ok.Validate())
}

// M5/M6 regression guard: a proxy-style HTML error page must surface as an
// HTTP status error, not a confusing unmarshal failure.
func TestHTMLProxyErrorSurfacesAsStatus(t *testing.T) {
	for _, tc := range []string{"<html>502</html>", strings.Repeat("x", 100)} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(tc))
		}))
		prov, err := newOpenAICompatible("openai", newMockProviderConfig("proxy-test", srv.URL))
		if err != nil {
			t.Fatal(err)
		}
		_, err = prov.Complete(context.Background(), CompletionRequest{})
		if err == nil || !strings.Contains(err.Error(), "502") {
			t.Errorf("expected status error for body %q, got %v", tc, err)
		}
		srv.Close()
	}
}
