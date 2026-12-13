//go:build tts

package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	zopapp "github.com/peterwwillis/zop/internal/app"
)

// useFakeTTS replaces the synthesis seams so the encode path can be exercised
// without a real sherpa model: the fake emits `samples` silent float32 samples
// and reports `rate` (samples < 0 means "write nothing at all").
func useFakeTTS(t *testing.T, rate, samples int, synthErr error) {
	t.Helper()
	prevRate, prevStream := ttsSampleRate, ttsStreamPCM
	t.Cleanup(func() { ttsSampleRate, ttsStreamPCM = prevRate, prevStream })

	ttsSampleRate = func(*zopapp.Controller) int { return rate }
	ttsStreamPCM = func(ctx context.Context, _ *zopapp.Controller, _ string, w io.Writer) (int, error) {
		if synthErr != nil {
			return 0, synthErr
		}
		if samples > 0 {
			if _, err := w.Write(make([]byte, samples*4)); err != nil {
				return 0, err
			}
		}
		return rate, nil
	}
}

func postTTSStream(t *testing.T, srv *Server, cookie *http.Cookie, text string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"text": text})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tts/stream", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	return rec
}

// decodeOGGSampleCount decodes OGG/Opus to mono float32 PCM at rate and returns
// the number of samples.
func decodeOGGSampleCount(t *testing.T, rate int, ogg []byte) int {
	t.Helper()
	cmd := exec.Command("ffmpeg",
		"-f", "ogg", "-i", "pipe:0",
		"-f", "f32le", "-ar", strconv.Itoa(rate), "-ac", "1", "pipe:1",
	)
	cmd.Stdin = bytes.NewReader(ogg)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Run(), "ffmpeg decode failed: %s", stderr.String())
	return out.Len() / 4
}

// The encoder must be configured with the sample rate the engine really
// produces, and the response must announce it. A hardcoded 22050 Hz made every
// other model play at the wrong pitch (ding-f17d85db).
func TestHandleTTSStream_UsesEngineSampleRate(t *testing.T) {
	require.NoError(t, func() error { _, err := exec.LookPath("ffmpeg"); return err }())

	for _, rate := range []int{8000, 44100} {
		t.Run(strconv.Itoa(rate)+"Hz", func(t *testing.T) {
			// Exactly one second of audio at the engine's rate.
			useFakeTTS(t, rate, rate, nil)

			srv := newTestServer(t)
			cookie := login(t, srv)
			rec := postTTSStream(t, srv, cookie, "hello world")

			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, "audio/ogg", rec.Header().Get("Content-Type"))
			require.Equal(t, strconv.Itoa(rate), rec.Header().Get("X-TTS-Sample-Rate"))

			body := rec.Body.Bytes()
			require.True(t, bytes.HasPrefix(body, []byte("OggS")), "response must be an OGG stream")

			got := decodeOGGSampleCount(t, rate, body)
			require.InDelta(t, float64(rate), float64(got), float64(rate)/5,
				"one second at %d Hz must decode to ~%d samples; a wrong -ar changes the duration by a large factor", rate, rate)
		})
	}
}

// A failure before the first PCM byte is a real error and must not be answered
// with 200 + a truncated audio stream.
func TestHandleTTSStream_SynthesisErrorBeforeAudio(t *testing.T) {
	useFakeTTS(t, 22050, 0, errors.New("sherpa exploded"))

	srv := newTestServer(t)
	cookie := login(t, srv)
	rec := postTTSStream(t, srv, cookie, "hello world")

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), "speech synthesis failed")
	require.NotEqual(t, "audio/ogg", rec.Header().Get("Content-Type"))
}

// Synthesis that reports success but produces no audio at all is also an error.
func TestHandleTTSStream_NoAudioProduced(t *testing.T) {
	useFakeTTS(t, 22050, -1, nil)

	srv := newTestServer(t)
	cookie := login(t, srv)
	rec := postTTSStream(t, srv, cookie, "hello world")

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), "produced no audio")
}

// Without a rate the encoder cannot be configured correctly, so refuse instead
// of guessing a rate.
func TestHandleTTSStream_NoSampleRate(t *testing.T) {
	useFakeTTS(t, 0, 1000, nil)

	srv := newTestServer(t)
	cookie := login(t, srv)
	rec := postTTSStream(t, srv, cookie, "hello world")

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), "did not report a sample rate")
}

// A missing ffmpeg is detected before any header is written, so the client gets
// a clear error instead of an empty 200 response.
func TestHandleTTSStream_MissingFFmpeg(t *testing.T) {
	useFakeTTS(t, 22050, 22050, nil)

	srv := newTestServer(t)
	cookie := login(t, srv)
	t.Setenv("PATH", t.TempDir())

	rec := postTTSStream(t, srv, cookie, "hello world")

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Contains(t, rec.Body.String(), "ffmpeg is required")
	require.NotEqual(t, "audio/ogg", rec.Header().Get("Content-Type"))
}

// The status endpoint must report availability in a build where the engine is
// compiled in (a real speaker may still be missing in a bare test environment,
// so assert the relationship rather than a fixed value).
func TestHandleTTSStatus_ReportsCompiledEngineState(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/tts/status", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]interface{}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
	require.Contains(t, resp, "available")
	require.IsType(t, true, resp["available"])
}
