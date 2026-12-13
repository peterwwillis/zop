package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/tts"
)

// fakeSpeaker is a Speaker with no engine behind it. It exists to check that
// TTSStatus/TTSSampleRate do not treat any non-nil speaker as working TTS.
type fakeSpeaker struct {
	rate int
}

func (f *fakeSpeaker) Speak(ctx context.Context, text string) error { return nil }

func (f *fakeSpeaker) SetSpeed(speed float32) {}

func (f *fakeSpeaker) Wait() error { return nil }

func (f *fakeSpeaker) Close() error { return nil }

func (f *fakeSpeaker) SampleRate() int { return f.rate }

// plainSpeaker is a fakeSpeaker that does NOT implement tts.SampleRateAware.
type plainSpeaker struct{}

func (p *plainSpeaker) Speak(ctx context.Context, text string) error { return nil }

func (p *plainSpeaker) SetSpeed(speed float32) {}

func (p *plainSpeaker) Wait() error { return nil }

func (p *plainSpeaker) Close() error { return nil }

// newTTSController builds a controller and installs speaker, bypassing
// tts.NewSpeaker (which needs the real engine and a downloaded model).
func newTTSController(t *testing.T, speaker tts.Speaker) *Controller {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	configPath := filepath.Join(t.TempDir(), "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	ctrl, err := NewController(configPath, "mobile", "", WithTTS(false))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ctrl.Close() })

	ctrl.mu.Lock()
	ctrl.speaker = speaker
	ctrl.mu.Unlock()
	return ctrl
}

// TTSStatus must follow the build, not just the presence of a speaker: builds
// without the "tts" tag install a stub speaker that does nothing
// (ding-f17d85db).
func TestControllerTTSStatusRequiresCompiledEngine(t *testing.T) {
	ctrl := newTTSController(t, &fakeSpeaker{rate: 44100})

	available, _, speed, prebufferMS := ctrl.TTSStatus()
	require.Equal(t, tts.IsBuiltIn(), available,
		"availability must follow the build, not just a non-nil speaker")
	require.Equal(t, float32(1.0), speed, "default speed must be 1.0")
	require.GreaterOrEqual(t, prebufferMS, 0, "prebuffer comes from the config template")
}

// TTSSampleRate must report the engine's real rate when the engine is compiled
// in, and 0 otherwise: the web UI uses it to configure its encoder instead of
// assuming 22050 Hz.
func TestControllerTTSSampleRate(t *testing.T) {
	ctrl := newTTSController(t, &fakeSpeaker{rate: 44100})

	if tts.IsBuiltIn() {
		require.Equal(t, 44100, ctrl.TTSSampleRate())
		return
	}
	require.Zero(t, ctrl.TTSSampleRate(), "without the tts tag nothing can stream audio")
}

// A speaker that cannot report its rate must yield 0, never a guess.
func TestControllerTTSSampleRateUnknown(t *testing.T) {
	if !tts.IsBuiltIn() {
		t.Skip("engine not compiled in; the gate always reports 0 in this build")
	}
	ctrl := newTTSController(t, &plainSpeaker{})
	require.Zero(t, ctrl.TTSSampleRate())
}

// No speaker at all is still unavailable.
func TestControllerTTSStatusWithoutSpeaker(t *testing.T) {
	ctrl := newTTSController(t, nil)

	available, _, speed, _ := ctrl.TTSStatus()
	require.False(t, available)
	require.Equal(t, float32(1.0), speed)
	require.Zero(t, ctrl.TTSSampleRate())
}
