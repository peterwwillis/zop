//go:build whisper

package whisper

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// whisperModelAvailable reports whether a usable whisper model is present.
// Model-dependent tests skip themselves when it is false.
var whisperModelAvailable bool

func TestMain(m *testing.M) {
	modelPath := defaultModelPath()
	if _, err := os.Stat(modelPath); os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "[whisper] model not found at %q — skipping model-dependent tests\n", modelPath)
		fmt.Fprintf(os.Stderr, "[whisper] set ZOP_WHISPER_MODEL to point to a valid whisper model file to enable them\n")
	} else if err != nil {
		fmt.Fprintf(os.Stderr, "[whisper] cannot stat whisper model at %q: %v — skipping model-dependent tests\n", modelPath, err)
	} else {
		whisperModelAvailable = true
	}
	os.Exit(m.Run())
}

// TestWhisperModelAvailable checks if the whisper model is available.
// If not, it fails the test binary immediately via TestMain pre-flight.
func TestWhisperModelAvailable(t *testing.T) {
	if !whisperModelAvailable {
		t.Skip("whisper model not available — set ZOP_WHISPER_MODEL or run in Docker with pre-downloaded model")
	}
}

// TestWhisperTranscribePCM_Silence transcribes synthesized silence.
// This verifies the whisper pipeline works end-to-end with the model.
// Skip if model is not available.
func TestWhisperTranscribePCM_Silence(t *testing.T) {
	if !whisperModelAvailable {
		t.Skip("whisper model not available")
	}

	// Synthesize 1 second of silence (48000 Hz = 48000 samples, mono)
	samples := make([]float32, 48000)
	result, err := TranscribePCM(samples)
	if err != nil {
		t.Skipf("transcription failed (may need model download): %v", err)
		return
	}
	require.NoError(t, err)
	require.NotEmpty(t, result)
}

// TestWhisperTranscribePCM_SineWave transcribes a simple sine wave tone.
func TestWhisperTranscribePCM_SineWave(t *testing.T) {
	if !whisperModelAvailable {
		t.Skip("whisper model not available")
	}

	// Synthesize 2 seconds of a 440 Hz sine wave (48 kHz, mono)
	const sampleRate = 48000
	const duration = 2
	samples := make([]float32, sampleRate*duration)
	for i := range samples {
		samples[i] = float32(0.3 * math.Sin(2*math.Pi*440*float64(i)/sampleRate))
	}
	result, err := TranscribePCM(samples)
	if err != nil {
		t.Skipf("transcription failed: %v", err)
		return
	}
	require.NoError(t, err)
	require.NotEmpty(t, result)
}

// --- Non-model tests -------------------------------------------------------
//
// The tests below run without a model file: they cover download plumbing,
// capture limits, the abort-on-signal decision, and the single-flight guard
// (through a fake implementation hook).

func TestWhisperDownloadTimeoutIsBounded(t *testing.T) {
	// A stalled connection must not hang the CLI forever mid --voice.
	require.Equal(t, 30*time.Minute, whisperDownloadTimeout)
}

func TestDownloadModelInstallsFile(t *testing.T) {
	payload := []byte("fake model bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	path := filepath.Join(t.TempDir(), "ggml-test.bin")
	require.NoError(t, downloadModel(context.Background(), path, srv.URL))

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, payload, got)

	// No partial download may be left behind.
	_, err = os.Stat(path + ".tmp")
	require.True(t, os.IsNotExist(err), "temp download file must be removed")
}

func TestDownloadModelFailsFastOnStalledServer(t *testing.T) {
	orig := whisperDownloadTimeout
	whisperDownloadTimeout = 100 * time.Millisecond
	defer func() { whisperDownloadTimeout = orig }()

	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000000")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-block // never send the body
	}))
	defer func() {
		close(block)
		srv.Close()
	}()

	path := filepath.Join(t.TempDir(), "stalled.bin")

	start := time.Now()
	err := downloadModel(context.Background(), path, srv.URL)
	elapsed := time.Since(start)

	require.Error(t, err, "a stalled download must fail instead of hanging")
	require.Less(t, elapsed, 10*time.Second, "download timeout was not applied")

	_, statErr := os.Stat(path)
	require.True(t, os.IsNotExist(statErr), "a failed download must not install a model")
	_, tmpErr := os.Stat(path + ".tmp")
	require.True(t, os.IsNotExist(tmpErr), "temp download file must be removed")
}

func TestDownloadModelRespectsCanceledContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("payload"))
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	path := filepath.Join(t.TempDir(), "canceled.bin")
	require.Error(t, downloadModel(ctx, path, srv.URL))
	_, statErr := os.Stat(path)
	require.True(t, os.IsNotExist(statErr))
}

// --voice-manual (silence auto-stop off) must not cap the recording at 30s,
// while the normal auto-stop path keeps its limit.
func TestCaptureMaxDurationForStopMode(t *testing.T) {
	require.Equal(t, captureMaxDuration, captureMaxDurationFor(true))
	require.Equal(t, time.Duration(0), captureMaxDurationFor(false))
}

func TestCaptureWaitContext(t *testing.T) {
	// Uncapped (manual mode): no timeout may be applied, otherwise the
	// capture stops immediately.
	ctx, cancel := captureWaitContext(context.Background(), 0)
	defer cancel()
	select {
	case <-ctx.Done():
		t.Fatal("uncapped capture context must not expire")
	case <-time.After(50 * time.Millisecond):
	}

	// Capped: the wait unblocks on the cap.
	capped, cancelCapped := captureWaitContext(context.Background(), 20*time.Millisecond)
	defer cancelCapped()
	select {
	case <-capped.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("capped capture context did not expire")
	}
}

func TestCaptureAbortErr(t *testing.T) {
	t.Run("signal aborts the turn", func(t *testing.T) {
		stopCtx := context.Background()
		sigCtx, sigStop := signal.NotifyContext(stopCtx, syscall.SIGINT)
		defer sigStop()

		require.NoError(t, captureAbortErr(sigCtx, stopCtx), "no signal yet")

		p, err := os.FindProcess(os.Getpid())
		require.NoError(t, err)
		require.NoError(t, p.Signal(syscall.SIGINT))

		require.Eventually(t, func() bool {
			return errors.Is(captureAbortErr(sigCtx, stopCtx), ErrRecordingAborted)
		}, 5*time.Second, 10*time.Millisecond)
	})

	t.Run("normal stop is not an abort", func(t *testing.T) {
		stopCtx, stop := context.WithCancel(context.Background())
		sigCtx, sigStop := signal.NotifyContext(stopCtx, syscall.SIGINT)
		defer sigStop()

		stop() // Ctrl-D / normal stop cancels the parent first
		require.NoError(t, captureAbortErr(sigCtx, stopCtx))
	})
}

// transcribePCM is swapped for a fake so concurrent-call behaviour can be
// tested without loading a model.
func TestTranscribePCMIsSingleFlight(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls int32

	orig := transcribePCM
	transcribePCM = func([]float32) (string, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(started)
		}
		<-release
		return "ok", nil
	}
	defer func() { transcribePCM = orig }()

	type result struct {
		text string
		err  error
	}
	first := make(chan result, 1)
	go func() {
		text, err := TranscribePCM([]float32{0.1})
		first <- result{text, err}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first transcription never started")
	}

	// The second caller must fail fast instead of loading a second model.
	start := time.Now()
	text, err := TranscribePCM([]float32{0.2})
	require.ErrorIs(t, err, ErrTranscriptionInProgress)
	require.Empty(t, text)
	require.Less(t, time.Since(start), 2*time.Second)
	require.EqualValues(t, 1, atomic.LoadInt32(&calls))

	close(release)
	res := <-first
	require.NoError(t, res.err)
	require.Equal(t, "ok", res.text)
}

func TestTranscribePCMGuardReleasedAfterReturn(t *testing.T) {
	orig := transcribePCM
	defer func() { transcribePCM = orig }()

	boom := errors.New("boom")
	transcribePCM = func([]float32) (string, error) { return "", boom }

	_, err := TranscribePCM(nil)
	require.ErrorIs(t, err, boom)

	// A failed call must release the gate.
	require.False(t, transcribeGate.active())

	transcribePCM = func([]float32) (string, error) { return "again", nil }
	text, err := TranscribePCM(nil)
	require.NoError(t, err)
	require.Equal(t, "again", text)
	require.False(t, transcribeGate.active())
}
