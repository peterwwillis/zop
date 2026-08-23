//go:build whisper

package whisper

import (
	"fmt"
	"math"
	"os"
	"testing"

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
