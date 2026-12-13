//go:build tts

package tts

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeSink is a playbackSink that records what the speaker asks of it. It
// lets the queue and close-path logic be tested without audio hardware.
type fakeSink struct {
	sampleRate int

	mu           sync.Mutex
	played       [][]float32
	backlogCalls int
	backlogMax   time.Duration
	backlogErr   error
	stopCalls    int
	waitCalls    int
	closeCalls   int

	closeStarted chan struct{}
	release      chan struct{}
}

func (f *fakeSink) Play(samples []float32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.played = append(f.played, samples)
}

func (f *fakeSink) WaitBacklog(ctx context.Context, max time.Duration) error {
	f.mu.Lock()
	f.backlogCalls++
	f.backlogMax = max
	err := f.backlogErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return ctx.Err()
}

func (f *fakeSink) SampleRate() int { return f.sampleRate }

func (f *fakeSink) Stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopCalls++
}

func (f *fakeSink) Wait() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.waitCalls++
}

func (f *fakeSink) Close() error {
	f.mu.Lock()
	f.closeCalls++
	started, release := f.closeStarted, f.release
	f.mu.Unlock()
	if started != nil {
		close(started)
	}
	if release != nil {
		<-release
	}
	return nil
}

func (f *fakeSink) snapshot() (played int, backlogCalls int, stopCalls int, closeCalls int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.played), f.backlogCalls, f.stopCalls, f.closeCalls
}

func TestPCMQueueFillPlaysSamplesInOrderAndPadsSilence(t *testing.T) {
	q := newPCMQueue(1000) // 1 sample == 1 ms
	q.Enqueue([]float32{0.5})
	q.Enqueue([]float32{0.25, 0.25})
	require.EqualValues(t, 3, q.Pending())

	// Half of the first chunk.
	out := make([]byte, 4)
	q.Fill(out)
	require.Equal(t, math.Float32bits(0.5), le32(out))
	require.EqualValues(t, 2, q.Pending())

	// Remaining sample plus the start of the next chunk.
	out = make([]byte, 8)
	q.Fill(out)
	require.Equal(t, math.Float32bits(0.25), le32(out[0:4]))
	require.Equal(t, math.Float32bits(0.25), le32(out[4:8]))
	require.EqualValues(t, 0, q.Pending())

	// Nothing queued: the callback must be silent, not garbage.
	out = make([]byte, 8)
	copy(out, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	q.Fill(out)
	require.Equal(t, make([]byte, 8), out)
}

func le32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func TestPCMQueuePendingDuration(t *testing.T) {
	q := newPCMQueue(1000)
	q.Enqueue(make([]float32, 2500))
	require.Equal(t, 2500*time.Millisecond, q.PendingDuration())

	// An unknown sample rate must not produce a divide-by-zero duration.
	other := newPCMQueue(0)
	other.Enqueue(make([]float32, 10))
	require.Zero(t, other.PendingDuration())
}

func TestPCMQueueWaitBacklogBlocksUntilPlaybackCatchesUp(t *testing.T) {
	q := newPCMQueue(1000)           // 1 sample == 1 ms
	q.Enqueue(make([]float32, 2000)) // 2s of audio queued

	// Nothing drains: a 500ms backlog bound must not be satisfied.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := q.WaitBacklog(ctx, 500*time.Millisecond)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	// Drain 1.5s worth; 500ms remain, which is inside the bound.
	q.Fill(make([]byte, 1500*4))
	require.EqualValues(t, 500, q.Pending())

	start := time.Now()
	require.NoError(t, q.WaitBacklog(context.Background(), 500*time.Millisecond))
	require.Less(t, time.Since(start), time.Second)
}

func TestPCMQueueWaitBacklogDisabled(t *testing.T) {
	q := newPCMQueue(1000)
	q.Enqueue(make([]float32, 10000))

	// No bound requested.
	require.NoError(t, q.WaitBacklog(context.Background(), 0))
	require.NoError(t, q.WaitBacklog(context.Background(), -time.Second))

	// Unknown sample rate cannot be converted to a backlog limit.
	unknown := newPCMQueue(0)
	unknown.Enqueue(make([]float32, 10000))
	require.NoError(t, unknown.WaitBacklog(context.Background(), time.Second))
}

func TestPCMQueueFlushDropsQueuedAudio(t *testing.T) {
	q := newPCMQueue(1000)
	q.Enqueue(make([]float32, 100))
	q.Enqueue(make([]float32, 100))
	require.EqualValues(t, 200, q.Pending())

	q.Flush()
	require.EqualValues(t, 0, q.Pending())

	out := make([]byte, 16)
	for i := range out {
		out[i] = 0x7f
	}
	q.Fill(out)
	require.Equal(t, make([]byte, 16), out)
}

func TestPCMQueueWaitDrained(t *testing.T) {
	// Empty queue: returns immediately.
	q := newPCMQueue(1000)
	start := time.Now()
	q.WaitDrained(10 * time.Second)
	require.Less(t, time.Since(start), time.Second)

	// Playback stalled (nothing consumes): gives up after the stall timeout
	// instead of blocking forever.
	q.Enqueue(make([]float32, 100))
	start = time.Now()
	q.WaitDrained(20 * time.Millisecond)
	elapsed := time.Since(start)
	require.GreaterOrEqual(t, elapsed, 20*time.Millisecond)
	require.Less(t, elapsed, 2*time.Second)
}

func TestSpeakChunksAppliesBackpressureBetweenChunks(t *testing.T) {
	sink := &fakeSink{sampleRate: 1000}
	s := &cgoSpeaker{player: sink, speed: 1}

	var synthCalls []string
	err := s.speakChunks(context.Background(), []string{"a", "", "b", "c"}, func(chunk string) error {
		synthCalls = append(synthCalls, chunk)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b", "c"}, synthCalls)

	// Empty chunks are skipped and the first chunk needs no wait, so two
	// waits happen for three chunks.
	_, backlogCalls, _, _ := sink.snapshot()
	require.Equal(t, 2, backlogCalls)
	sink.mu.Lock()
	require.Equal(t, maxQueuedAudio, sink.backlogMax)
	sink.mu.Unlock()
}

func TestSpeakChunksStopsWhenPlaybackBacklogBlocks(t *testing.T) {
	blocked := errors.New("playback stuck")
	sink := &fakeSink{sampleRate: 1000, backlogErr: blocked}
	s := &cgoSpeaker{player: sink, speed: 1}

	var synthCalls []string
	err := s.speakChunks(context.Background(), []string{"a", "b"}, func(chunk string) error {
		synthCalls = append(synthCalls, chunk)
		return nil
	})
	require.ErrorIs(t, err, blocked)
	require.Equal(t, []string{"a"}, synthCalls, "no synthesis after a blocked wait")
}

func TestSpeakChunksHonoursContextCancellation(t *testing.T) {
	sink := &fakeSink{sampleRate: 1000}
	s := &cgoSpeaker{player: sink, speed: 1}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := s.speakChunks(ctx, []string{"a"}, func(string) error {
		t.Fatal("synthesis must not run with a cancelled context")
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
}

func TestSpeakRejectsClosedSpeaker(t *testing.T) {
	s := &cgoSpeaker{closed: true}
	require.ErrorContains(t, s.Speak(context.Background(), "hello"), "closed")
	_, err := s.StreamAudio(context.Background(), "hello", nopWriter{})
	require.ErrorContains(t, err, "closed")
	require.Zero(t, SampleRateOf(s))
}

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }

func TestCloseDrainsPlaybackOutsideSpeakerMutex(t *testing.T) {
	sink := &fakeSink{
		sampleRate:   1000,
		closeStarted: make(chan struct{}),
		release:      make(chan struct{}),
	}
	s := &cgoSpeaker{player: sink}

	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()

	select {
	case <-sink.closeStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("Close never reached the playback sink")
	}

	// Close is waiting for the drain; other calls must not queue behind it.
	setSpeedDone := make(chan struct{})
	go func() {
		s.SetSpeed(1.5)
		close(setSpeedDone)
	}()
	select {
	case <-setSpeedDone:
	case <-time.After(2 * time.Second):
		t.Fatal("SetSpeed blocked behind Close's playback drain")
	}

	// Speak must report the closed speaker instead of blocking or touching
	// the audio device again.
	speakDone := make(chan error, 1)
	go func() { speakDone <- s.Speak(context.Background(), "hello") }()
	select {
	case err := <-speakDone:
		require.ErrorContains(t, err, "closed")
	case <-time.After(2 * time.Second):
		t.Fatal("Speak blocked behind Close")
	}

	close(sink.release)
	require.NoError(t, <-closed)

	// Idempotent: a second Close finds nothing to drain.
	require.NoError(t, s.Close())
	_, _, _, closeCalls := sink.snapshot()
	require.Equal(t, 1, closeCalls)
}

func TestStopPlayback(t *testing.T) {
	sink := &fakeSink{sampleRate: 1000}
	s := &cgoSpeaker{player: sink, speed: 1}

	require.True(t, StopPlayback(s))
	_, _, stopCalls, _ := sink.snapshot()
	require.Equal(t, 1, stopCalls)

	// A speaker without the optional Stop method is reported as unsupported.
	require.False(t, StopPlayback(plainSpeaker{}))
	require.False(t, StopPlayback(nil))
}

// plainSpeaker implements only the base Speaker interface.
type plainSpeaker struct{}

func (plainSpeaker) Speak(context.Context, string) error { return nil }
func (plainSpeaker) SetSpeed(float32)                    {}
func (plainSpeaker) Wait() error                         { return nil }
func (plainSpeaker) Close() error                        { return nil }

func TestWaitForPlaybackRoomWithoutPlayer(t *testing.T) {
	s := &cgoSpeaker{}
	require.NoError(t, s.waitForPlaybackRoom(context.Background()))
}
