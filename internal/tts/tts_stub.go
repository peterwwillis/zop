//go:build !tts

package tts

import (
	"context"
	"fmt"
	"io"

	"github.com/peterwwillis/zop/internal/config"
)

type stubSpeaker struct{}

func (s *stubSpeaker) Speak(ctx context.Context, text string) error {
	return fmt.Errorf("voice output is not enabled (build with -tags tts)")
}

func (s *stubSpeaker) SetSpeed(speed float32) {}

func (s *stubSpeaker) Wait() error {
	return nil
}

func (s *stubSpeaker) Close() error {
	return nil
}

func (s *stubSpeaker) StreamAudio(ctx context.Context, text string, w io.Writer) (int, error) {
	return 0, fmt.Errorf("voice output is not enabled (build with -tags tts)")
}

func newSpeaker(cfg config.TTSConfig) (Speaker, error) {
	return &stubSpeaker{}, nil
}

func isBuiltIn() bool { return false }
