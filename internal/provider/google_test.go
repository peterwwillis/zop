package provider

import (
	"context"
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
	assert.Equal(t, "models/gemini-1.5-pro", models[0].ID)
	assert.Equal(t, "Gemini 1.5 Pro", models[0].Name)
	assert.Equal(t, "models/gemini-1.5-flash", models[1].ID)
	assert.Equal(t, "Gemini 1.5 Flash", models[1].Name)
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
