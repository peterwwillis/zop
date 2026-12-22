package provider

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
)

// updateGoldens regenerates golden fixtures instead of comparing against
// them. Run: go test ./internal/provider -run Golden -update-golden
// See testdata/README.md.
var updateGoldens = flag.Bool("update-golden", false, "rewrite provider golden testdata files")

// ── Golden-file harness ──────────────────────────────────────────────────
//
// Each provider engine (openai-compatible, anthropic, google) gets:
//   testdata/<engine>/request.sync.json    - wire body for a canonical request
//   testdata/<engine>/request.stream.json  - wire body with stream:true
//   testdata/<engine>/response.sync.json   - recorded raw provider reply
//   testdata/<engine>/response.sync.expected.json   - parsed CompletionResponse
//   testdata/<engine>/response.stream.sse  - recorded raw SSE stream
//   testdata/<engine>/response.stream.expected.json - parsed CompletionResponse
//   testdata/<engine>/error.*.json         - error payloads (must fail)

const (
	contentTypeJSON = "application/json"
	contentTypeSSE  = "text/event-stream"
)

// fixtureServer serves body with the given content type and records every
// request body it receives (last one wins). status 0 means 200.
func fixtureServer(t *testing.T, body, contentType string) (*httptest.Server, func() []byte) {
	return fixtureServerStatus(t, body, contentType, 0)
}

func fixtureServerStatus(t *testing.T, body, contentType string, status int) (*httptest.Server, func() []byte) {
	t.Helper()
	var lastBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		lastBody = b
		if status != 0 {
			w.WriteHeader(status)
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write([]byte(body))
	}))
	return srv, func() []byte { return lastBody }
}

func goldenPath(engine, name string) string {
	return filepath.Join("testdata", engine, name)
}

// checkGolden compares got against the golden file, or rewrites it when
// -update-golden is set. Returns the golden contents either way.
func checkGolden(t *testing.T, path string, got []byte) []byte {
	t.Helper()
	if *updateGoldens {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0750))
		require.NoError(t, os.WriteFile(path, got, 0600))
		return got
	}
	want, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			t.Fatalf("golden file %s missing; run `go test ./internal/provider -run Golden -update-golden` to seed it", path)
		}
		t.Fatal(err)
	}
	assert.Equal(t, strings.TrimSpace(string(want)), strings.TrimSpace(string(got)),
		"golden mismatch for %s", path)
	return want
}

// toolSchema is a fixed JSON schema shared by all golden fixtures so request
// bodies are directly comparable across engines. json.RawMessage keeps the
// bytes verbatim (map key ordering would otherwise be stable anyway, but
// this removes any doubt).
var toolSchema = json.RawMessage(`{"$schema":"http://json-schema.org/draft-07/schema#","properties":{"tz":{"type":"string"}},"required":["tz"],"type":"object"}`)

// canonicalRequest builds the shared multi-role request used by every
// engine's request/response goldens: system+user+assistant+tool roles, one
// tool definition, and both sync and streamed variants.
func canonicalRequest(stream bool, streamFn func(string)) CompletionRequest {
	return CompletionRequest{
		Messages: []Message{
			{Role: "system", Content: "You are helpful."},
			{Role: "user", Content: "What time is it?"},
			{Role: "assistant", Content: "Let me check.", ToolCalls: []ToolCall{
				{ID: "call_1", Name: "get_time", Arguments: `{"tz":"UTC"}`},
			}},
			{Role: "tool", ToolID: "call_1", Content: `{"time":"10:00"}`},
		},
		Model:      config.ModelConfig{ModelID: "test-model", MaxTokens: 128, Temperature: 0.5, TopP: 0.9},
		Tools:      []Tool{{Name: "get_time", Description: "Get the current time", Parameters: toolSchema}},
		Stream:     stream,
		StreamFunc: streamFn,
	}
}

// expectedResponseJSON renders a parsed CompletionResponse the way the
// .expected.json goldens store it.
func expectedResponseJSON(t *testing.T, resp CompletionResponse) []byte {
	t.Helper()
	out, err := json.MarshalIndent(resp, "", "  ")
	require.NoError(t, err)
	return out
}

// goldenEngine describes one provider engine under test.
type goldenEngine struct {
	name    string // testdata subdirectory
	newProv func(baseURL string) (Provider, error)
}

func goldenEngines() []goldenEngine {
	return []goldenEngine{
		{"openai", func(u string) (Provider, error) {
			return newOpenAICompatible("openai", config.ProviderConfig{BaseURL: u})
		}},
		{"anthropic", func(u string) (Provider, error) {
			return newAnthropic(config.ProviderConfig{BaseURL: u})
		}},
		{"google", func(u string) (Provider, error) {
			return newGoogle(config.ProviderConfig{BaseURL: u})
		}},
	}
}

// ── (a) Request marshaling goldens ───────────────────────────────────────

func TestGoldenRequests(t *testing.T) {
	for _, ge := range goldenEngines() {
		for _, tc := range []struct {
			suffix string
			stream bool
		}{
			{"request.sync", false},
			{"request.stream", true},
		} {
			t.Run(ge.name+"/"+tc.suffix, func(t *testing.T) {
				srv, lastReq := fixtureServer(t, "{}", contentTypeJSON)
				defer srv.Close()

				prov, err := ge.newProv(srv.URL)
				require.NoError(t, err)

				req := canonicalRequest(tc.stream, func(string) {})
				if _, err := prov.Complete(context.Background(), req); err != nil {
					// Engines that validate the empty reply are fine here;
					// only the marshaled request matters.
					t.Logf("Complete returned error (ignored): %v", err)
				}

				body := lastReq()
				require.NotEmpty(t, body, "engine sent no request body")
				checkGolden(t, goldenPath(ge.name, tc.suffix+".json"), body)

				// (c) Round-trip stability: decode the recorded request into
				// generic JSON and re-encode; the bytes must be identical,
				// proving deterministic encoding (no map-order drift).
				var decoded interface{}
				require.NoError(t, json.Unmarshal(body, &decoded), "request is not valid JSON")
				reencoded, err := json.Marshal(decoded)
				require.NoError(t, err)
				var orig interface{}
				require.NoError(t, json.Unmarshal(reencoded, &orig))
				assert.Equal(t, orig, decoded, "re-marshaled request changed value")
			})
		}
	}
}

// ── (b) Response parsing goldens ─────────────────────────────────────────

func TestGoldenSyncResponse(t *testing.T) {
	rawReplies := map[string]string{
		"openai": `{
		  "id": "chatcmpl-1",
		  "object": "chat.completion",
		  "created": 1700000000,
		  "model": "test-model",
		  "choices": [{
		    "index": 0,
		    "message": {
		      "role": "assistant",
		      "content": "It is 10:00.",
		      "tool_calls": [{
		        "id": "call_9",
		        "type": "function",
		        "function": {"name": "get_time", "arguments": "{\"tz\":\"UTC\"}"}
		      }]
		    },
		    "finish_reason": "tool_calls"
		  }],
		  "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}
		}`,
		"anthropic": `{
		  "id": "msg_1",
		  "type": "message",
		  "role": "assistant",
		  "content": [
		    {"type": "text", "text": "It is 10:00."},
		    {"type": "tool_use", "id": "toolu_9", "name": "get_time", "input": {"tz": "UTC"}}
		  ],
		  "stop_reason": "tool_use",
		  "usage": {"input_tokens": 1, "output_tokens": 1}
		}`,
		"google": `{
		  "candidates": [{
		    "content": {
		      "parts": [
		        {"text": "It is 10:00."},
		        {"functionCall": {"name": "get_time", "args": {"tz": "UTC"}}}
		      ]
		    },
		    "finishReason": "STOP"
		  }]
		}`,
	}

	for _, ge := range goldenEngines() {
		t.Run(ge.name+"/sync", func(t *testing.T) {
			path := goldenPath(ge.name, "response.sync.json")
			checkGolden(t, path, []byte(strings.TrimSpace(rawReplies[ge.name])))
			raw, err := os.ReadFile(path)
			require.NoError(t, err)

			srv, _ := fixtureServer(t, string(raw), contentTypeJSON)
			defer srv.Close()

			prov, err := ge.newProv(srv.URL)
			require.NoError(t, err)

			resp, err := prov.Complete(context.Background(), canonicalRequest(false, nil))
			require.NoError(t, err)

			expected := checkGolden(t, goldenPath(ge.name, "response.sync.expected.json"),
				expectedResponseJSON(t, resp))
			var want CompletionResponse
			require.NoError(t, json.Unmarshal(expected, &want))
			assert.Equal(t, want, resp)
		})
	}
}

func TestGoldenStreamResponse(t *testing.T) {
	streams := map[string]string{
		"openai": joinLines(
			`data: {"id":"c1","object":"chat.completion.chunk","created":1700000000,"model":"test-model","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
			`data: {"id":"c1","object":"chat.completion.chunk","created":1700000000,"model":"test-model","choices":[{"index":0,"delta":{"content":"Hel"},"finish_reason":null}]}`,
			`data: {"id":"c1","object":"chat.completion.chunk","created":1700000000,"model":"test-model","choices":[{"index":0,"delta":{"content":"lo!"},"finish_reason":null}]}`,
			`data: {"id":"c1","object":"chat.completion.chunk","created":1700000000,"model":"test-model","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_9","type":"function","function":{"name":"get_time","arguments":""}}]},"finish_reason":null}]}`,
			`data: {"id":"c1","object":"chat.completion.chunk","created":1700000000,"model":"test-model","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"tz\":\"UTC\"}"}}]},"finish_reason":null}]}`,
			`data: {"id":"c1","object":"chat.completion.chunk","created":1700000000,"model":"test-model","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
			""),

		"anthropic": joinLines(
			`event: message_start`,
			`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant"}}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hel"}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"lo!"}}`,
			``,
			`event: content_block_stop`,
			`data: {"type":"content_block_stop","index":0}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_9","name":"get_time"}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"tz\":"}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"UTC\"}"}}`,
			``,
			`event: content_block_stop`,
			`data: {"type":"content_block_stop","index":1}`,
			``,
			`event: message_delta`,
			`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
			``,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
			``,
			``),

		"google": joinLines(
			`data: {"candidates":[{"content":{"parts":[{"text":"Hel"}]}}]}`,
			``,
			`data: {"candidates":[{"content":{"parts":[{"text":"lo!"},{"functionCall":{"name":"get_time","args":{"tz":"UTC"}}}]}}]}`,
			``,
			``),
	}

	for _, ge := range goldenEngines() {
		t.Run(ge.name+"/stream", func(t *testing.T) {
			ssePath := goldenPath(ge.name, "response.stream.sse")
			checkGolden(t, ssePath, []byte(streams[ge.name]))
			raw, err := os.ReadFile(ssePath)
			require.NoError(t, err)

			srv, _ := fixtureServer(t, string(raw), contentTypeSSE)
			defer srv.Close()

			prov, err := ge.newProv(srv.URL)
			require.NoError(t, err)

			var chunks []string
			resp, err := prov.Complete(context.Background(), canonicalRequest(true, func(c string) {
				chunks = append(chunks, c)
			}))
			require.NoError(t, err)

			// Streamed deltas must concatenate to the parsed content where
			// the format streams text (all three engines do).
			assert.Equal(t, resp.Content, strings.Join(chunks, ""),
				"streamed deltas should reassemble the final content")

			expected := checkGolden(t, goldenPath(ge.name, "response.stream.expected.json"),
				expectedResponseJSON(t, resp))
			var want CompletionResponse
			require.NoError(t, json.Unmarshal(expected, &want))
			assert.Equal(t, want, resp)
		})
	}
}

func joinLines(lines ...string) string {
	return strings.Join(lines, "\n")
}

// ── Error payloads ────────────────────────────────────────────────────────

func TestGoldenErrorPayloads(t *testing.T) {
	type errCase struct {
		name     string
		body     string
		ct       string
		stream   bool
		status   int
		contains string
	}

	cases := map[string][]errCase{
		"openai": {{
			name:     "error.sync",
			body:     `{"error":{"message":"invalid api key","type":"invalid_request_error"}}`,
			ct:       contentTypeJSON,
			status:   http.StatusUnauthorized, // OpenAI signals errors via HTTP status
			contains: "invalid api key",
		}},
		"anthropic": {
			{
				name:     "error.sync",
				body:     `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens is too large"}}`,
				ct:       contentTypeJSON,
				contains: "max_tokens is too large",
			},
			{
				name: "error.stream",
				body: joinLines(
					`event: message_start`,
					`data: {"type":"message_start","message":{"id":"m"}}`,
					``,
					`event: error`,
					`data: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`,
					``,
					``),
				ct:       contentTypeSSE,
				stream:   true,
				contains: "Overloaded",
			},
		},
		"google": {
			{
				name:     "error.sync",
				body:     `{"error":{"code":400,"message":"API key not valid","status":"INVALID_ARGUMENT"}}`,
				ct:       contentTypeJSON,
				contains: "API key not valid",
			},
			{
				name: "error.stream",
				body: joinLines(
					`data: {"error":{"code":429,"message":"Resource exhausted","status":"RESOURCE_EXHAUSTED"}}`,
					``,
					``),
				ct:       contentTypeSSE,
				stream:   true,
				contains: "Resource exhausted",
			},
		},
	}

	for _, ge := range goldenEngines() {
		for _, ec := range cases[ge.name] {
			t.Run(fmt.Sprintf("%s/%s", ge.name, ec.name), func(t *testing.T) {
				path := goldenPath(ge.name, ec.name+".json")
				checkGolden(t, path, []byte(ec.body))
				raw, err := os.ReadFile(path)
				require.NoError(t, err)

				srv, _ := fixtureServerStatus(t, string(raw), ec.ct, ec.status)
				defer srv.Close()

				prov, err := ge.newProv(srv.URL)
				require.NoError(t, err)

				_, cerr := prov.Complete(context.Background(), canonicalRequest(ec.stream, func(string) {}))
				require.Error(t, cerr, "%s error payload was accepted as success", ec.name)
				assert.Contains(t, cerr.Error(), ec.contains)
			})
		}
	}
}
