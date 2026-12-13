package webui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// newTestLogManager builds a LogManager whose log file lives in t.TempDir().
func newTestLogManager(t *testing.T) (*LogManager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "zop.log")
	lm, err := NewLogManager(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lm.Close() })
	return lm, path
}

// writeLines writes count complete lines of a fixed, recognisable shape.
func writeLines(t *testing.T, lm *LogManager, count, width int) {
	t.Helper()
	var sb strings.Builder
	for i := 0; i < count; i++ {
		fmt.Fprintf(&sb, "line-%05d %s\n", i, strings.Repeat("x", width))
	}
	_, err := lm.Write([]byte(sb.String()))
	require.NoError(t, err)
}

// ── bounded tail read ─────────────────────────────────────────────────

// A file much larger than the read window must still return exactly the last
// n lines: the window is a byte bound, not a whole-file read.
func TestReadLogFileTailReadsOnlyTailWindow(t *testing.T) {
	lm, path := newTestLogManager(t)

	const total = 10000
	writeLines(t, lm, total, 100)

	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Greater(t, info.Size(), defaultLogFileTailBytes,
		"file must be bigger than the read window for this test to mean anything")

	got := lm.ReadLogFileTail(1000)
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	require.Len(t, lines, 1000, "must return exactly the requested number of lines")

	// Last 1000 lines, in write order.
	for i, line := range lines {
		wantPrefix := fmt.Sprintf("line-%05d ", total-1000+i)
		require.True(t, strings.HasPrefix(line, wantPrefix), "line %d = %.20q, want prefix %q", i, line, wantPrefix)
	}
	// Everything before the window is absent.
	require.NotContains(t, got, fmt.Sprintf("line-%05d ", total-1001))
	require.NotContains(t, got, "line-00000 ")
}

// A small file is returned whole, with no leading partial line and no extra
// blank line at the end.
func TestReadLogFileTailSmallFile(t *testing.T) {
	lm, _ := newTestLogManager(t)
	writeLines(t, lm, 5, 0)

	got := lm.ReadLogFileTail(1000)
	// Exactly the lines that exist, single trailing newline, no blank line.
	require.True(t, strings.HasSuffix(got,
		"line-00000 \nline-00001 \nline-00002 \nline-00003 \nline-00004 \n"), "got %q", got)
	require.False(t, strings.HasSuffix(got, "\n\n"), "no blank line at the end: %q", got)
}

// Only the trailing n lines are kept even when the window holds more.
func TestReadLogFileTailTrimsToN(t *testing.T) {
	lm, _ := newTestLogManager(t)
	writeLines(t, lm, 50, 0)

	got := lm.ReadLogFileTail(3)
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	require.Equal(t, []string{"line-00047 ", "line-00048 ", "line-00049 "}, lines)
}

// Without a log file the tail is empty and the file is reported absent.
func TestReadLogFileTailWithoutFile(t *testing.T) {
	lm, err := NewLogManager("")
	require.NoError(t, err)
	t.Cleanup(func() { _ = lm.Close() })

	require.False(t, lm.HasLogFile())
	require.Empty(t, lm.ReadLogFileTail(1000))
}

// ── size-based rotation ───────────────────────────────────────────────

// Crossing the cap must rotate the live file to ".1" and restart small, and
// the tail must still cover the rotation boundary.
func TestLogFileRotation(t *testing.T) {
	lm, path := newTestLogManager(t)

	// Shrink the cap so the test does not need 8 MiB of writes.
	lm.fileMu.Lock()
	lm.maxFileBytes = 1024
	lm.fileMu.Unlock()

	const total = 200
	for i := 0; i < total; i++ {
		_, err := lm.Write([]byte(fmt.Sprintf("rotate-line-%04d\n", i)))
		require.NoError(t, err)
	}

	// The previous generation exists and holds the older lines.
	backupInfo, err := os.Stat(path + logFileBackupSuffix)
	require.NoError(t, err, "rotation must create the .1 generation")
	require.Greater(t, backupInfo.Size(), int64(0))

	liveInfo, err := os.Stat(path)
	require.NoError(t, err)
	require.LessOrEqual(t, liveInfo.Size(), int64(1024), "live file must restart below the cap")

	// The newest lines are in the live file, the ones just before the
	// boundary are in .1: the tail spans both.
	got := lm.ReadLogFileTail(50)
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	require.Len(t, lines, 50)
	for i, line := range lines {
		want := fmt.Sprintf("rotate-line-%04d", total-50+i)
		require.Equal(t, want, line, "line %d across the rotation boundary", i)
	}

	// HasLogFile keeps reporting true after rotation.
	require.True(t, lm.HasLogFile())

	// Writing after rotation keeps appending to the new live file.
	_, err = lm.Write([]byte("after-rotation\n"))
	require.NoError(t, err)
	require.Contains(t, lm.ReadLogFileTail(5), "after-rotation")
}

// Rotation replaces an existing backup rather than accumulating generations.
func TestLogFileRotationKeepsOneGeneration(t *testing.T) {
	lm, path := newTestLogManager(t)
	lm.fileMu.Lock()
	lm.maxFileBytes = 256
	lm.fileMu.Unlock()

	for i := 0; i < 100; i++ {
		_, err := lm.Write([]byte(fmt.Sprintf("many-rotations-%04d\n", i)))
		require.NoError(t, err)
	}

	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	require.ElementsMatch(t, []string{"zop.log", "zop.log.1"}, names,
		"only one backup generation may exist")
}

// ── request path sanitization ─────────────────────────────────────────

// A control character in the request path must not be able to forge a second
// log line in the buffer that /api/logs serves.
func TestLoggingMiddlewareSanitizesControlChars(t *testing.T) {
	lm, err := NewLogManager("")
	require.NoError(t, err)
	t.Cleanup(func() { _ = lm.Close() })

	h := loggingMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/sessions/foo%0Abar%1B%5B31m", nil)
	h.ServeHTTP(httptest.NewRecorder(), req)

	// The capture goroutine drains the stderr pipe asynchronously.
	var buf string
	require.Eventually(t, func() bool {
		buf = lm.ReadBuffer()
		return strings.Contains(buf, "GET /api/sessions/foo bar [31m 404")
	}, 5*time.Second, 10*time.Millisecond,
		"the sanitized request line must appear in the log buffer")
	buf = lm.ReadBuffer()
	require.NotContains(t, buf, "foo\nbar", "a raw newline must never reach the log")
	require.NotContains(t, buf, "\x1b", "terminal escapes must never reach the log")
}

func TestSanitizeLogValue(t *testing.T) {
	require.Equal(t, "/api/sessions/abc", sanitizeLogValue("/api/sessions/abc"))
	require.Equal(t, "", sanitizeLogValue(""))
	require.Equal(t, "/a b c", sanitizeLogValue("/a\nb\tc"))
	require.Equal(t, "/del ", sanitizeLogValue("/del\x7f"))
	// Non-ASCII UTF-8 is left intact.
	require.Equal(t, "/naïve", sanitizeLogValue("/naïve"))
}
