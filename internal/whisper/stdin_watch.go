//go:build whisper

package whisper

import (
	"context"
	"errors"
	"os"
	"time"
)

// stdinWatchPollInterval is how often the Ctrl-D watcher re-arms its read
// deadline to check for capture shutdown.
const stdinWatchPollInterval = 200 * time.Millisecond

// watchStdinEOF stops recording when stdin reaches EOF (Ctrl-D on a
// terminal). It exits on its own once done is closed, using read deadlines
// so it never stays blocked past one poll interval. If deadlines are not
// supported for this handle, the watcher gives up immediately rather than
// risk leaking a blocked reader that would steal input from later
// recordings.
func watchStdinEOF(f *os.File, done <-chan struct{}, stopRecording context.CancelFunc) {
	b := make([]byte, 1)
	for {
		select {
		case <-done:
			return
		default:
		}

		if err := f.SetReadDeadline(time.Now().Add(stdinWatchPollInterval)); err != nil {
			// Cannot poll this handle safely; do not watch it.
			return
		}
		if _, err := f.Read(b); err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				continue // periodic wake-up; check done and re-arm
			}
			// EOF or a real read error: user pressed Ctrl-D.
			stopRecording()
			return
		}
		// Bytes were consumed (e.g. Enter); ignore content, keep watching.
	}
}
