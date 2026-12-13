package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenAIProvider_Name(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newOpenAICompatible("openai", newMockProviderConfig("openai", mock.baseURL))
	require.NoError(t, err)
	assert.Equal(t, "openai", prov.Name())
}

func TestOpenAIProvider_ListModels(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newOpenAICompatible("openai", newMockProviderConfig("openai", mock.baseURL))
	require.NoError(t, err)

	models, err := prov.ListModels(context.Background())
	require.NoError(t, err)
	require.Len(t, models, 2)
	assert.Equal(t, "gpt-4o", models[0].ID)
	assert.Equal(t, "gpt-4o-mini", models[1].ID)
}

func TestOpenAIProvider_ListModels_Ollama(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newOpenAICompatible("ollama", newMockProviderConfig("ollama", mock.baseURL))
	require.NoError(t, err)

	models, err := prov.ListModels(context.Background())
	require.NoError(t, err)
	require.Len(t, models, 1)
	assert.Equal(t, "llama3.2", models[0].ID)
	assert.Contains(t, models[0].Description, "3B")
}

func TestOpenAIProvider_ListModels_Ollama_Localhost(t *testing.T) {
	// Test that provider creation with localhost:11434 triggers Ollama path detection
	cfg := newMockProviderConfig("ollama", "http://localhost:11434")
	prov, err := newOpenAICompatible("ollama", cfg)
	require.NoError(t, err)
	assert.Equal(t, "ollama", prov.Name())
}

func TestOpenAIProvider_Complete_Sync(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newOpenAICompatible("openai", newMockProviderConfig("openai", mock.baseURL))
	require.NoError(t, err)

	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "Hello"}},
		Model:    config.ModelConfig{ModelID: "gpt-4o"},
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello from mock OpenAI!", resp.Content)
	assert.Empty(t, resp.ToolCalls)
}

func TestOpenAIProvider_Complete_Streaming(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newOpenAICompatible("openai", newMockProviderConfig("openai", mock.baseURL))
	require.NoError(t, err)

	var chunks []string
	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages:   []Message{{Role: "user", Content: "Hello"}},
		Model:      config.ModelConfig{ModelID: "gpt-4o"},
		Stream:     true,
		StreamFunc: func(chunk string) { chunks = append(chunks, chunk) },
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello from mock OpenAI!", resp.Content)
	assert.Equal(t, []string{"Hello", " from", " mock", " OpenAI", "!"}, chunks)
}

func TestOpenAIProvider_Complete_WithTools(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newOpenAICompatible("openai", newMockProviderConfig("openai", mock.baseURL))
	require.NoError(t, err)

	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "What time is it?"}},
		Model:    config.ModelConfig{ModelID: "gpt-4o"},
		Tools: []Tool{{
			Name:        "get_time",
			Description: "Get current time",
			Parameters:  map[string]interface{}{"type": "object"},
		}},
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello from mock OpenAI!", resp.Content)
}

func TestOpenAIProvider_Complete_ToolCallRequest(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newOpenAICompatible("openai", newMockProviderConfig("openai", mock.baseURL))
	require.NoError(t, err)

	// Send a complete conversation with tool exchange
	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{
			{Role: "user", Content: "What time is it?"},
			{Role: "assistant", Content: "", ToolCalls: []ToolCall{{ID: "call_1", Name: "get_time", Arguments: `{}`}}},
			{Role: "tool", ToolID: "call_1", Content: "10:00 AM"},
		},
		Model: config.ModelConfig{ModelID: "gpt-4o"},
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello from mock OpenAI!", resp.Content)
}

func TestOpenAIProvider_Complete_ContextCancellation(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newOpenAICompatible("openai", newMockProviderConfig("openai", mock.baseURL))
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = prov.Complete(ctx, CompletionRequest{
		Messages: []Message{{Role: "user", Content: "Hello"}},
		Model:    config.ModelConfig{ModelID: "gpt-4o"},
	})
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "context") || strings.Contains(err.Error(), "canceled"))
}

// A stream that dies after delivering text must hand back what the user
// already saw, wrapped in a PartialError, so a stopped turn keeps its partial
// reply instead of discarding it.
func TestOpenAIProvider_Complete_StreamingPartialOnFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		for _, chunk := range []string{"Half", " an"} {
			payload := map[string]interface{}{
				"id":     "chunk-1",
				"object": "chat.completion.chunk",
				"choices": []map[string]interface{}{{
					"index": 0,
					"delta": map[string]string{"content": chunk},
				}},
			}
			data, err := json.Marshal(payload)
			if err != nil {
				return
			}
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
		// Hold the stream open (no [DONE]) until the client aborts.
		<-r.Context().Done()
	}))
	defer srv.Close()

	prov, err := newOpenAICompatible("openai", newMockProviderConfig("openai", srv.URL))
	require.NoError(t, err)

	var chunks []string
	resp, err := prov.Complete(ctx, CompletionRequest{
		Messages: []Message{{Role: "user", Content: "Hello"}},
		Model:    config.ModelConfig{ModelID: "gpt-4o"},
		Stream:   true,
		StreamFunc: func(chunk string) {
			chunks = append(chunks, chunk)
			if len(chunks) == 2 {
				cancel()
			}
		},
	})

	require.Error(t, err)
	var partial *PartialError
	require.True(t, errors.As(err, &partial), "want PartialError, got %v", err)
	assert.Equal(t, "Half an", partial.Content)
	assert.Equal(t, []string{"Half", " an"}, chunks)
	assert.Equal(t, "Half an", resp.Content)
	assert.ErrorIs(t, err, context.Canceled)
}
