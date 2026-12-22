package webui

import (
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
)

const (
	// defaultLogFileTailBytes bounds how much of the log file ReadLogFileTail
	// reads. GET /api/logs is polled every couple of seconds while the log
	// modal is open, so the read must not grow with uptime. 512 KiB holds
	// thousands of typical log lines, far more than the 1000 lines the UI
	// asks for.
	defaultLogFileTailBytes int64 = 512 * 1024

	// defaultLogFileMaxBytes caps the live log file. On overflow it is
	// renamed to logFileBackupSuffix and a fresh file is started, so disk
	// usage stays at roughly two generations.
	defaultLogFileMaxBytes int64 = 8 * 1024 * 1024

	// logFileBackupSuffix is appended to the log path for the previous
	// generation. One generation is enough to cover the lines a client can
	// be shown, and it keeps the disk bound to two files.
	logFileBackupSuffix = ".1"
)

// CircularBuffer is a thread-safe fixed-size byte buffer that overwrites old data.
type CircularBuffer struct {
	mu    sync.Mutex
	buf   []byte
	pos   int   // next write position
	total int64 // total bytes ever written
}

// NewCircularBuffer creates a new circular buffer with the given capacity.
func NewCircularBuffer(capacity int) *CircularBuffer {
	return &CircularBuffer{buf: make([]byte, capacity)}
}

// Write implements io.Writer.
func (c *CircularBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.buf) == 0 {
		return len(p), nil
	}
	for _, b := range p {
		c.buf[c.pos] = b
		c.pos = (c.pos + 1) % len(c.buf)
	}
	c.total += int64(len(p))
	return len(p), nil
}

// String returns the current content of the buffer, oldest first.
func (c *CircularBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.total < int64(len(c.buf)) {
		return string(c.buf[:c.pos])
	}
	out := make([]byte, 0, len(c.buf))
	out = append(out, c.buf[c.pos:]...)
	out = append(out, c.buf[:c.pos]...)
	return string(out)
}

// LogManager manages a circular log buffer, optional file logging, and stderr capture.
type LogManager struct {
	buffer      *CircularBuffer
	origStderr  *os.File
	stderrW     *os.File
	logFilePath string

	// fileMu guards the log file state below. It is only held for the
	// duration of a write or a rotation, never across an stderr read.
	fileMu       sync.Mutex
	logFile      *os.File
	fileSize     int64 // bytes written to the live file, tracked to avoid a stat per write
	maxFileBytes int64 // rotate when the live file would exceed this (0 disables)
	tailBytes    int64 // read window used by ReadLogFileTail
}

// NewLogManager creates a new log manager. If logFilePath is non-empty, logs are also
// appended to that file. It captures all stderr output (including log package output)
// into a circular buffer.
func NewLogManager(logFilePath string) (*LogManager, error) {
	lm := &LogManager{
		buffer:       NewCircularBuffer(2 * 1024 * 1024), // 2MB
		maxFileBytes: defaultLogFileMaxBytes,
		tailBytes:    defaultLogFileTailBytes,
	}

	if logFilePath != "" {
		f, err := os.OpenFile(logFilePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			return nil, err
		}
		lm.logFile = f
		lm.logFilePath = logFilePath
		// Seed the size counter once so the hot path never stats.
		if info, statErr := f.Stat(); statErr == nil {
			lm.fileSize = info.Size()
		}
	}

	// Capture stderr by replacing os.Stderr with a pipe.
	// The read end feeds into our buffer and the original stderr.
	origStderr := os.Stderr
	lm.origStderr = origStderr
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	os.Stderr = w
	lm.stderrW = w

	// Redirect the standard logger to the new os.Stderr (the pipe)
	// so all log output flows through our capture.
	log.SetOutput(w)

	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				// Write to original stderr so logs still appear in terminal
				origStderr.Write(buf[:n])
				// Write to our circular buffer and optional log file
				lm.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	return lm, nil
}

// Write implements io.Writer. It writes to the circular buffer and optionally the log file.
func (lm *LogManager) Write(p []byte) (int, error) {
	lm.buffer.Write(p)

	lm.fileMu.Lock()
	defer lm.fileMu.Unlock()
	if lm.logFile == nil {
		return len(p), nil
	}
	// Rotate before the write so the newest lines always land in the live
	// file; the check uses the tracked size, so it costs an addition.
	if lm.maxFileBytes > 0 && lm.fileSize > 0 && lm.fileSize+int64(len(p)) > lm.maxFileBytes {
		lm.rotateLocked()
	}
	if lm.logFile == nil {
		return len(p), nil
	}
	n, err := lm.logFile.Write(p)
	lm.fileSize += int64(n)
	if err != nil {
		lm.reportFileError("write failed: %v", err)
	}
	return len(p), nil
}

// rotateLocked moves the live log file aside and starts a fresh one. The
// caller must hold fileMu.
func (lm *LogManager) rotateLocked() {
	lm.logFile.Close()
	lm.logFile = nil
	lm.fileSize = 0

	backup := lm.logFilePath + logFileBackupSuffix
	// os.Rename replaces any previous backup, so one generation is kept.
	if err := os.Rename(lm.logFilePath, backup); err != nil {
		lm.reportFileError("rename to %s failed: %v", backup, err)
	}

	f, err := os.OpenFile(lm.logFilePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		// Keep serving the in-memory buffer; file logging stops until restart.
		lm.reportFileError("reopen after rotation failed: %v", err)
		return
	}
	lm.logFile = f
}

// reportFileError writes a rotation failure to the operator's original stderr.
// It must NOT use the log package: log output flows through Write, which holds
// fileMu here, and a full pipe would deadlock.
func (lm *LogManager) reportFileError(format string, args ...interface{}) {
	if lm.origStderr == nil {
		return
	}
	fmt.Fprintf(lm.origStderr, "[webui] log file "+format+"\n", args...)
}

// ReadBuffer returns the current content of the circular buffer.
func (lm *LogManager) ReadBuffer() string {
	return lm.buffer.String()
}

// ReadLogFileTail returns the last n lines from the log file. The read is
// bounded: it seeks to the end of the file and reads at most lm.tailBytes, then
// keeps the trailing complete lines. If the live file does not hold n lines yet
// (just after a rotation), the previous generation is prepended.
func (lm *LogManager) ReadLogFileTail(n int) string {
	if n <= 0 {
		return ""
	}
	lm.fileMu.Lock()
	hasFile := lm.logFile != nil
	path := lm.logFilePath
	tailBytes := lm.tailBytes
	lm.fileMu.Unlock()
	if !hasFile || path == "" {
		return ""
	}
	if tailBytes <= 0 {
		tailBytes = defaultLogFileTailBytes
	}

	lines := readTailLines(path, n, tailBytes)
	if len(lines) < n {
		older := readTailLines(path+logFileBackupSuffix, n-len(lines), tailBytes)
		lines = append(older, lines...)
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// readTailLines returns up to n trailing lines from the file at path, reading
// at most window bytes from the end.
func readTailLines(path string, n int, window int64) []string {
	if n <= 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil
	}
	size := info.Size()
	if size == 0 {
		return nil
	}
	offset := size - window
	partialFirst := false
	if offset > 0 {
		partialFirst = true
	} else {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, window))
	if err != nil {
		return nil
	}

	text := string(data)
	if partialFirst {
		// The window almost certainly starts mid-line: drop everything up to
		// the first newline so the first returned line is complete.
		i := strings.IndexByte(text, '\n')
		if i < 0 {
			return nil
		}
		text = text[i+1:]
	}
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// sanitizeLogValue replaces ASCII control characters with spaces so a request
// path cannot forge extra log lines or terminal escapes in /api/logs.
func sanitizeLogValue(s string) string {
	clean := true
	for i := 0; i < len(s); i++ {
		if b := s[i]; b < 0x20 || b == 0x7f {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	out := []byte(s)
	for i, b := range out {
		if b < 0x20 || b == 0x7f {
			out[i] = ' '
		}
	}
	return string(out)
}

// Close releases resources and restores stderr/log output so stray writes
// after shutdown do not vanish into a closed pipe.
func (lm *LogManager) Close() error {
	if lm.stderrW != nil {
		os.Stderr = lm.origStderr
		log.SetOutput(lm.origStderr)
		lm.stderrW.Close()
		lm.stderrW = nil
	}

	lm.fileMu.Lock()
	defer lm.fileMu.Unlock()
	if lm.logFile != nil {
		err := lm.logFile.Close()
		lm.logFile = nil
		return err
	}
	return nil
}

// HasLogFile returns true if a log file is configured.
func (lm *LogManager) HasLogFile() bool {
	lm.fileMu.Lock()
	defer lm.fileMu.Unlock()
	return lm.logFile != nil
}
