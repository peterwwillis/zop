package engine_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/engine"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/peterwwillis/zop/internal/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// geminiRoundServer fakes a Gemini generateContent endpoint. It answers the
// first request with a functionCall and every later request with text, and
// records the request bodies so the test can inspect what zop sent.
type geminiRoundServer struct {
	mu      sync.Mutex
	bodies  [][]byte
	callNum int
}

func (g *geminiRoundServer) handler(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	g.mu.Lock()
	g.bodies = append(g.bodies, body)
	g.callNum++
	n := g.callNum
	g.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if n == 1 {
		// The model asks for a tool; Gemini's functionCall carries no call id,
		// only the function name.
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"read_file","args":{"path":"notes.txt"}}}]}}]}`))
		return
	}
	_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"the file says hello"}]}}]}`))
}

func (g *geminiRoundServer) lastBody() []byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.bodies) == 0 {
		return nil
	}
	return g.bodies[len(g.bodies)-1]
}

// functionResponseNames extracts the functionResponse names from a
// generateContent request body.
func functionResponseNames(t *testing.T, body []byte) []string {
	t.Helper()
	var req struct {
		Contents []struct {
			Parts []struct {
				FunctionResponse *struct {
					Name string `json:"name"`
				} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"contents"`
	}
	require.NoError(t, json.Unmarshal(body, &req))
	var names []string
	for _, c := range req.Contents {
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				names = append(names, p.FunctionResponse.Name)
			}
		}
	}
	return names
}

type googleRoundTool struct {
	name string
}

func (t *googleRoundTool) Name() string            { return t.name }
func (t *googleRoundTool) Description() string     { return "reads a file" }
func (t *googleRoundTool) Parameters() interface{} { return map[string]interface{}{"type": "object"} }
func (t *googleRoundTool) Execute(ctx context.Context, args string) (string, error) {
	return `{"content":"hello"}`, nil
}

// TestRunGoogleRoundKeepsFunctionName is the end-to-end regression test for
// ding-0992c143: a tool call is issued, the result is returned, and the very
// next request to Google must carry a functionResponse whose name is the exact
// name of the original call - not an opaque call id.
func TestRunGoogleRoundKeepsFunctionName(t *testing.T) {
	srv := &geminiRoundServer{}
	ts := httptest.NewServer(http.HandlerFunc(srv.handler))
	defer ts.Close()

	prov, err := provider.NewProvider("google", &config.Config{
		Providers: map[string]config.ProviderConfig{
			"google": {BaseURL: ts.URL},
		},
	})
	require.NoError(t, err)

	reg := tool.NewRegistry()
	reg.Register(&googleRoundTool{name: "read_file"})

	_, msgs, err := engine.Run(context.Background(), prov, reg, nil, "read notes.txt", engine.Options{
		Model:        config.ModelConfig{ModelID: "gemini-2.5-flash"},
		ToolsEnabled: true,
	})
	require.NoError(t, err)

	// The transcript must record the tool name, not just the call id, or a
	// later provider switch loses it.
	var toolMsg *provider.Message
	for i := range msgs {
		if msgs[i].Role == "tool" {
			toolMsg = &msgs[i]
		}
	}
	require.NotNil(t, toolMsg, "no tool result in transcript: %+v", msgs)
	assert.Equal(t, "read_file", toolMsg.ToolName, "engine must persist the tool name with the result")

	names := functionResponseNames(t, srv.lastBody())
	require.Equal(t, []string{"read_file"}, names,
		"functionResponse must be labelled with the function name; request was %s", srv.lastBody())
}

// TestRunGoogleResumedSessionKeepsFunctionName covers the case that actually
// broke: a transcript recorded by another provider (opaque call ids) is
// continued on Google. No tool_name is stored in such a transcript, so the
// adapter must recover the name from the assistant turn that issued the call.
func TestRunGoogleResumedSessionKeepsFunctionName(t *testing.T) {
	srv := &geminiRoundServer{}
	srv.callNum = 1 // answer the first request with text, not another tool call
	ts := httptest.NewServer(http.HandlerFunc(srv.handler))
	defer ts.Close()

	prov, err := provider.NewProvider("google", &config.Config{
		Providers: map[string]config.ProviderConfig{
			"google": {BaseURL: ts.URL},
		},
	})
	require.NoError(t, err)

	base := []provider.Message{
		{Role: "user", Content: "read notes.txt"},
		{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "call_9x8y7z", Name: "read_file", Arguments: `{"path":"notes.txt"}`}}},
		{Role: "tool", ToolID: "call_9x8y7z", Content: `{"content":"hello"}`},
		{Role: "assistant", Content: "the file says hello"},
	}

	_, _, err = engine.Run(context.Background(), prov, nil, base, "thanks", engine.Options{
		Model: config.ModelConfig{ModelID: "gemini-2.5-flash"},
	})
	require.NoError(t, err)

	require.Equal(t, []string{"read_file"}, functionResponseNames(t, srv.lastBody()),
		"historic tool result must be replayed under its function name; request was %s", srv.lastBody())
}
