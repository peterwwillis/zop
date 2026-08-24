package webui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHandleTTSStream_NoAuth(t *testing.T) {
	srv := newTestServer(t)

	body, _ := json.Marshal(map[string]string{"text": "hello"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tts/stream", bytes.NewReader(body))
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleTTSStream_WrongMethod(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/tts/stream", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestHandleTTSStream_EmptyText(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	body, _ := json.Marshal(map[string]string{"text": ""})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tts/stream", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestHandleTTSStream_InvalidJSON(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tts/stream", bytes.NewReader([]byte("not json")))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestHandleTTSStatus_NoAuth(t *testing.T) {
	srv := newTestServer(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/tts/status", nil)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleTTSStatus_WrongMethod(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tts/status", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestHandleTTSStatus_Success(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/tts/status", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]interface{}
	err := json.NewDecoder(rec.Body).Decode(&resp)
	require.NoError(t, err)
	require.Contains(t, resp, "available")
	require.Contains(t, resp, "model_name")
	require.Contains(t, resp, "speed")
	require.Contains(t, resp, "prebuffer_ms")
}

// handleTTSStream must send 200 + audio headers IMMEDIATELY, before any audio
// is synthesized: buffering the whole utterance first left long texts silent
// for tens of seconds until clients aborted mid-encode (ding-997007e2).
// With the stub speaker (no TTS build) synthesis fails instantly; the status
// and headers must still be 200/audio-ogg.
func TestHandleTTSStream_HeadersBeforeAudio(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	body, _ := json.Marshal(map[string]string{"text": "hello world"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tts/stream", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "audio/ogg", rec.Header().Get("Content-Type"))
	require.NotEmpty(t, rec.Header().Get("X-TTS-Sample-Rate"))
}
