package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/provider"
)

// partialStreamServer serves an OpenAI-compatible provider that streams two
// text chunks and then drops the connection. That is what a stopped turn looks
// like from the CLI: the user already saw the text and the run fails.
func partialStreamServer(t *testing.T, text string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		payload, err := json.Marshal(map[string]interface{}{
			"id":     "chunk-1",
			"object": "chat.completion.chunk",
			"choices": []map[string]interface{}{{
				"index": 0,
				"delta": map[string]string{"content": text},
			}},
		})
		if err != nil {
			return
		}
		fmt.Fprintf(w, "data: %s\n\n", payload)
		flusher.Flush()
		// Drop the connection without [DONE]: the client reports a partial
		// reply plus an error.
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// writeStreamingCLIConfig writes a config whose only provider is an
// OpenAI-compatible engine pointed at srv.
func writeStreamingCLIConfig(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	content := fmt.Sprintf(`
[agents.default]
provider = "local"
model = "test-model"

[providers.local]
engine = "openai"
base_url = %q

[models.test-model]
model_id = "test-model"
`, srv.URL)
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	return path
}

// runCLI runs the root command with args and returns its combined output and
// error.
func runCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := newRootCmd()
	root.SetArgs(args)
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	err := root.Execute()
	return buf.String(), err
}

// A streaming failure after text must leave the turn in the session file, just
// like the web controller does (ding-859e2581): the user message is not left
// dangling and the partial reply the user already saw survives a resume.
func TestStoppedTurnPersistsPartialReply(t *testing.T) {
	// Sessions live under the OS cache dir; keep them out of the real one.
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	srv := partialStreamServer(t, "half an ans")
	cfgPath := writeStreamingCLIConfig(t, srv)

	output, err := runCLI(t, "--config", cfgPath, "--chat", "stopped", "--prompt", "hello")
	require.Error(t, err, "a stream that dies mid-reply must still fail the run")
	var partial *provider.PartialError
	require.ErrorAs(t, err, &partial,
		"the CLI must report the stream failure, got %v (output %q)", err, output)
	assert.Equal(t, "half an ans", partial.Content)

	mgr, err := chat.NewManager("")
	require.NoError(t, err)
	messages, err := mgr.Get("stopped")
	require.NoError(t, err)

	// The transcript ends with the user turn followed by the partial reply;
	// system messages (if any) stay in front.
	require.GreaterOrEqual(t, len(messages), 2, "stopped turn was not persisted: %+v", messages)
	user := messages[len(messages)-2]
	assistant := messages[len(messages)-1]
	assert.Equal(t, "user", user.Role)
	assert.Equal(t, "hello", user.Content)
	assert.Equal(t, "assistant", assistant.Role)
	assert.Equal(t, "half an ans", assistant.Content,
		"the partial reply the user watched must be saved")
}

// saveSessionTurn is the CLI's single commit point; without a session it must
// do nothing instead of failing the run.
func TestSaveSessionTurnWithoutSession(t *testing.T) {
	require.NoError(t, saveSessionTurn(nil, "name", []provider.Message{{Role: "user", Content: "x"}}))

	mgr, err := chat.NewManager(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, saveSessionTurn(mgr, "", []provider.Message{{Role: "user", Content: "x"}}))

	names, err := mgr.List()
	require.NoError(t, err)
	assert.Empty(t, names, "no session name means nothing to save")
}

// A successful turn still saves through the same commit point.
func TestSaveSessionTurnSavesTranscript(t *testing.T) {
	mgr, err := chat.NewManager(t.TempDir())
	require.NoError(t, err)

	msgs := []provider.Message{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
	}
	require.NoError(t, saveSessionTurn(mgr, "chat", msgs))

	got, err := mgr.Get("chat")
	require.NoError(t, err)
	assert.Equal(t, msgs, got)
}
