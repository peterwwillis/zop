package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
)

// captureServer returns an httptest server that records the raw request body
// of each POST and replies with replyBody.
func captureServer(t *testing.T, replyBody string) (*httptest.Server, func() []byte) {
	t.Helper()
	var mu = make(chan struct{}, 1)
	mu <- struct{}{}
	var lastBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		<-mu
		lastBody = body
		mu <- struct{}{}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(replyBody))
	}))
	return srv, func() []byte { return lastBody }
}

// ── Anthropic wire contract ──────────────────────────────────────────────

func TestAnthropicWire_ToolResultsUseUserRole(t *testing.T) {
	const reply = `{"content":[{"type":"text","text":"ok"}]}`
	srv, lastReq := captureServer(t, reply)
	defer srv.Close()

	prov, err := newAnthropic(config.ProviderConfig{BaseURL: srv.URL})
	require.NoError(t, err)

	_, err = prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{
			{Role: "system", Content: "be helpful"},
			{Role: "user", Content: "What time is it?"},
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "tool_1", Name: "get_time", Arguments: `{}`}}},
			{Role: "tool", ToolID: "tool_1", Content: "10:00 AM"},
		},
		Model: config.ModelConfig{ModelID: "claude-3-sonnet", MaxTokens: 100},
	})
	require.NoError(t, err)

	var req struct {
		System   string `json:"system"`
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type      string          `json:"type"`
				Text      string          `json:"text"`
				ID        string          `json:"id,omitempty"`
				Name      string          `json:"name,omitempty"`
				Input     json.RawMessage `json:"input,omitempty"`
				ToolUseID string          `json:"tool_use_id,omitempty"`
				Content   string          `json:"content,omitempty"`
			} `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(lastReq(), &req))

	assert.Equal(t, "be helpful", req.System, "system prompt should be extracted")
	for _, m := range req.Messages {
		assert.Contains(t, []string{"user", "assistant"}, m.Role,
			"Anthropic API rejects roles other than user/assistant; got %q", m.Role)
	}
	// No consecutive duplicate roles (also rejected by the API).
	for i := 1; i < len(req.Messages); i++ {
		assert.NotEqual(t, req.Messages[i-1].Role, req.Messages[i].Role,
			"consecutive messages share role %q", req.Messages[i].Role)
	}
	// The tool result must arrive as a user message containing a tool_result block.
	found := false
	for _, m := range req.Messages {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Content {
			if b.Type == "tool_result" && b.ToolUseID == "tool_1" && b.Content == "10:00 AM" {
				found = true
			}
		}
	}
	assert.True(t, found, "expected tool_result block in a user message; request was %s", lastReq())
}

func TestAnthropicWire_ResponseParsing(t *testing.T) {
	const reply = `{"content":[` +
		`{"type":"text","text":"partial "},` +
		`{"type":"tool_use","id":"tu1","name":"get_time","input":{"tz":"UTC"}}]}`
	srv, _ := captureServer(t, reply)
	defer srv.Close()

	prov, err := newAnthropic(config.ProviderConfig{BaseURL: srv.URL})
	require.NoError(t, err)

	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
		Model:    config.ModelConfig{ModelID: "claude-3-sonnet", MaxTokens: 100},
	})
	require.NoError(t, err)
	assert.Equal(t, "partial ", resp.Content)
	require.Len(t, resp.ToolCalls, 1)
	assert.Equal(t, "tu1", resp.ToolCalls[0].ID)
	assert.Equal(t, "get_time", resp.ToolCalls[0].Name)
	assert.JSONEq(t, `{"tz":"UTC"}`, resp.ToolCalls[0].Arguments)
}

// ── Google wire contract ─────────────────────────────────────────────────

func TestGoogleWire_ToolResponsesUseUserRole(t *testing.T) {
	const reply = `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`
	srv, lastReq := captureServer(t, reply)
	defer srv.Close()

	prov, err := newGoogle(config.ProviderConfig{BaseURL: srv.URL})
	require.NoError(t, err)

	_, err = prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{
			{Role: "system", Content: "be helpful"},
			{Role: "user", Content: "What time is it?"},
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "", Name: "get_time", Arguments: `{}`}}},
			{Role: "tool", ToolID: "get_time", Content: `{"time":"10:00"}`},
		},
		Model: config.ModelConfig{ModelID: "gemini-pro", MaxTokens: 100},
	})
	require.NoError(t, err)

	var req struct {
		SystemInstruction *json.RawMessage `json:"systemInstruction"`
		Contents          []struct {
			Role  string `json:"role"`
			Parts []struct {
				Text             *string          `json:"text,omitempty"`
				FunctionCall     *json.RawMessage `json:"functionCall,omitempty"`
				FunctionResponse *struct {
					Name     string          `json:"name"`
					Response json.RawMessage `json:"response"`
				} `json:"functionResponse,omitempty"`
			} `json:"parts"`
		} `json:"contents"`
	}
	require.NoError(t, json.Unmarshal(lastReq(), &req))

	require.NotNil(t, req.SystemInstruction, "system prompt should map to systemInstruction")
	require.NotEmpty(t, req.Contents)
	for _, c := range req.Contents {
		assert.Contains(t, []string{"user", "model"}, c.Role,
			"Gemini API rejects roles other than user/model; got %q", c.Role)
	}
	found := false
	for _, c := range req.Contents {
		if c.Role != "user" {
			continue
		}
		for _, p := range c.Parts {
			if p.FunctionResponse != nil && p.FunctionResponse.Name == "get_time" {
				assert.JSONEq(t, `{"time":"10:00"}`, string(p.FunctionResponse.Response))
				found = true
			}
		}
	}
	assert.True(t, found, "expected functionResponse part in a user-role content; request was %s", lastReq())
}

func TestGoogleWire_MalformedToolArgsReturnError(t *testing.T) {
	srv, _ := captureServer(t, `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`)
	defer srv.Close()

	prov, err := newGoogle(config.ProviderConfig{BaseURL: srv.URL})
	require.NoError(t, err)

	_, err = prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{
			{Role: "assistant", ToolCalls: []ToolCall{{Name: "t", Arguments: `{invalid`}}},
		},
		Model: config.ModelConfig{ModelID: "gemini-pro"},
	})
	require.Error(t, err, "malformed tool call arguments must surface as an error, not silently drop")
}

// ── OpenAI wire contract ─────────────────────────────────────────────────

func TestOpenAIWire_SyncRequestOmitsStreamFlag(t *testing.T) {
	srv, lastReq := captureServer(t, `{
		"choices":[{"message":{"role":"assistant","content":"hi"}}]
	}`)
	defer srv.Close()

	prov, err := newOpenAICompatible("openai-test", config.ProviderConfig{BaseURL: srv.URL + "/v1"})
	require.NoError(t, err)

	_, err = prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hello"}},
		Model:    config.ModelConfig{ModelID: "gpt-test", MaxTokens: 50},
		Stream:   true, // Stream=true but no StreamFunc must NOT send stream:true
	})
	require.NoError(t, err)

	var raw map[string]interface{}
	require.NoError(t, json.Unmarshal(lastReq(), &raw))
	_, hasStream := raw["stream"]
	assert.False(t, hasStream, "sync completion must not send stream flag; request was %s", lastReq())
	assert.Equal(t, "gpt-test", raw["model"])
}

func TestOpenAIWire_StreamedToolCallsAccumulated(t *testing.T) {
	// SSE stream mixing text deltas with fragmented tool-call deltas,
	// mirroring what OpenAI-compatible backends actually emit.
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"Let me check."}}]}`,
		``,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"get_","arguments":""}}]}}]}`,
		``,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"city\":"}}]}}]}`,
		``,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]}}]}`,
		``,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_2","function":{"name":"second_tool","arguments":"{}"}}]}}]}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]interface{}
		body, _ := io.ReadAll(r.Body)
		require.NoError(t, json.Unmarshal(body, &raw))
		assert.Equal(t, true, raw["stream"], "streaming request should carry stream:true")
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sse)
	}))
	defer srv.Close()

	prov, err := newOpenAICompatible("openai-test", config.ProviderConfig{BaseURL: srv.URL + "/v1"})
	require.NoError(t, err)

	var streamed strings.Builder
	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hello"}},
		Model:    config.ModelConfig{ModelID: "gpt-test"},
		Stream:   true,
		StreamFunc: func(chunk string) {
			streamed.WriteString(chunk)
		},
	})
	require.NoError(t, err)

	assert.Equal(t, "Let me check.", streamed.String(), "streamed text should reach the callback")
	require.Len(t, resp.ToolCalls, 2, "fragmented tool calls must be reassembled; got %+v", resp.ToolCalls)
	assert.Equal(t, "call_1", resp.ToolCalls[0].ID)
	assert.Equal(t, "get_", resp.ToolCalls[0].Name)
	assert.JSONEq(t, `{"city":"Paris"}`, resp.ToolCalls[0].Arguments)
	assert.Equal(t, "call_2", resp.ToolCalls[1].ID)
	assert.Equal(t, "second_tool", resp.ToolCalls[1].Name)
}

// ── Sampling parameters set to zero (ding-5743dac9) ──────────────────────
//
// temperature = 0 (and top_p = 0) is the deterministic setting. Every adapter
// used omitempty wire fields, so a configured 0 was dropped from the request
// and the provider applied its own default of 1.0 instead.

func TestSamplingZeroReachesWire(t *testing.T) {
	engines := []struct {
		name    string
		newProv func(baseURL string) (Provider, error)
		reply   string
		// paramsKey is the object holding the generation parameters; both the
		// OpenAI and Anthropic wire formats put them at the root, Gemini nests
		// them in generationConfig.
		paramsKey string
		topPKey   string
		// topKKey is empty for the engines that have no top-k parameter.
		topKKey string
	}{
		{
			name: "openai",
			newProv: func(u string) (Provider, error) {
				return newOpenAICompatible("openai", config.ProviderConfig{BaseURL: u})
			},
			reply:   `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`,
			topPKey: "top_p",
		},
		{
			name: "anthropic",
			newProv: func(u string) (Provider, error) {
				return newAnthropic(config.ProviderConfig{BaseURL: u})
			},
			reply:   `{"content":[{"type":"text","text":"ok"}]}`,
			topPKey: "top_p",
		},
		{
			name: "google",
			newProv: func(u string) (Provider, error) {
				return newGoogle(config.ProviderConfig{BaseURL: u})
			},
			reply:     `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`,
			paramsKey: "generationConfig",
			topPKey:   "topP",
			topKKey:   "topK",
		},
	}

	for _, e := range engines {
		for _, stream := range []bool{false, true} {
			name := e.name
			if stream {
				name += "/stream"
			}
			t.Run(name, func(t *testing.T) {
				srv, lastReq := captureServer(t, e.reply)
				defer srv.Close()

				prov, err := e.newProv(srv.URL)
				require.NoError(t, err)

				req := CompletionRequest{
					Messages: []Message{{Role: "user", Content: "hi"}},
					Model: config.ModelConfig{
						ModelID:     "test-model",
						MaxTokens:   16,
						Temperature: 0,
						TopP:        0,
					},
				}
				if stream {
					req.Stream = true
					req.StreamFunc = func(string) {}
				}
				_, _ = prov.Complete(context.Background(), req)

				var root map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(lastReq(), &root))

				params := root
				if e.paramsKey != "" {
					require.Contains(t, root, e.paramsKey, "request was %s", lastReq())
					require.NoError(t, json.Unmarshal(root[e.paramsKey], &params))
				}

				for _, key := range []string{"temperature", e.topPKey} {
					require.Contains(t, params, key,
						"%s must send %q even when it is 0; request was %s", e.name, key, lastReq())
					assert.Equal(t, "0", strings.TrimSpace(string(params[key])),
						"%s sent the wrong %q; request was %s", e.name, key, lastReq())
				}
				if e.topKKey != "" {
					require.Contains(t, params, e.topKKey,
						"%s must send %q even when it is 0; request was %s", e.name, e.topKKey, lastReq())
					assert.Equal(t, "0", strings.TrimSpace(string(params[e.topKKey])),
						"%s sent the wrong %q; request was %s", e.name, e.topKKey, lastReq())
				}
			})
		}
	}
}

// top_k follows the same rule as temperature/top_p (ding-712db7d9): 0 is a
// valid setting ("no top-k constraint") and must reach the wire instead of
// being dropped by omitempty. An unconfigured top_k must keep meaning the
// provider default, which config decoding expresses as config.DefaultTopK, so
// both cases produce the same request body.
func TestGoogleTopKZeroReachesWire(t *testing.T) {
	cases := []struct {
		name  string
		model config.ModelConfig
	}{
		{
			name:  "explicit zero",
			model: config.ModelConfig{ModelID: "test-model", MaxTokens: 16, TopK: 0},
		},
		{
			name:  "no top_k configured",
			model: config.DefaultModelConfig("test-model"),
		},
	}
	for _, tc := range cases {
		for _, stream := range []bool{false, true} {
			name := tc.name
			if stream {
				name += "/stream"
			}
			t.Run(name, func(t *testing.T) {
				srv, lastReq := captureServer(t, `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`)
				defer srv.Close()

				prov, err := newGoogle(config.ProviderConfig{BaseURL: srv.URL})
				require.NoError(t, err)

				req := CompletionRequest{
					Messages: []Message{{Role: "user", Content: "hi"}},
					Model:    tc.model,
				}
				if stream {
					req.Stream = true
					req.StreamFunc = func(string) {}
				}
				_, _ = prov.Complete(context.Background(), req)

				var root map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(lastReq(), &root))
				require.Contains(t, root, "generationConfig", "request was %s", lastReq())

				var params map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(root["generationConfig"], &params))

				require.Contains(t, params, "topK",
					"google must send topK even when it is 0; request was %s", lastReq())
				assert.Equal(t, "0", strings.TrimSpace(string(params["topK"])),
					"google sent the wrong topK; request was %s", lastReq())
				assert.Equal(t, config.DefaultTopK, 0,
					"an unconfigured top_k must decode to \"no constraint\"")
			})
		}
	}
}
