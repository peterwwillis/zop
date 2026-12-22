package webui

import (
	"bytes"
	"encoding/binary"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/peterwwillis/zop/internal/whisper"
)

// transcribeRequest builds a multipart upload carrying a minimal valid WAV
// so handler tests get past ffmpeg conversion to the transcribePCM seam.
func transcribeRequest(cookie *http.Cookie) *http.Request {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("audio", "recording.wav")
	fw.Write(minimalWAV())
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/transcribe", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(cookie)
	return req
}

// minimalWAV returns a 100ms silent 16kHz mono 16-bit PCM WAV.
func minimalWAV() []byte {
	const sampleRate, numSamples = 16000, 1600
	dataLen := numSamples * 2
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+dataLen))
	b.WriteString("WAVE")
	b.WriteString("fmt ")
	binary.Write(&b, binary.LittleEndian, uint32(16))
	binary.Write(&b, binary.LittleEndian, uint16(1)) // PCM
	binary.Write(&b, binary.LittleEndian, uint16(1)) // mono
	binary.Write(&b, binary.LittleEndian, uint32(sampleRate))
	binary.Write(&b, binary.LittleEndian, uint32(sampleRate*2))
	binary.Write(&b, binary.LittleEndian, uint16(2))
	binary.Write(&b, binary.LittleEndian, uint16(16))
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(dataLen))
	b.Write(make([]byte, dataLen))
	return b.Bytes()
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
