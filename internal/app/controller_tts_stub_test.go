//go:build !tts

package app

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/tts"
)

// Without the "tts" build tag tts.NewSpeaker returns a do-nothing stub, so a
// controller built with WithTTS(true) still has no usable voice output and must
// report TTS as unavailable (ding-f17d85db).
func TestControllerTTSStatusStubBuildReportsUnavailable(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	configPath := filepath.Join(t.TempDir(), "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	ctrl, err := NewController(configPath, "mobile", "", WithTTS(true))
	require.NoError(t, err)
	defer func() { _ = ctrl.Close() }()

	require.False(t, tts.IsBuiltIn(), "this test only runs in a build without -tags tts")

	available, _, _, _ := ctrl.TTSStatus()
	require.False(t, available, "stub speaker must not be reported as available TTS")
	require.Zero(t, ctrl.TTSSampleRate())
}
