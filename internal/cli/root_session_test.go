package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/provider"
)

// ── Session-file hygiene (ding-340ffaf8) ─────────────────────────────────
//
// Session files never store system-role lines, exactly like the web
// controller (ding-3739bb9e). The engine transcript starts with a combined
// system message built from the config of that run; writing it down froze the
// prompt captured at the first send, so editing an agent's system prompt never
// reached an existing CLI session.

// requestLog records the decoded completion requests a test server received.
type requestLog struct {
	mu   sync.Mutex
	msgs [][]provider.Message
	raw  []string
}

func (l *requestLog) record(body []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.raw = append(l.raw, string(body))
	var parsed struct {
		Messages []provider.Message `json:"messages"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil {
		l.msgs = append(l.msgs, parsed.Messages)
	}
}

// requests returns a copy of the recorded message lists in call order.
func (l *requestLog) requests() [][]provider.Message {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([][]provider.Message, len(l.msgs))
	copy(out, l.msgs)
	return out
}

// rawBodies returns a copy of the recorded request bodies in call order.
func (l *requestLog) rawBodies() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, len(l.raw))
	copy(out, l.raw)
	return out
}

// recordingStreamServer serves an OpenAI-compatible provider that answers with
// one streamed text chunk followed by [DONE], and records every request so the
// test can inspect the prompt that actually reached the provider.
func recordingStreamServer(t *testing.T, reply string) (*httptest.Server, *requestLog) {
	t.Helper()
	log := &requestLog{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		log.record(body)

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		payload, merr := json.Marshal(map[string]interface{}{
			"id":     "chunk-1",
			"object": "chat.completion.chunk",
			"choices": []map[string]interface{}{{
				"index": 0,
				"delta": map[string]string{"content": reply},
			}},
		})
		if merr != nil {
			return
		}
		fmt.Fprintf(w, "data: %s\n\n", payload)
		fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	t.Cleanup(srv.Close)
	return srv, log
}

// writeCLIConfigAt writes a config whose only provider is an OpenAI-compatible
// engine pointed at srv, with an optional agent system prompt, to an existing
// path. Reusing the path lets a test edit the prompt between runs.
func writeCLIConfigAt(t *testing.T, path string, srv *httptest.Server, systemPrompt string) {
	t.Helper()
	promptLine := ""
	if systemPrompt != "" {
		promptLine = fmt.Sprintf("system_prompt = %q\n", systemPrompt)
	}
	content := fmt.Sprintf(`
[agents.default]
provider = "local"
model = "test-model"
%s
[providers.local]
engine = "openai"
base_url = %q

[models.test-model]
model_id = "test-model"
`, promptLine, srv.URL)
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
}

// newCLIConfig returns a fresh config path holding one agent system prompt.
func newCLIConfig(t *testing.T, srv *httptest.Server, systemPrompt string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	writeCLIConfigAt(t, path, srv, systemPrompt)
	return path
}

// sessionFilePath returns where the CLI stores the named session, given that
// the tests point XDG_CACHE_HOME at a temp dir.
func sessionFilePath(t *testing.T, name string) string {
	t.Helper()
	cache, err := os.UserCacheDir()
	require.NoError(t, err)
	return filepath.Join(cache, "zop", "sessions", name+".json")
}

// assertNoSystemLinesInFile is the regression assertion: the stored file must
// not hold system-role lines nor any text of the system prompt that produced
// the turn.
func assertNoSystemLinesInFile(t *testing.T, name, stalePrompt string) string {
	t.Helper()
	raw, err := os.ReadFile(sessionFilePath(t, name))
	require.NoError(t, err, "session file for %q was not written", name)
	assert.NotContains(t, string(raw), `"role":"system"`,
		"session file %q persisted a system-role message", name)
	if stalePrompt != "" {
		assert.NotContains(t, string(raw), stalePrompt,
			"the system prompt was baked into session file %q", name)
	}
	return string(raw)
}

// assertNoSystemRoles checks a loaded transcript for system-role lines.
func assertNoSystemRoles(t *testing.T, msgs []provider.Message) {
	t.Helper()
	for _, m := range msgs {
		assert.NotEqual(t, "system", m.Role, "a system-role message reached the session file")
	}
}

// A successful turn persists the user turn and the reply, and nothing else.
func TestSuccessfulTurnSessionFileHasNoSystemMessages(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	const systemPrompt = "SECRET CLI SYSTEM PROMPT"
	srv, log := recordingStreamServer(t, "the answer")
	cfgPath := newCLIConfig(t, srv, systemPrompt)

	output, err := runCLI(t, "--config", cfgPath, "--chat", "success", "--prompt", "hello there")
	require.NoError(t, err, "run failed: %q", output)
	assert.Contains(t, output, "the answer")

	// The user still gets the system behaviour: the prompt reached the provider
	// on the wire for this turn.
	reqs := log.requests()
	require.Len(t, reqs, 1)
	require.NotEmpty(t, reqs[0])
	assert.Equal(t, "system", reqs[0][0].Role,
		"the in-memory transcript must keep its system prefix")
	assert.Contains(t, reqs[0][0].Content, systemPrompt)

	// The file holds the conversation only.
	assertNoSystemLinesInFile(t, "success", systemPrompt)

	mgr, err := chat.NewManager("")
	require.NoError(t, err)
	msgs, err := mgr.Get("success")
	require.NoError(t, err)
	assertNoSystemRoles(t, msgs)
	require.Len(t, msgs, 2, "expected exactly user + assistant, got %+v", msgs)
	assert.Equal(t, "user", msgs[0].Role)
	assert.Equal(t, "hello there", msgs[0].Content)
	assert.Equal(t, "assistant", msgs[1].Role)
	assert.Equal(t, "the answer", msgs[1].Content)
}

// The stopped-turn commit path (OnTurnAborted) strips system messages too: it
// goes through the same saveSessionTurn, and the aborted transcript carries
// the engine's combined system message as well.
func TestStoppedTurnSessionFileHasNoSystemMessages(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	const systemPrompt = "SECRET CLI SYSTEM PROMPT"
	srv := partialStreamServer(t, "half an ans")
	cfgPath := newCLIConfig(t, srv, systemPrompt)

	output, err := runCLI(t, "--config", cfgPath, "--chat", "stopped-sys", "--prompt", "hello")
	require.Error(t, err, "a stream that dies mid-reply must still fail the run")
	var partial *provider.PartialError
	require.ErrorAs(t, err, &partial, "got %v (output %q)", err, output)

	assertNoSystemLinesInFile(t, "stopped-sys", systemPrompt)

	mgr, err := chat.NewManager("")
	require.NoError(t, err)
	msgs, err := mgr.Get("stopped-sys")
	require.NoError(t, err)
	assertNoSystemRoles(t, msgs)
	require.Len(t, msgs, 2, "expected user + partial assistant, got %+v", msgs)
	assert.Equal(t, "user", msgs[0].Role)
	assert.Equal(t, "hello", msgs[0].Content)
	assert.Equal(t, "assistant", msgs[1].Role)
	assert.Equal(t, "half an ans", msgs[1].Content,
		"the partial reply the user watched must be saved")
}

// TestResumedTurnUsesCurrentSystemPrompt is the freshness regression: after the
// agent's system_prompt changes in config, the next turn on the same session
// must send the NEW prompt and none of the old one.
func TestResumedTurnUsesCurrentSystemPrompt(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	const firstPrompt = "FIRST CLI SYSTEM PROMPT"
	const secondPrompt = "SECOND CLI SYSTEM PROMPT"

	srv, log := recordingStreamServer(t, "answer")
	cfgPath := newCLIConfig(t, srv, firstPrompt)

	output, err := runCLI(t, "--config", cfgPath, "--chat", "fresh", "--prompt", "remember me")
	require.NoError(t, err, "first run failed: %q", output)

	// The agent's system prompt is edited between runs, the way the settings UI
	// does it.
	writeCLIConfigAt(t, cfgPath, srv, secondPrompt)

	output, err = runCLI(t, "--config", cfgPath, "--chat", "fresh", "--prompt", "second question")
	require.NoError(t, err, "second run failed: %q", output)

	reqs := log.requests()
	require.Len(t, reqs, 2, "expected one provider request per turn")
	require.NotEmpty(t, reqs[0])
	require.NotEmpty(t, reqs[1])

	// Turn 1 sent the prompt of its own config.
	assert.Contains(t, reqs[0][0].Content, firstPrompt)

	// Turn 2 sends the CURRENT config's prompt, not the stored one.
	assert.Equal(t, "system", reqs[1][0].Role)
	assert.Contains(t, reqs[1][0].Content, secondPrompt,
		"the resumed turn reused the prompt captured at the first send")
	assert.NotContains(t, reqs[1][0].Content, firstPrompt,
		"the stale system prompt was still sent on the resumed turn")

	// Exactly one system message, and the conversation survived.
	systemCount := 0
	for _, m := range reqs[1] {
		if m.Role == "system" {
			systemCount++
		}
	}
	assert.Equal(t, 1, systemCount, "expected exactly one rebuilt system message")

	var contents []string
	for _, m := range reqs[1] {
		contents = append(contents, m.Role+":"+m.Content)
	}
	joined := strings.Join(contents, "\n")
	assert.Contains(t, joined, "user:remember me", "the resumed turn lost the earlier question")
	assert.Contains(t, joined, "assistant:answer", "the resumed turn lost the earlier reply")
	assert.Contains(t, joined, "user:second question")

	// The old prompt text is nowhere in the file, and neither is any system
	// line: that is the stale-bake regression in its persisted form.
	raw := assertNoSystemLinesInFile(t, "fresh", firstPrompt)

	mgr, err := chat.NewManager("")
	require.NoError(t, err)
	msgs, err := mgr.Get("fresh")
	require.NoError(t, err)
	assertNoSystemRoles(t, msgs)
	require.Len(t, msgs, 4, "expected two full turns, got %+v (%s)", msgs, raw)
}
