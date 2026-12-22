//go:build whisper

package whisper

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestIsTerminalStdinInTests sanity-checks the terminal detection: under
// `go test`, stdin is a pipe or /dev/null, never an interactive terminal.
func TestIsTerminalStdinInTests(t *testing.T) {
	if isTerminalStdin() {
		t.Skip("stdin is a terminal in this environment; skipping")
	}
}

// TestWatchStdinEOFStopsOnEOF verifies the watcher calls stopRecording when
// stdin reaches EOF (the Ctrl-D path).
func TestWatchStdinEOFStopsOnEOF(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	defer close(done) // ensure watcher exits if EOF never arrives

	w.Close() // closing the write end makes reads return EOF immediately
	stopped := make(chan struct{})
	go func() {
		watchStdinEOF(r, done, cancel)
		close(stopped)
	}()

	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not exit on EOF")
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("stopRecording was not called on EOF")
	}
}

// TestWatchStdinEOFExitsOnDone verifies the watcher exits promptly - without
// stopping the recording - when capture ends. This is the regression test for
// the per-recording goroutine leak: the old watcher blocked forever on read.
func TestWatchStdinEOFExitsOnDone(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		watchStdinEOF(r, done, cancel)
		close(stopped)
	}()

	// Keep the pipe open; signal shutdown.
	close(done)

	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not exit after done was closed (leak)")
	}
	select {
	case <-ctx.Done():
		t.Fatal("stopRecording must not be called on clean shutdown")
	default:
	}
}

// TestWatchStdinEOFKeepsWatchingUntilDone verifies that ordinary input does
// not stop the recording and the watcher keeps polling until done.
func TestWatchStdinEOFKeepsWatchingUntilDone(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		time.Sleep(300 * time.Millisecond)
		close(done)
	}()
	stopped := make(chan struct{})
	go func() {
		watchStdinEOF(r, done, cancel)
		close(stopped)
	}()

	// Write plain bytes (not EOF); watcher must consume and keep watching.
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}

	select {
	case <-stopped:
		select {
		case <-ctx.Done():
			t.Fatal("recording was stopped by non-EOF input")
		default:
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not exit after done")
	}
}
