//go:build tts

package tts

import (
	"context"
	"sync"
	"time"
	"unsafe"

	"github.com/gen2brain/malgo"
)

const (
	// maxQueuedAudio bounds how much PCM may be buffered ahead of playback.
	// Synthesis is faster than realtime, so without this bound a long
	// utterance is buffered in RAM in full (~10 MB per minute at 44.1 kHz).
	maxQueuedAudio = 5 * time.Second

	// playbackStallTimeout is how long Wait tolerates no progress at all in
	// the queued sample count before giving up.
	playbackStallTimeout = 60 * time.Second

	// hardwareDrainDelay covers audio still sitting in the device buffer
	// after the callback has consumed the last sample.
	hardwareDrainDelay = 100 * time.Millisecond

	// backlogPollInterval is how often the backlog is re-checked while
	// waiting for playback to catch up.
	backlogPollInterval = 5 * time.Millisecond
)

// pcmQueue is the backlog of synthesized PCM waiting for the audio device
// callback. It is separate from audioPlayer so its bookkeeping (bounded
// backlog, flush, drain wait) can be tested without audio hardware.
type pcmQueue struct {
	mu         sync.Mutex
	chunks     [][]float32
	pending    int64
	sampleRate int
}

func newPCMQueue(sampleRate int) *pcmQueue {
	return &pcmQueue{sampleRate: sampleRate}
}

// SampleRate reports the rate the queued samples play at.
func (q *pcmQueue) SampleRate() int { return q.sampleRate }

// Enqueue appends samples to the backlog.
func (q *pcmQueue) Enqueue(samples []float32) {
	if len(samples) == 0 {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.chunks = append(q.chunks, samples)
	q.pending += int64(len(samples))
}

// Pending reports how many samples are queued but not yet handed to the
// audio device.
func (q *pcmQueue) Pending() int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.pending
}

// PendingDuration reports the backlog as playback time.
func (q *pcmQueue) PendingDuration() time.Duration {
	return q.durationOf(q.Pending())
}

// durationOf converts a sample count to playback time at the queue's rate.
func (q *pcmQueue) durationOf(samples int64) time.Duration {
	if q.sampleRate <= 0 || samples <= 0 {
		return 0
	}
	return time.Duration(samples) * time.Second / time.Duration(q.sampleRate)
}

// samplesOf converts a playback duration to a sample count at the queue's
// rate.
func (q *pcmQueue) samplesOf(d time.Duration) int64 {
	if q.sampleRate <= 0 || d <= 0 {
		return 0
	}
	return int64(q.sampleRate) * int64(d) / int64(time.Second)
}

// WaitBacklog blocks until the backlog is at most max of playback time, or
// ctx is done. It is the synthesis-side backpressure: a caller that outruns
// playback sleeps here instead of growing the backlog without bound. A
// non-positive max (or an unknown sample rate) disables the wait.
func (q *pcmQueue) WaitBacklog(ctx context.Context, max time.Duration) error {
	limit := q.samplesOf(max)
	if limit <= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ticker := time.NewTicker(backlogPollInterval)
	defer ticker.Stop()
	for {
		if q.Pending() <= limit {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Flush drops everything queued but not yet played.
func (q *pcmQueue) Flush() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.chunks = nil
	q.pending = 0
}

// Fill copies queued samples into out, padding the rest with silence. It runs
// in the audio device callback.
func (q *pcmQueue) Fill(out []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.fillLocked(out)
}

func (q *pcmQueue) fillLocked(out []byte) {
	// ALWAYS clear out (silence)
	for i := range out {
		out[i] = 0
	}

	if len(q.chunks) == 0 {
		return
	}

	totalBytesNeeded := uint32(len(out))
	var bytesWritten uint32

	for bytesWritten < totalBytesNeeded && len(q.chunks) > 0 {
		current := q.chunks[0]
		bytesInCurrent := uint32(len(current) * 4)

		toCopy := totalBytesNeeded - bytesWritten
		if bytesInCurrent < toCopy {
			toCopy = bytesInCurrent
		}

		if toCopy == 0 {
			break
		}

		src := unsafe.Slice((*byte)(unsafe.Pointer(&current[0])), len(current)*4)
		copy(out[bytesWritten:], src[:toCopy])

		bytesWritten += toCopy
		q.pending -= int64(toCopy / 4)

		if toCopy == bytesInCurrent {
			q.chunks = q.chunks[1:]
		} else {
			samplesConsumed := toCopy / 4
			q.chunks[0] = current[samplesConsumed:]
		}
	}
}

// WaitDrained blocks until every queued sample has been handed to the audio
// device. A fixed overall cap gives up mid-playback for long utterances (mic
// feedback risk), so instead it only gives up when playback appears STALLED:
// no progress in the queued sample count for stallTimeout.
func (q *pcmQueue) WaitDrained(stallTimeout time.Duration) {
	var lastRemaining int64 = -1
	lastProgress := time.Now()
	for {
		pending := q.Pending()
		if pending == 0 {
			return
		}
		if pending != lastRemaining {
			lastRemaining = pending
			lastProgress = time.Now()
		} else if time.Since(lastProgress) > stallTimeout {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// playbackSink is the audio output used by cgoSpeaker. *audioPlayer is the
// real device; tests substitute a fake to exercise backpressure and the
// close-path locking without audio hardware.
type playbackSink interface {
	Play(samples []float32)
	WaitBacklog(ctx context.Context, max time.Duration) error
	SampleRate() int
	Stop()
	Wait()
	Close() error
}

// audioPlayer plays queued PCM on the default playback device.
type audioPlayer struct {
	mctx   *malgo.AllocatedContext
	device *malgo.Device
	queue  *pcmQueue
}

func newAudioPlayer(sampleRate int) (*audioPlayer, error) {
	mctx, err := malgo.InitContext(nil, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil, err
	}

	p := &audioPlayer{
		mctx:  mctx,
		queue: newPCMQueue(sampleRate),
	}

	cfg := malgo.DefaultDeviceConfig(malgo.Playback)
	cfg.Playback.Format = malgo.FormatF32
	cfg.Playback.Channels = 1
	cfg.SampleRate = uint32(sampleRate)
	cfg.Alsa.NoMMap = 1

	device, err := malgo.InitDevice(mctx.Context, cfg, malgo.DeviceCallbacks{
		Data: func(pOutput, pInput []byte, frameCount uint32) {
			p.queue.Fill(pOutput)
		},
	})
	if err != nil {
		_ = mctx.Uninit()
		mctx.Free()
		return nil, err
	}
	p.device = device

	if err := device.Start(); err != nil {
		device.Uninit()
		_ = mctx.Uninit()
		mctx.Free()
		return nil, err
	}

	return p, nil
}

// SampleRate reports the rate of the audio this player was created for.
func (p *audioPlayer) SampleRate() int { return p.queue.SampleRate() }

func (p *audioPlayer) Play(samples []float32) { p.queue.Enqueue(samples) }

// WaitBacklog blocks until at most max of audio is buffered ahead of playback.
func (p *audioPlayer) WaitBacklog(ctx context.Context, max time.Duration) error {
	return p.queue.WaitBacklog(ctx, max)
}

// Stop discards audio that was queued but not yet played.
func (p *audioPlayer) Stop() { p.queue.Flush() }

func (p *audioPlayer) Wait() {
	// 1. Wait until queue is empty and all samples have been processed by the callback.
	p.queue.WaitDrained(playbackStallTimeout)

	// 2. Hardware Buffer Drain
	// Even after the callback processes the last sample, there is still audio in the
	// hardware buffer. We MUST wait for this to finish to avoid the mic catching it.
	time.Sleep(hardwareDrainDelay)
}

func (p *audioPlayer) Close() error {
	p.Wait()
	if p.device != nil {
		p.device.Uninit()
		p.device = nil
	}
	if p.mctx != nil {
		_ = p.mctx.Uninit()
		p.mctx.Free()
		p.mctx = nil
	}
	return nil
}
