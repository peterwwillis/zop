package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnthropicProvider_Name(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newAnthropic(newMockProviderConfig("anthropic", mock.baseURL))
	require.NoError(t, err)
	assert.Equal(t, "anthropic", prov.Name())
}

func TestAnthropicProvider_ListModels(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newAnthropic(newMockProviderConfig("anthropic", mock.baseURL))
	require.NoError(t, err)

	models, err := prov.ListModels(context.Background())
	require.NoError(t, err)
	require.Len(t, models, 2)
	assert.Equal(t, "claude-3-opus", models[0].ID)
	assert.Equal(t, "claude-3-sonnet", models[1].ID)
}

func TestAnthropicProvider_Complete_Simple(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newAnthropic(newMockProviderConfig("anthropic", mock.baseURL))
	require.NoError(t, err)

	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "Hello"}},
		Model:    config.ModelConfig{ModelID: "claude-3-sonnet", MaxTokens: 1024},
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello from mock Anthropic!", resp.Content)
	assert.Empty(t, resp.ToolCalls)
}

func TestAnthropicProvider_Complete_WithSystemMessage(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newAnthropic(newMockProviderConfig("anthropic", mock.baseURL))
	require.NoError(t, err)

	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{
			{Role: "system", Content: "You are a helpful assistant."},
			{Role: "user", Content: "Hello"},
		},
		Model: config.ModelConfig{ModelID: "claude-3-sonnet", MaxTokens: 1024},
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello from mock Anthropic!", resp.Content)
}

func TestAnthropicProvider_Complete_WithTools(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newAnthropic(newMockProviderConfig("anthropic", mock.baseURL))
	require.NoError(t, err)

	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "What time is it?"}},
		Model:    config.ModelConfig{ModelID: "claude-3-sonnet", MaxTokens: 1024},
		Tools: []Tool{{
			Name:        "get_time",
			Description: "Get current time",
			Parameters:  map[string]interface{}{"type": "object"},
		}},
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello from mock Anthropic!", resp.Content)
}

func TestAnthropicProvider_Complete_WithToolCalls(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newAnthropic(newMockProviderConfig("anthropic", mock.baseURL))
	require.NoError(t, err)

	// Send a conversation with a previous tool call
	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{
			{Role: "user", Content: "What time is it?"},
			{Role: "assistant", Content: "", ToolCalls: []ToolCall{{ID: "tool_1", Name: "get_time", Arguments: `{}`}}},
			{Role: "tool", ToolID: "tool_1", Content: "10:00 AM"},
		},
		Model: config.ModelConfig{ModelID: "claude-3-sonnet", MaxTokens: 1024},
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello from mock Anthropic!", resp.Content)
}

func TestAnthropicProvider_Complete_ContextCancellation(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	prov, err := newAnthropic(newMockProviderConfig("anthropic", mock.baseURL))
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = prov.Complete(ctx, CompletionRequest{
		Messages: []Message{{Role: "user", Content: "Hello"}},
		Model:    config.ModelConfig{ModelID: "claude-3-sonnet", MaxTokens: 1024},
	})
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "context") || strings.Contains(err.Error(), "canceled"))
}

func TestAnthropicProvider_DefaultBaseURL(t *testing.T) {
	prov, err := newAnthropic(config.ProviderConfig{APIKeyEnv: "ZOP_MOCK_KEY"})
	require.NoError(t, err)
	assert.Equal(t, "anthropic", prov.Name())
}
