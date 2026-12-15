package provider

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
)

// TestUsesMaxCompletionTokens pins the family heuristic: the o-series and
// gpt-5 families require max_completion_tokens, classic chat models and local
// OpenAI-compatible servers keep the legacy max_tokens field.
func TestUsesMaxCompletionTokens(t *testing.T) {
	yes := []string{"o1", "o1-mini", "o3", "o3-pro", "o4-mini", "gpt-5", "gpt-5-mini", "GPT-5-Turbo", "O3"}
	for _, id := range yes {
		assert.True(t, usesMaxCompletionTokens(id), "%s must use max_completion_tokens", id)
	}
	no := []string{"gpt-4o", "gpt-4.1-mini", "olmo", "o", "openrouter/gpt-4o", "mistral-small", "sol-o1"}
	for _, id := range no {
		assert.False(t, usesMaxCompletionTokens(id), "%s must keep max_tokens", id)
	}
}

// TestBuildChatRequestMaxTokensShape verifies the request carries exactly one
// of the two fields per model family.
func TestBuildChatRequestMaxTokensShape(t *testing.T) {
	classic := buildChatRequest(CompletionRequest{Model: config.ModelConfig{ModelID: "gpt-4o", MaxTokens: 512}})
	require.Equal(t, 512, classic.MaxTokens)
	require.Zero(t, classic.MaxCompletionTokens)

	reasoning := buildChatRequest(CompletionRequest{Model: config.ModelConfig{ModelID: "o4-mini", MaxTokens: 512}})
	require.Zero(t, reasoning.MaxTokens)
	require.Equal(t, 512, reasoning.MaxCompletionTokens)

	// No configured limit: neither field appears.
	none := buildChatRequest(CompletionRequest{Model: config.ModelConfig{ModelID: "gpt-4o"}})
	require.Zero(t, none.MaxTokens)
	require.Zero(t, none.MaxCompletionTokens)

	// And the wire JSON of the reasoning shape carries the new key only.
	data, err := json.Marshal(reasoning)
	require.NoError(t, err)
	assert.NotContains(t, string(data), `"max_tokens"`)
	assert.Contains(t, string(data), `"max_completion_tokens":512`)
}
