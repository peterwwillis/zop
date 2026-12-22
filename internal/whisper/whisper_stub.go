//go:build !whisper

// Package whisper provides voice-to-text input using Whisper.
// This stub is compiled when the "whisper" build tag is NOT set.
// To enable Whisper support, build with: go build -tags whisper
package whisper

import "errors"

// ErrNotBuiltIn is returned when Whisper support was not compiled in.
var ErrNotBuiltIn = errors.New("whisper support not compiled in (download a whisper-enabled release or rebuild with -tags whisper)")

// ErrTranscriptionInProgress mirrors the tagged build's single-flight guard
// error. The stub never returns it, but callers (the web UI transcribe
// handler) reference it and must compile in both build flavors.
var ErrTranscriptionInProgress = errors.New("transcription already in progress")

// RecordAndTranscribe records audio from the microphone and returns the
// transcribed text.  This stub always returns ErrNotBuiltIn.
func RecordAndTranscribe() (string, error) {
	return RecordAndTranscribeWithProgress(nil)
}

// RecordAndTranscribeWithProgress records audio from the microphone and returns
// the transcribed text. This stub always returns ErrNotBuiltIn.
func RecordAndTranscribeWithProgress(_ func(string)) (string, error) {
	return "", ErrNotBuiltIn
}

// RecordAndTranscribeManualWithProgress records audio from the microphone and
// returns the transcribed text. This stub always returns ErrNotBuiltIn.
func RecordAndTranscribeManualWithProgress(_ func(string)) (string, error) {
	return "", ErrNotBuiltIn
}

// TranscribePCM transcribes pre-recorded PCM audio using Whisper.
// This stub always returns ErrNotBuiltIn.
func TranscribePCM(_ []float32) (string, error) {
	return "", ErrNotBuiltIn
}
