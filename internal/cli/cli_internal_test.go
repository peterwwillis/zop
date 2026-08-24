package cli

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
)

// truncateForDisplay must operate on runes so multi-byte content is never
// split mid-sequence (CODE_REVIEW L: UTF-8 unsafe truncation in chat show).
func TestTruncateForDisplay(t *testing.T) {
	// Short strings pass through untouched.
	assert.Equal(t, "hi", truncateForDisplay("hi", 77))

	// ASCII longer than max is truncated with an ellipsis.
	got := truncateForDisplay(strings.Repeat("a", 100), 77)
	assert.Len(t, got, 80)
	assert.True(t, strings.HasSuffix(got, "..."))

	// Multi-byte runes are never split: output stays valid UTF-8 within the
	// rune budget.
	multi := strings.Repeat("héllo→", 30) // 180 runes, >80 bytes
	got = truncateForDisplay(multi, 77)
	require.True(t, utf8.ValidString(got), "truncated output must be valid UTF-8")
	assert.Len(t, []rune(got), 80)
}

// An explicit `--tts-speed 0` must be honored (resetting the configured
// speed) instead of being swallowed by a truthiness check.
func TestApplyTTSTimingOverrides(t *testing.T) {
	newCmd := func() *cobra.Command {
		c := &cobra.Command{}
		c.Flags().Float32("tts-speed", 0, "")
		c.Flags().Int("tts-delay", 0, "")
		return c
	}

	t.Run("unchanged flags leave config alone", func(t *testing.T) {
		cfg := &config.Config{TTS: config.TTSConfig{Speed: 1.5, SafetyDelayMS: 250}}
		applyTTSTimingOverrides(cfg, newCmd().Flags(), 0, 0)
		assert.Equal(t, float32(1.5), cfg.TTS.Speed)
		assert.Equal(t, 250, cfg.TTS.SafetyDelayMS)
	})

	t.Run("explicit --tts-speed 0 resets speed", func(t *testing.T) {
		cmd := newCmd()
		require.NoError(t, cmd.Flags().Set("tts-speed", "0"))
		cfg := &config.Config{TTS: config.TTSConfig{Speed: 1.5}}
		applyTTSTimingOverrides(cfg, cmd.Flags(), 0, 0)
		assert.Equal(t, float32(0), cfg.TTS.Speed)
	})

	t.Run("nonzero speed and delay apply", func(t *testing.T) {
		cmd := newCmd()
		require.NoError(t, cmd.Flags().Set("tts-speed", "1.2"))
		require.NoError(t, cmd.Flags().Set("tts-delay", "50"))
		cfg := &config.Config{}
		applyTTSTimingOverrides(cfg, cmd.Flags(), 1.2, 50)
		assert.InDelta(t, 1.2, cfg.TTS.Speed, 1e-6)
		assert.Equal(t, 50, cfg.TTS.SafetyDelayMS)
	})
}
