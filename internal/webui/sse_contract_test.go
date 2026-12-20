package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/peterwwillis/zop/internal/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── SSE contract ─────────────────────────────────────────────────────────
//
// The JS client (static/app.js) parses Server-Sent Events with the spec
// rules: events are delimited by blank lines, multiple data: lines within an
// event join with "\n", and event: names select the handler (chunk/error/
// done). These tests run the real /api/chat/send handler and parse its raw
// output with a spec-compliant Go parser so server output can never drift
// from what the client expects.

// sseEvent is one parsed Server-Sent Event.
type sseEvent struct {
	name string
	data string
}

// parseSSE parses an SSE stream exactly the way app.js does.
func parseSSE(t *testing.T, raw string) []sseEvent {
	t.Helper()
	var events []sseEvent
	var name string
	var data []string

	flush := func() {
		if name == "" && len(data) == 0 {
			return
		}
		events = append(events, sseEvent{name: name, data: strings.Join(data, "\n")})
		name = ""
		data = nil
	}
	for _, line := range strings.Split(raw, "\n") {
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "event:"):
			name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		default:
			t.Fatalf("unexpected line in SSE stream: %q", line)
		}
	}
	flush()
	return events
}

// streamingMockProvider emits scripted chunks and content.
type streamingMockProvider struct {
	chunks  []string
	content string
	err     error
}

func (m *streamingMockProvider) Complete(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error) {
	if m.err != nil {
		return provider.CompletionResponse{}, m.err
	}
	if req.Stream && req.StreamFunc != nil {
		for _, c := range m.chunks {
			req.StreamFunc(c)
		}
	}
	return provider.CompletionResponse{Content: m.content}, nil
}

func (m *streamingMockProvider) Name() string { return "mock" }
func (m *streamingMockProvider) ListModels(ctx context.Context) ([]provider.ModelInfo, error) {
	return nil, nil
}

// controllerForCookie returns the per-user controller built for a session,
// building it via a cheap authenticated request if necessary.
func controllerForCookie(t *testing.T, srv *Server, cookie *http.Cookie) interface{ SetProvider(p provider.Provider) } {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	srv.ctrls.mu.Lock()
	defer srv.ctrls.mu.Unlock()
	uc := srv.ctrls.controllers[cookie.Value]
	require.NotNil(t, uc, "no controller was built for the session cookie")
	return uc.ctrl
}

func postChatSend(t *testing.T, srv *Server, cookie *http.Cookie, prompt string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"prompt": prompt})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/send", strings.NewReader(string(body)))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	return rec
}

func TestChatSendSSEContractChunked(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := controllerForCookie(t, srv, cookie)

	// Multi-line chunk proves data: joining; two chunks prove accumulation.
	ctrl.SetProvider(&streamingMockProvider{
		chunks:  []string{"Hel\nlo!\n", "Second chunk"},
		content: "Hel\nlo!\nSecond chunk",
	})

	rec := postChatSend(t, srv, cookie, "hi")
	require.Equal(t, http.StatusOK, rec.Code)

	events := parseSSE(t, rec.Body.String())

	// Every named event must be one of the contract names.
	var chunks []string
	sawDone := false
	for _, ev := range events {
		switch ev.name {
		case "chunk":
			chunks = append(chunks, ev.data)
		case "done":
			sawDone = true
			assert.Empty(t, ev.data, "done event must carry no payload")
		case "error":
			t.Fatalf("unexpected error event: %s", ev.data)
		case "usage":
			assert.Contains(t, ev.data, `"input"`, "usage event carries the session token totals")
		default:
			t.Fatalf("unknown SSE event name %q", ev.name)
		}
	}

	// Chunks arrive in order, multi-line payloads preserved verbatim (the
	// trailing newline of chunk 1 becomes an empty data line, which the JS
	// client joins back into the original string).
	require.Len(t, chunks, 2)
	assert.Equal(t, "Hel\nlo!\n", chunks[0], "multi-line chunk must survive the wire format")
	assert.Equal(t, "Second chunk", chunks[1])
	assert.True(t, sawDone, "stream must end with a done event")
}

// TestChatSendSSEContractNewlineOnlyChunks pins the frame format for chunks
// that carry a newline and nothing else. Streaming LLMs send paragraph breaks
// as their own delta chunk ("\n", "\n\n"), which sseWriter turns into empty
// `data:` lines; the client must see those newlines intact or streamed
// markdown collapses into one paragraph (ding-0dee6bab).
func TestChatSendSSEContractNewlineOnlyChunks(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := controllerForCookie(t, srv, cookie)

	chunks := []string{
		"First paragraph.\n",
		"\n",
		"Second paragraph.\n",
		"\n",
		"- item one\n",
		"- item two",
	}
	want := strings.Join(chunks, "")
	ctrl.SetProvider(&streamingMockProvider{chunks: chunks, content: want})

	rec := postChatSend(t, srv, cookie, "hi")
	require.Equal(t, http.StatusOK, rec.Code)

	// The raw stream must carry the empty data lines for the newline-only
	// chunks: a chunk of "\n" is two empty `data:` lines, and a chunk of
	// "First paragraph.\n" is the text line plus one empty line.
	body := rec.Body.String()
	assert.Contains(t, body, "event: chunk\ndata: First paragraph.\ndata: \n\n")
	assert.Contains(t, body, "event: chunk\ndata: \ndata: \n\n")

	var got []string
	for _, ev := range parseSSE(t, body) {
		if ev.name == "chunk" {
			got = append(got, ev.data)
		}
	}
	require.Len(t, got, len(chunks))
	for i, chunk := range chunks {
		assert.Equal(t, chunk, got[i], "chunk %d must survive the wire format verbatim", i)
	}
	assert.Equal(t, want, strings.Join(got, ""),
		"concatenated chunks must equal the saved assistant text")
}

func TestChatSendSSEContractError(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := controllerForCookie(t, srv, cookie)

	ctrl.SetProvider(&streamingMockProvider{
		err: assert.AnError,
	})

	rec := postChatSend(t, srv, cookie, "hi")
	require.Equal(t, http.StatusOK, rec.Code, "errors are delivered in-stream, not as HTTP failures")

	events := parseSSE(t, rec.Body.String())
	var sawError, sawDone bool
	for _, ev := range events {
		if ev.name == "error" {
			sawError = true
			assert.NotEmpty(t, ev.data, "error event must carry the message")
		}
		if ev.name == "done" {
			sawDone = true
		}
	}
	assert.True(t, sawError, "provider failure must surface as an error event")
	assert.False(t, sawDone, "a failed send must not emit done")
}

// ── Concurrent handler access (-race) ────────────────────────────────────

// TestConcurrentHandlerAccessTwoSessions drives parallel requests across two
// authenticated sessions (two tabs of the one account, the web UI is
// single-user) hitting chat/session/config endpoints. Run with -race to catch
// shared-state races between the per-session controllers.
func TestConcurrentHandlerAccessTwoSessions(t *testing.T) {
	srv := newTestServer(t)

	cookies := []*http.Cookie{login(t, srv), login(t, srv)}
	require.NotEqual(t, cookies[0].Value, cookies[1].Value,
		"each login must get its own session token")

	mock := &streamingMockProvider{chunks: []string{"ok"}, content: "ok"}
	for _, c := range cookies {
		ctrl := controllerForCookie(t, srv, c)
		ctrl.SetProvider(mock)
	}

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/sessions"},
		{http.MethodGet, "/api/chat/messages"},
		{http.MethodGet, "/api/config/full"},
		{http.MethodGet, "/api/tts/status"},
	}

	done := make(chan error, len(cookies)*8)
	for _, cookie := range cookies {
		for i := 0; i < 4; i++ {
			go func(cookie *http.Cookie) {
				for _, ep := range endpoints {
					r := httptest.NewRequest(ep.method, ep.path, nil)
					r.AddCookie(cookie)
					w := httptest.NewRecorder()
					srv.ServeHTTP(w, r)
					if w.Code != http.StatusOK {
						done <- &endpointError{path: ep.path, code: w.Code}
						return
					}
				}
				// Interleave a streamed chat turn too.
				w := postChatSend(t, srv, cookie, "hello")
				if w.Code != http.StatusOK {
					done <- &endpointError{path: "/api/chat/send", code: w.Code}
					return
				}
				done <- nil
			}(cookie)
		}
	}
	for i := 0; i < len(cookies)*4; i++ {
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(30 * time.Second):
			t.Fatal("timed out waiting for concurrent handlers")
		}
	}
}

type endpointError struct {
	path string
	code int
}

func (e *endpointError) Error() string {
	return fmt.Sprintf("%s: status %d", e.path, e.code)
}
