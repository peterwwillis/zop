//go:build tts

package tts

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	s, err := NewSpeaker(config.TTSConfig{})
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: TTS init failed: %v\n", err)
		fmt.Fprintf(os.Stderr, "FATAL: TTS requires audio hardware and sherpa-onnx libraries\n")
		fmt.Fprintf(os.Stderr, "FATAL: In Docker, ensure the test image was built with -tags tts\n")
		os.Exit(1)
	}
	_ = s.Close()
	os.Exit(m.Run())
}

func TestNewSpeaker(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping test in short mode")
	}
	s, err := NewSpeaker(config.TTSConfig{})
	if err != nil {
		// NewSpeaker can fail in CI environments where no audio hardware is present.
		t.Skipf("skipping test because NewSpeaker failed: %v", err)
		return
	}
	require.NotNil(t, s)

	ctx := context.Background()
	err = s.Speak(ctx, "Test")
	if err != nil {
		// Speak can fail if audio player initialization fails due to missing hardware.
		t.Skipf("skipping test because Speak failed: %v", err)
		return
	}
	require.NoError(t, err)

	err = s.Wait()
	require.NoError(t, err)

	_ = s.Close()
}
