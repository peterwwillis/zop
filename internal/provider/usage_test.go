package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
)

// OpenAI reports prompt/completion tokens in sync replies.
func TestOpenAIUsageSync(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"choices":[{"message":{"content":"hi"}}],
			"usage":{"prompt_tokens":11,"completion_tokens":7}
		}`))
	}))
	defer srv.Close()

	p, err := newOpenAICompatible("openai", config.ProviderConfig{BaseURL: srv.URL})
	require.NoError(t, err)
	resp, err := p.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
		Model:    config.ModelConfig{ModelID: "gpt-4o"},
	})
	require.NoError(t, err)
	assert.Equal(t, Usage{InputTokens: 11, OutputTokens: 7}, resp.Usage)
}

// OpenAI streaming asks for usage (stream_options.include_usage) and reads the
// usage-only final chunk that carries no choices.
func TestOpenAIUsageStream(t *testing.T) {
	var sawStreamOptions bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		so, _ := body["stream_options"].(map[string]interface{})
		sawStreamOptions = so != nil && so["include_usage"] == true
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	p, err := newOpenAICompatible("openai", config.ProviderConfig{BaseURL: srv.URL})
	require.NoError(t, err)
	resp, err := p.Complete(context.Background(), CompletionRequest{
		Messages:   []Message{{Role: "user", Content: "hi"}},
		Model:      config.ModelConfig{ModelID: "gpt-4o"},
		Stream:     true,
		StreamFunc: func(string) {},
	})
	require.NoError(t, err)
	assert.True(t, sawStreamOptions, "stream_options.include_usage must be sent")
	assert.Equal(t, Usage{InputTokens: 4, OutputTokens: 2}, resp.Usage)
}

// Anthropic reports usage in the reply and across message_start/message_delta
// stream events.
func TestAnthropicUsage(t *testing.T) {
	syncSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":9,"output_tokens":3}}`))
	}))
	defer syncSrv.Close()

	streamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: message_start\ndata: {\"message\":{\"usage\":{\"input_tokens\":8,\"output_tokens\":1}}}\n\n"))
		_, _ = w.Write([]byte("event: content_block_start\ndata: {\"index\":0,\"content_block\":{\"type\":\"text\"}}\n\n"))
		_, _ = w.Write([]byte("event: content_block_delta\ndata: {\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n"))
		_, _ = w.Write([]byte("event: message_delta\ndata: {\"usage\":{\"output_tokens\":5}}\n\n"))
	}))
	defer streamSrv.Close()

	req := CompletionRequest{Messages: []Message{{Role: "user", Content: "hi"}}, Model: config.ModelConfig{ModelID: "claude"}}

	syncP, err := newAnthropic(config.ProviderConfig{BaseURL: syncSrv.URL})
	require.NoError(t, err)
	resp, err := syncP.Complete(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, Usage{InputTokens: 9, OutputTokens: 3}, resp.Usage)

	streamReq := req
	streamReq.Stream = true
	streamReq.StreamFunc = func(string) {}
	streamP, err := newAnthropic(config.ProviderConfig{BaseURL: streamSrv.URL})
	require.NoError(t, err)
	resp, err = streamP.Complete(context.Background(), streamReq)
	require.NoError(t, err)
	assert.Equal(t, Usage{InputTokens: 8, OutputTokens: 5}, resp.Usage)
}

// Google reports promptTokenCount/candidatesTokenCount, in sync and streams.
func TestGoogleUsage(t *testing.T) {
	syncSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":6}}`))
	}))
	defer syncSrv.Close()

	streamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}],\"usageMetadata\":{\"promptTokenCount\":12,\"candidatesTokenCount\":2}}\n\n"))
		_, _ = w.Write([]byte("data: {\"usageMetadata\":{\"promptTokenCount\":12,\"candidatesTokenCount\":6}}\n\n"))
	}))
	defer streamSrv.Close()

	req := CompletionRequest{Messages: []Message{{Role: "user", Content: "hi"}}, Model: config.ModelConfig{ModelID: "gemini-pro"}}

	syncP, err := newGoogle(config.ProviderConfig{BaseURL: syncSrv.URL})
	require.NoError(t, err)
	resp, err := syncP.Complete(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, Usage{InputTokens: 12, OutputTokens: 6}, resp.Usage)

	streamReq := req
	streamReq.Stream = true
	streamReq.StreamFunc = func(string) {}
	streamP, err := newGoogle(config.ProviderConfig{BaseURL: streamSrv.URL})
	require.NoError(t, err)
	resp, err = streamP.Complete(context.Background(), streamReq)
	require.NoError(t, err)
	assert.Equal(t, Usage{InputTokens: 12, OutputTokens: 6}, resp.Usage)
}

// Usage.IsZero and Add behave as the callers expect.
func TestUsageHelpers(t *testing.T) {
	assert.True(t, Usage{}.IsZero())
	assert.False(t, Usage{InputTokens: 1}.IsZero())
	sum := Usage{InputTokens: 2, OutputTokens: 3}.Add(Usage{InputTokens: 4, OutputTokens: 5})
	assert.Equal(t, Usage{InputTokens: 6, OutputTokens: 8}, sum)
}
