package webui

// Log assertions need the whole picture.
//
// A test that asserts "this line was logged" makes a claim about ONE line in a
// stream: when it fails, the reason usually sits on the lines around it (the
// real panic value, the call site, the neighbouring error). Reporting only the
// substring the test looked for hides that, so every log assertion in this
// package goes through these helpers and every failure prints the WHOLE
// captured buffer.

import (
	"bytes"
	"log"
	"strings"
	"sync"
	"testing"
	"time"
)

// logSettleTimeout bounds how long logsEventually waits for a capture that
// fills asynchronously (the LogManager drains a stderr pipe in a goroutine).
const logSettleTimeout = 5 * time.Second

// lockedLog is an io.Writer the standard logger can share with background
// goroutines (LogManager's capture goroutine, controller builds) without a
// data race on the buffer.
type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// captureLogs redirects the standard logger into a buffer for the rest of the
// test and returns a reader for everything logged so far. The previous writer
// is restored on cleanup, so a LogManager that replaced stderr earlier (or a
// later test) is not affected.
func captureLogs(t *testing.T) (logs func() string) {
	t.Helper()
	capture := &lockedLog{}
	previous := log.Writer()
	log.SetOutput(capture)
	t.Cleanup(func() { log.SetOutput(previous) })
	return capture.String
}

// logsContain asserts that want appears in the log. why states what line is
// expected and which behaviour depends on it; on failure the whole captured log
// is printed after it.
func logsContain(t *testing.T, logs func() string, want, why string) {
	t.Helper()
	got := logs()
	if !strings.Contains(got, want) {
		failLogAssertion(t, why, "does not contain", want, got)
	}
}

// logsDontContain is the negative form: unwanted must never be logged.
func logsDontContain(t *testing.T, logs func() string, unwanted, why string) {
	t.Helper()
	got := logs()
	if strings.Contains(got, unwanted) {
		failLogAssertion(t, why, "must not contain", unwanted, got)
	}
}

// logsEventually waits until the log holds want, then asserts it with
// logsContain. Use it for captures that are filled by another goroutine; the
// failure message is the same as logsContain's, with the buffer as it stood
// when the wait expired.
func logsEventually(t *testing.T, logs func() string, want, why string) {
	t.Helper()
	deadline := time.Now().Add(logSettleTimeout)
	for !strings.Contains(logs(), want) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	logsContain(t, logs, want, why)
}

// failLogAssertion reports a log assertion failure with the whole buffer.
func failLogAssertion(t *testing.T, why, relation, want, got string) {
	t.Helper()
	t.Fatalf("%s\nlog %s %q.\n--- captured log (%d bytes) ---\n%s\n--- end captured log ---",
		why, relation, want, len(got), got)
}
