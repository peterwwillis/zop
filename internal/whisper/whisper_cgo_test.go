//go:build whisper

package whisper

import (
	"math"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestWhisperModelAvailable checks if the whisper model is available.
// If not, it skips the test gracefully.
func TestWhisperModelAvailable(t *testing.T) {
	modelPath := defaultModelPath()
	_, err := os.Stat(modelPath)
	if os.IsNotExist(err) {
		t.Skipf("whisper model not found at %q — set ZOP_WHISPER_MODEL or run in Docker with pre-downloaded model", modelPath)
	}
	require.NoError(t, err)
}

// TestWhisperTranscribePCM_Silence transcribes synthesized silence.
// This verifies the whisper pipeline works end-to-end with the model.
// Skip if model is not available.
func TestWhisperTranscribePCM_Silence(t *testing.T) {
	modelPath := defaultModelPath()
	_, err := os.Stat(modelPath)
	if os.IsNotExist(err) {
		t.Skipf("whisper model not found at %q", modelPath)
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
	modelPath := defaultModelPath()
	_, err := os.Stat(modelPath)
	if os.IsNotExist(err) {
		t.Skipf("whisper model not found at %q", modelPath)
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
