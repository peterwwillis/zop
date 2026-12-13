package webui

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/peterwwillis/zop/internal/whisper"
)

// transcribeRequest builds a minimal valid multipart upload so handler tests
// get past form parsing to the transcribePCM seam.
func transcribeRequest(cookie *http.Cookie) *http.Request {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("audio", "recording.webm")
	fw.Write([]byte("fake-audio-bytes"))
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/transcribe", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(cookie)
	return req
}

// TestHandleTranscribeBusyReturns429 proves the handler maps the whisper
// single-flight guard to 429 instead of a 500: a second concurrent upload must
// fail fast with a clear message, not an internal error.
func TestHandleTranscribeBusyReturns429(t *testing.T) {
	old := transcribePCM
	transcribePCM = func(samples []float32) (string, error) {
		return "", whisper.ErrTranscriptionInProgress
	}
	t.Cleanup(func() { transcribePCM = old })

	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, transcribeRequest(cookie))

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusTooManyRequests, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "transcription already in progress") {
		t.Fatalf("body missing message: %s", rec.Body.String())
	}
}
