//go:build tts

package tts

/*
#cgo CFLAGS: -I${SRCDIR}/_lib/include
#cgo LDFLAGS: -L${SRCDIR}/_lib/build/lib -lsherpa-onnx-c-api -lsherpa-onnx-core -lsherpa-onnx-kaldifst-core -lsherpa-onnx-fst -lsherpa-onnx-fstfar -lkaldi-decoder-core -lssentencepiece_core -lkaldi-native-fbank-core -lpiper_phonemize -lespeak-ng -lucd -lonnxruntime -lstdc++ -lm
#cgo linux LDFLAGS: -fopenmp
#include <stdlib.h>
#include <string.h>
#include "c-api.h"
*/
import "C"

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/peterwwillis/zop/internal/config"
)

const (
	defaultModelURL = "https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models/vits-piper-en_US-amy-low.tar.bz2"
	modelName       = "vits-piper-en_US-amy-low"
)

type cgoSpeaker struct {
	tts              *C.SherpaOnnxOfflineTts
	player           playbackSink
	speed            float32
	sanitizeMarkdown bool
	chunkSize        int
	// closed is set by Close so a Speak in flight cannot create a new audio
	// player (and leak it) after the speaker was torn down.
	closed bool
	mu     sync.Mutex
	// speakMu serializes whole Speak/StreamAudio calls so concurrent calls
	// cannot interleave audio chunks audibly (M17).
	speakMu sync.Mutex
}

func newSpeaker(cfg config.TTSConfig) (Speaker, error) {
	modelPath := defaultModelPath()

	// Override defaults if provided in config
	url := defaultModelURL
	if cfg.ModelURL != "" {
		url = cfg.ModelURL
	}
	name := modelName
	if cfg.ModelName != "" {
		name = cfg.ModelName
	}
	piperModel := "en_US-amy-low.onnx"
	if cfg.PiperModel != "" {
		piperModel = cfg.PiperModel
	}

	if err := ensureModel(modelPath, url, name); err != nil {
		return nil, fmt.Errorf("ensuring model: %w", err)
	}

	// Configuration for sherpa-onnx
	var cConfig C.SherpaOnnxOfflineTtsConfig
	C.memset(unsafe.Pointer(&cConfig), 0, C.sizeof_SherpaOnnxOfflineTtsConfig)

	modelDir := filepath.Join(modelPath, name)

	cModel := C.CString(filepath.Join(modelDir, piperModel))
	defer C.free(unsafe.Pointer(cModel))
	cTokens := C.CString(filepath.Join(modelDir, "tokens.txt"))
	defer C.free(unsafe.Pointer(cTokens))
	cDataDir := C.CString(filepath.Join(modelDir, "espeak-ng-data"))
	defer C.free(unsafe.Pointer(cDataDir))

	cConfig.model.vits.model = cModel
	cConfig.model.vits.tokens = cTokens
	cConfig.model.vits.data_dir = cDataDir
	cConfig.model.num_threads = 1
	cConfig.model.debug = 0

	provider := "cpu"
	if cfg.Provider != "" {
		provider = cfg.Provider
	}
	cProvider := C.CString(provider)
	defer C.free(unsafe.Pointer(cProvider))
	cConfig.model.provider = cProvider

	tts := C.SherpaOnnxCreateOfflineTts(&cConfig)
	if tts == nil {
		return nil, fmt.Errorf("failed to create sherpa-onnx TTS instance")
	}

	speed := float32(1.0)
	if cfg.Speed > 0 {
		speed = cfg.Speed
	}

	// Chunking is enabled by default so arbitrarily long texts do not hit a
	// single synthesis call; matches the documented default (M15).
	chunkSize := cfg.ChunkSize
	if chunkSize <= 0 {
		chunkSize = defaultChunkSize
	}

	return &cgoSpeaker{
		tts:              tts,
		speed:            speed,
		sanitizeMarkdown: cfg.SanitizeMarkdownEnabled(),
		chunkSize:        chunkSize,
	}, nil
}

func (s *cgoSpeaker) SetSpeed(speed float32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if speed > 0 {
		s.speed = speed
	}
}

func (s *cgoSpeaker) Speak(ctx context.Context, text string) error {
	if text == "" {
		return nil
	}

	// Serialize whole utterances; per-chunk locking alone lets concurrent
	// Speak calls interleave chunks audibly (M17).
	s.speakMu.Lock()
	defer s.speakMu.Unlock()

	s.mu.Lock()
	closed := s.closed
	speed := s.speed
	doSanitize := s.sanitizeMarkdown
	chunkSize := s.chunkSize
	s.mu.Unlock()
	if closed {
		return fmt.Errorf("speaker is closed")
	}

	if doSanitize {
		text = sanitizeMarkdown(text)
	}

	chunks := splitIntoChunks(text, chunkSize)

	return s.speakChunks(ctx, chunks, func(chunk string) error {
		if os.Getenv("ZOP_DEBUG_TTS") == "1" {
			fmt.Fprintf(os.Stderr, "[zop] tts: generating audio for chunk (%d chars) at speed %.2f...\n", len(chunk), speed)
		}
		return s.speakChunk(chunk, speed)
	})
}

// speakChunks synthesizes and plays chunks in order. Between chunks it waits
// for playback to catch up, so synthesis cannot buffer a whole utterance.
// synth is a parameter so the ordering/throttling logic can be tested without
// a synthesis engine or audio hardware.
func (s *cgoSpeaker) speakChunks(ctx context.Context, chunks []string, synth func(chunk string) error) error {
	for i, chunk := range chunks {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		if chunk == "" {
			continue
		}

		// Backpressure: synthesis runs faster than realtime, so wait for
		// playback to catch up instead of buffering the whole utterance.
		// Done before synthesizing (not after) so the last chunk does not
		// delay Speak's return.
		if i > 0 {
			if err := s.waitForPlaybackRoom(ctx); err != nil {
				return err
			}
		}

		if err := synth(chunk); err != nil {
			return err
		}
	}

	return nil
}

// waitForPlaybackRoom blocks until the buffered audio is at most
// maxQueuedAudio, so synthesis cannot grow the playback queue without bound.
func (s *cgoSpeaker) waitForPlaybackRoom(ctx context.Context) error {
	s.mu.Lock()
	player := s.player
	s.mu.Unlock()
	if player == nil {
		return nil
	}
	return player.WaitBacklog(ctx, maxQueuedAudio)
}

func (s *cgoSpeaker) speakChunk(text string, speed float32) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return fmt.Errorf("speaker is closed")
	}

	samples, sampleRate, err := s.generateChunk(text, speed)
	if err != nil {
		return err
	}
	if len(samples) == 0 {
		return nil
	}

	if os.Getenv("ZOP_DEBUG_TTS") == "1" {
		fmt.Fprintf(os.Stderr, "[zop] tts: generated %d samples, sample rate: %d\n", len(samples), sampleRate)
	}

	if s.player == nil || s.player.SampleRate() != sampleRate {
		if s.player != nil {
			s.player.Close()
			s.player = nil
		}
		player, err := newAudioPlayer(sampleRate)
		if err != nil {
			return fmt.Errorf("failed to create audio player: %w", err)
		}
		s.player = player
	}

	s.player.Play(samples)

	return nil
}

// generateChunk calls the sherpa-onnx C API to synthesize a single text chunk.
// It must be called with s.mu held.
func (s *cgoSpeaker) generateChunk(text string, speed float32) ([]float32, int, error) {
	if s.tts == nil {
		return nil, 0, fmt.Errorf("speaker is closed")
	}
	cText := C.CString(text)
	defer C.free(unsafe.Pointer(cText))

	audio := C.SherpaOnnxOfflineTtsGenerate(s.tts, cText, 0, C.float(speed))
	if audio == nil {
		return nil, 0, fmt.Errorf("failed to generate audio")
	}
	defer C.SherpaOnnxDestroyOfflineTtsGeneratedAudio(audio)

	n := int(audio.n)
	if n == 0 {
		return nil, 0, nil
	}

	samples := (*[1 << 30]float32)(unsafe.Pointer(audio.samples))[:n:n]

	goSamples := make([]float32, n)
	copy(goSamples, samples)

	sampleRate := int(audio.sample_rate)

	return goSamples, sampleRate, nil
}

func (s *cgoSpeaker) StreamAudio(ctx context.Context, text string, w io.Writer) (int, error) {
	if text == "" {
		return 0, nil
	}

	s.speakMu.Lock()
	defer s.speakMu.Unlock()

	s.mu.Lock()
	closed := s.closed
	speed := s.speed
	doSanitize := s.sanitizeMarkdown
	chunkSize := s.chunkSize
	s.mu.Unlock()
	if closed {
		return 0, fmt.Errorf("speaker is closed")
	}

	if doSanitize {
		text = sanitizeMarkdown(text)
	}

	chunks := splitIntoChunks(text, chunkSize)

	var firstSampleRate int
	for i, chunk := range chunks {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		default:
		}

		if chunk == "" {
			continue
		}

		if os.Getenv("ZOP_DEBUG_TTS") == "1" {
			fmt.Fprintf(os.Stderr, "[zop] tts: streaming chunk %d (%d chars) at speed %.2f...\n", i+1, len(chunk), speed)
		}

		s.mu.Lock()
		samples, sampleRate, err := s.generateChunk(chunk, speed)
		s.mu.Unlock()
		if err != nil {
			return 0, fmt.Errorf("generating chunk %d: %w", i+1, err)
		}

		if len(samples) == 0 {
			continue
		}

		if firstSampleRate == 0 {
			firstSampleRate = sampleRate
		} else if sampleRate != firstSampleRate {
			// TODO: If this error is observed in practice, implement basic
			// resampling (e.g., linear interpolation) to handle differing
			// sample rates between chunks. For now we fail fast.
			return 0, fmt.Errorf("sample rate mismatch: chunk %d has %d Hz, expected %d Hz", i+1, sampleRate, firstSampleRate)
		}

		// Write little-endian float32 bytes directly
		// float32 is 4 bytes; safe to view as byte slice
		buf := unsafe.Slice((*byte)(unsafe.Pointer(&samples[0])), len(samples)*4)
		_, err = w.Write(buf)
		if err != nil {
			return 0, fmt.Errorf("writing chunk %d: %w", i+1, err)
		}

		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}

	return firstSampleRate, nil
}

// SampleRate reports the sample rate of the model's PCM output. It implements
// SampleRateAware so a caller (the web UI encoder) can configure itself before
// StreamAudio starts writing. Returns 0 when the speaker is closed.
func (s *cgoSpeaker) SampleRate() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tts == nil {
		return 0
	}
	return int(C.SherpaOnnxOfflineTtsSampleRate(s.tts))
}

func (s *cgoSpeaker) Wait() error {
	// Wait on the active player and re-check whether it was swapped (a
	// sample-rate change replaces the player mid-utterance); otherwise we
	// could return while a newly created player is still playing (M15).
	for {
		s.mu.Lock()
		player := s.player
		s.mu.Unlock()
		if player == nil {
			return nil
		}
		player.Wait()

		s.mu.Lock()
		current := s.player
		s.mu.Unlock()
		if current == player {
			return nil
		}
	}
}

// Stop discards audio that has been synthesized but not yet played, leaving
// the speaker usable. It implements Stopper.
func (s *cgoSpeaker) Stop() {
	s.mu.Lock()
	player := s.player
	s.mu.Unlock()
	if player != nil {
		player.Stop()
	}
}

// Close releases the audio device and the synthesis engine. The long playback
// drain (up to a minute for a long utterance) happens AFTER the mutex is
// released, so SetSpeed/Speak/StreamAudio/Wait and a second Close are not
// blocked behind it. Close is idempotent: the first call detaches the player
// and engine, later calls find nothing to do.
func (s *cgoSpeaker) Close() error {
	s.mu.Lock()
	player := s.player
	s.player = nil
	engine := s.tts
	s.tts = nil
	s.closed = true
	s.mu.Unlock()

	if player != nil {
		_ = player.Close()
	}
	if engine != nil {
		C.SherpaOnnxDestroyOfflineTts(engine)
	}
	return nil
}

func isBuiltIn() bool { return true }

func defaultModelPath() string {
	if p := os.Getenv("ZOP_TTS_MODEL"); p != "" {
		return p
	}
	if cacheDir, err := os.UserCacheDir(); err == nil {
		return filepath.Join(cacheDir, "zop", "tts")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "zop-tts"
	}
	return filepath.Join(home, ".local", "share", "zop", "tts")
}

// downloadHTTPTimeout bounds model archive downloads so a stalled connection
// cannot hang speaker initialization indefinitely.
const downloadHTTPTimeout = 30 * time.Minute

func ensureModel(path, url, name string) error {
	if _, err := os.Stat(filepath.Join(path, name)); err == nil {
		return nil // already present
	}

	fmt.Fprintf(os.Stderr, "[zop] TTS model not found at %q – downloading from %s …\n", path, url)

	if err := os.MkdirAll(path, 0700); err != nil {
		return fmt.Errorf("creating model directory: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), downloadHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("downloading model: %w", err)
	}
	client := &http.Client{Timeout: downloadHTTPTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("downloading model: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading model: HTTP %d from %s", resp.StatusCode, url)
	}

	if err := installModelArchive(resp.Body, path); err != nil {
		return fmt.Errorf("installing model: %w", err)
	}
	return nil
}

// installModelArchive extracts a tar.bz2 archive into a temporary staging
// directory and moves the extracted entries into path only after a successful
// extraction. An interrupted download/extraction therefore cannot leave a
// half-populated directory that the existence check would treat as a
// complete install.
func installModelArchive(archive io.Reader, path string) error {
	return installFromTar(bzip2.NewReader(archive), path)
}

// installFromTar stages and installs an uncompressed tar stream.
func installFromTar(r io.Reader, path string) error {
	tmpDir, err := os.MkdirTemp(path, ".download-")
	if err != nil {
		return fmt.Errorf("creating staging directory: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	if err := extractTar(r, tmpDir); err != nil {
		return fmt.Errorf("extracting model: %w", err)
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return fmt.Errorf("reading staged extraction: %w", err)
	}
	for _, entry := range entries {
		dst := filepath.Join(path, entry.Name())
		// Replace any stale partial copy of this entry from earlier runs.
		if err := os.RemoveAll(dst); err != nil {
			return fmt.Errorf("replacing %q: %w", entry.Name(), err)
		}
		if err := os.Rename(filepath.Join(tmpDir, entry.Name()), dst); err != nil {
			return fmt.Errorf("installing %q: %w", entry.Name(), err)
		}
	}

	return nil
}
func extractTarBz2(r io.Reader, dest string) error {
	return extractTar(bzip2.NewReader(r), dest)
}

// safeJoinIn joins name onto dest and verifies the result stays inside dest.
// It rejects empty names, absolute paths, and any traversal ("..") that would
// escape the destination directory (Zip Slip).
func safeJoinIn(dest, name string) (string, error) {
	cleanDest := filepath.Clean(dest)
	if name == "" || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("invalid tar entry name %q", name)
	}
	if strings.HasPrefix(name, "/") {
		return "", fmt.Errorf("tar entry %q escapes destination directory", name)
	}
	target := filepath.Join(cleanDest, filepath.FromSlash(name))
	if target != cleanDest && !strings.HasPrefix(target, cleanDest+string(os.PathSeparator)) {
		return "", fmt.Errorf("tar entry %q escapes destination directory", name)
	}
	return target, nil
}

func extractTar(r io.Reader, dest string) error {
	tr := tar.NewReader(r)

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}

		target, err := safeJoinIn(dest, header.Name)
		if err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if target == filepath.Clean(dest) {
				continue
			}
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_RDWR|os.O_TRUNC, os.FileMode(header.Mode))
			if err != nil {
				return err
			}
			// Copy exactly header.Size bytes so a truncated archive surfaces
			// as an error instead of silently writing a short file.
			if _, err := io.CopyN(f, tr, header.Size); err != nil {
				f.Close()
				return fmt.Errorf("reading %q: %w", header.Name, err)
			}
			f.Close()
		default:
			// Skip symlinks, hardlinks, devices etc.; models only need dirs
			// and regular files, and skipping avoids symlink-based escapes.
		}
	}
	return nil
}
