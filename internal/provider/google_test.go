package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGoogleProvider_Name(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newGoogle(newMockProviderConfig("google", mock.baseURL))
	require.NoError(t, err)
	assert.Equal(t, "google", prov.Name())
}

func TestGoogleProvider_ListModels(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newGoogle(newMockProviderConfig("google", mock.baseURL))
	require.NoError(t, err)

	models, err := prov.ListModels(context.Background())
	require.NoError(t, err)
	require.Len(t, models, 2)
	assert.Equal(t, "gemini-1.5-pro", models[0].ID)
	assert.Equal(t, "Gemini 1.5 Pro", models[0].Name)
	assert.Equal(t, "gemini-1.5-flash", models[1].ID)
	assert.Equal(t, "Gemini 1.5 Flash", models[1].Name)
}

// TestGoogleProvider_ListModelsStripsModelsPrefix is the regression test for
// the models/ prefix bug: IDs from ListModels are used verbatim in request
// URLs, so a "models/" prefix produced models/models/... (404) and anchored
// glob matching never matched the entry.
func TestGoogleProvider_ListModelsStripsModelsPrefix(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[
			{"name":"models/gemini-2.5-flash","displayName":"Gemini 2.5 Flash"},
			{"name":"gemini-2.5-pro","displayName":"Gemini 2.5 Pro"}
		]}`))
	}))
	defer srv.Close()

	prov, err := newGoogle(newMockProviderConfig("google-prefix-test", srv.URL))
	require.NoError(t, err)

	models, err := prov.ListModels(context.Background())
	require.NoError(t, err)
	require.Len(t, models, 2)
	for _, m := range models {
		assert.NotContains(t, m.ID, "models/", "model ID must be usable in a request URL: %q", m.ID)
	}
	assert.Equal(t, "gemini-2.5-flash", models[0].ID)
	assert.Equal(t, "gemini-2.5-pro", models[1].ID, "an ID without the prefix must be left alone")
}

func TestGoogleProvider_Complete_Simple(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newGoogle(newMockProviderConfig("google", mock.baseURL))
	require.NoError(t, err)

	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "Hello"}},
		Model:    config.ModelConfig{ModelID: "gemini-1.5-pro"},
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello from mock Google!", resp.Content)
	assert.Empty(t, resp.ToolCalls)
}

func TestGoogleProvider_Complete_WithSystemMessage(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newGoogle(newMockProviderConfig("google", mock.baseURL))
	require.NoError(t, err)

	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{
			{Role: "system", Content: "You are a helpful assistant."},
			{Role: "user", Content: "Hello"},
		},
		Model: config.ModelConfig{ModelID: "gemini-1.5-pro"},
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello from mock Google!", resp.Content)
}

func TestGoogleProvider_Complete_WithTools(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newGoogle(newMockProviderConfig("google", mock.baseURL))
	require.NoError(t, err)

	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "What time is it?"}},
		Model:    config.ModelConfig{ModelID: "gemini-1.5-pro"},
		Tools: []Tool{{
			Name:        "get_time",
			Description: "Get current time",
			Parameters:  map[string]interface{}{"type": "object"},
		}},
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello from mock Google!", resp.Content)
}

func TestGoogleProvider_Complete_WithToolCalls(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newGoogle(newMockProviderConfig("google", mock.baseURL))
	require.NoError(t, err)

	// Send a conversation with a previous tool call
	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{
			{Role: "user", Content: "What time is it?"},
			{Role: "assistant", Content: "", ToolCalls: []ToolCall{{ID: "get_time", Name: "get_time", Arguments: `{}`}}},
			{Role: "tool", ToolID: "get_time", Content: `{"time":"10:00 AM"}`},
		},
		Model: config.ModelConfig{ModelID: "gemini-1.5-pro"},
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello from mock Google!", resp.Content)
}

// TestGoogleProvider_Complete_KeepsAllSystemMessages is the regression test for
// system messages being dropped (only the last one survived). The CLI and web
// stack several system messages, so all of them must reach systemInstruction.
func TestGoogleProvider_Complete_KeepsAllSystemMessages(t *testing.T) {
	srv, lastReq := captureServer(t, `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`)
	defer srv.Close()

	prov, err := newGoogle(config.ProviderConfig{BaseURL: srv.URL})
	require.NoError(t, err)

	_, err = prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{
			{Role: "system", Content: "You are zop, the user's assistant."},
			{Role: "system", Content: "Project rules: always run tests in Docker."},
			{Role: "system", Content: "Tools available: shell, web."},
			{Role: "user", Content: "Hello"},
		},
		Model: config.ModelConfig{ModelID: "gemini-1.5-pro"},
	})
	require.NoError(t, err)

	var body struct {
		SystemInstruction *struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"systemInstruction"`
	}
	require.NoError(t, json.Unmarshal(lastReq(), &body))
	require.NotNil(t, body.SystemInstruction, "systemInstruction missing; request was %s", lastReq())

	var joined strings.Builder
	for _, p := range body.SystemInstruction.Parts {
		joined.WriteString(p.Text)
	}
	text := joined.String()
	assert.Contains(t, text, "You are zop", "first system message was dropped")
	assert.Contains(t, text, "Project rules", "second system message was dropped")
	assert.Contains(t, text, "Tools available", "third system message was dropped")
}

// TestGoogleProvider_Complete_PlainStringToolResult covers tool results that are
// not JSON objects: the engine returns plain text for tool errors ("Error: tool
// ... not found") and MCP tools return plain text. Gemini requires an object, so
// the adapter wraps the text instead of aborting the round.
func TestGoogleProvider_Complete_PlainStringToolResult(t *testing.T) {
	srv, lastReq := captureServer(t, `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`)
	defer srv.Close()

	prov, err := newGoogle(config.ProviderConfig{BaseURL: srv.URL})
	require.NoError(t, err)

	tests := []struct {
		name    string
		content string
		want    map[string]interface{}
	}{
		{
			name:    "error text",
			content: `Error: tool "nope" not found`,
			want:    map[string]interface{}{"result": `Error: tool "nope" not found`},
		},
		{
			name:    "mcp plain text",
			content: "line one\nline two",
			want:    map[string]interface{}{"result": "line one\nline two"},
		},
		{
			name:    "json scalar",
			content: `"just a string"`,
			want:    map[string]interface{}{"result": `"just a string"`},
		},
		{
			name:    "empty",
			content: "",
			want:    map[string]interface{}{},
		},
		{
			name:    "json object passes through",
			content: `{"time":"10:00"}`,
			want:    map[string]interface{}{"time": "10:00"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := prov.Complete(context.Background(), CompletionRequest{
				Messages: []Message{
					{Role: "user", Content: "read a file"},
					{Role: "assistant", ToolCalls: []ToolCall{{ID: "read_file", Name: "read_file", Arguments: `{}`}}},
					{Role: "tool", ToolID: "read_file", Content: tc.content},
				},
				Model: config.ModelConfig{ModelID: "gemini-1.5-pro"},
			})
			require.NoError(t, err, "a non-object tool result must not fail the round")
			assert.Equal(t, "ok", resp.Content)

			var body struct {
				Contents []struct {
					Parts []struct {
						FunctionResponse *struct {
							Name     string                 `json:"name"`
							Response map[string]interface{} `json:"response"`
						} `json:"functionResponse"`
					} `json:"parts"`
				} `json:"contents"`
			}
			require.NoError(t, json.Unmarshal(lastReq(), &body))

			var got map[string]interface{}
			for _, c := range body.Contents {
				for _, p := range c.Parts {
					if p.FunctionResponse != nil && p.FunctionResponse.Name == "read_file" {
						got = p.FunctionResponse.Response
					}
				}
			}
			require.NotNil(t, got, "functionResponse missing; request was %s", lastReq())
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGoogleProvider_Complete_ContextCancellation(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newGoogle(newMockProviderConfig("google", mock.baseURL))
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = prov.Complete(ctx, CompletionRequest{
		Messages: []Message{{Role: "user", Content: "Hello"}},
		Model:    config.ModelConfig{ModelID: "gemini-1.5-pro"},
	})
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "context") || strings.Contains(err.Error(), "canceled"))
}

func TestGoogleProvider_DefaultBaseURL(t *testing.T) {
	prov, err := newGoogle(config.ProviderConfig{APIKeyEnv: "ZOP_MOCK_KEY"})
	require.NoError(t, err)
	assert.Equal(t, "google", prov.Name())
}

// TestGoogleAPIKeyInHeader verifies the API key is sent via the
// x-goog-api-key header and never appears in the request URL (M4).
func TestGoogleAPIKeyInHeader(t *testing.T) {
	var gotPath string
	var gotKeyHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKeyHeader = r.Header.Get("x-goog-api-key")
		if strings.Contains(r.URL.RawQuery, "mock-api-key") {
			t.Errorf("API key leaked into query string: %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1beta/models" {
			_, _ = w.Write([]byte(`{"models":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"hi"}]}}]}`))
	}))
	defer srv.Close()

	prov, err := newGoogle(newMockProviderConfig("google-header-test", srv.URL))
	require.NoError(t, err)

	_, err = prov.ListModels(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "/v1beta/models", gotPath)
	assert.Equal(t, "mock-api-key", gotKeyHeader)

	_, err = prov.Complete(context.Background(), CompletionRequest{
		Model: config.ModelConfig{ModelID: "gemini-pro"},
		Messages: []Message{
			{Role: "user", Content: "hello"},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "/v1beta/models/gemini-pro:generateContent", gotPath)
	assert.Equal(t, "mock-api-key", gotKeyHeader)
}
