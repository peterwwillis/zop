//go:build tts

package tts

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
)

// The web UI configures its encoder from the engine's sample rate, so the real
// cgo speaker must be able to report it before synthesis starts
// (ding-f17d85db).
func TestSpeakerReportsSampleRate(t *testing.T) {
	speaker, err := NewSpeaker(config.TTSConfig{})
	require.NoError(t, err)
	defer func() { _ = speaker.Close() }()

	rate := SampleRateOf(speaker)
	require.Greater(t, rate, 0, "cgo speaker must report the model's sample rate")
}
