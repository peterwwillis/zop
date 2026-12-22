//go:build !tts

package webui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/tts"
)

// Builds without the "tts" tag install a do-nothing stub speaker. /api/tts/stream
// must say so with 503 instead of answering 200 with an empty OGG whose only
// trace was a server-side log line (ding-f17d85db).
func TestHandleTTSStream_StubBuildReturns503(t *testing.T) {
	require.False(t, tts.IsBuiltIn(), "this test only runs in a build without -tags tts")

	srv := newTestServer(t)
	cookie := login(t, srv)

	body, _ := json.Marshal(map[string]string{"text": "hello world"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tts/stream", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.NotEqual(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "not compiled in")
	require.Contains(t, rec.Body.String(), "-tags tts")
	// No audio response headers: this was never going to produce audio.
	require.NotEqual(t, "audio/ogg", rec.Header().Get("Content-Type"))
	require.Empty(t, rec.Header().Get("X-TTS-Sample-Rate"))
}

// The status endpoint drives whether the UI shows TTS controls at all, so the
// stub build must report available=false.
func TestHandleTTSStatus_StubBuildReportsUnavailable(t *testing.T) {
	require.False(t, tts.IsBuiltIn(), "this test only runs in a build without -tags tts")

	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/tts/status", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]interface{}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
	require.Equal(t, false, resp["available"])
}
