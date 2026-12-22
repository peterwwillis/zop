package tts

import (
	"context"
	"io"

	"github.com/peterwwillis/zop/internal/config"
)

// Speaker is the interface for text-to-speech output.
type Speaker interface {
	// Speak converts text to speech and plays it.
	Speak(ctx context.Context, text string) error
	// SetSpeed sets the speech speed (1.0 is normal).
	SetSpeed(speed float32)
	// Wait waits for all queued audio to finish playing.
	Wait() error
	// Close releases resources.
	Close() error
}

// AudioStreamer is an optional interface implemented by Speakers that
// support streaming raw audio to an io.Writer instead of playing locally.
type AudioStreamer interface {
	// StreamAudio synthesizes text and writes raw little-endian float32 PCM
	// samples to w. It returns the sample rate (Hz) of the audio. The caller
	// is responsible for handling the audio data (e.g., encoding, streaming).
	// If w also implements http.Flusher, chunks are flushed promptly.
	StreamAudio(ctx context.Context, text string, w io.Writer) (sampleRate int, err error)
}

// Stopper is an optional interface implemented by Speakers that can discard
// audio which was synthesized but not yet played (e.g. to stop mid-utterance
// without waiting for the whole queue). It is additive: Speak/Wait/Close keep
// their meaning, and callers must type assert to use it.
type Stopper interface {
	// Stop discards queued playback. The speaker stays usable.
	Stop()
}

// StopPlayback discards already-queued audio when speaker supports it.
// It reports whether the speaker implemented Stopper.
func StopPlayback(speaker Speaker) bool {
	if speaker == nil {
		return false
	}
	stopper, ok := speaker.(Stopper)
	if !ok {
		return false
	}
	stopper.Stop()
	return true
}

// SampleRateAware is an optional interface implemented by Speakers that can
// report the sample rate of the PCM they stream before synthesis starts.
// StreamAudio only returns the rate once the whole utterance has been written,
// which is too late for a caller that must configure an encoder up front.
type SampleRateAware interface {
	// SampleRate returns the sample rate (Hz) used for streamed audio, or 0
	// when it cannot be known before synthesis starts.
	SampleRate() int
}

// SampleRateOf reports the rate speaker will stream at, or 0 when the speaker
// cannot tell before synthesis starts (or is nil).
func SampleRateOf(speaker Speaker) int {
	if speaker == nil {
		return 0
	}
	if aware, ok := speaker.(SampleRateAware); ok {
		return aware.SampleRate()
	}
	return 0
}

// NewSpeaker returns a new Speaker instance if the "tts" build tag is set.
// Otherwise it returns a stub that does nothing.
func NewSpeaker(cfg config.TTSConfig) (Speaker, error) {
	return newSpeaker(cfg)
}

// IsBuiltIn reports whether TTS support was compiled into the binary.
func IsBuiltIn() bool { return isBuiltIn() }

// DownloadProgress is a callback for model download progress.
type DownloadProgress func(string)
