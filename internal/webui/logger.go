package webui

import (
	"bufio"
	"io"
	"log"
	"os"
	"strings"
	"sync"
)

// CircularBuffer is a thread-safe fixed-size byte buffer that overwrites old data.
type CircularBuffer struct {
	mu     sync.Mutex
	buf    []byte
	size   int
	total  int64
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
		c.buf[c.size%len(c.buf)] = b
		c.size++
		if c.size > len(c.buf) {
			c.size = len(c.buf)
		}
	}
	c.total += int64(len(p))
	return len(p), nil
}

// String returns the current content of the buffer as a string.
func (c *CircularBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.total <= int64(len(c.buf)) {
		// Data hasn't wrapped around yet
		return string(c.buf[:c.size])
	}
	// Data has wrapped; reconstruct in order
	start := c.size % len(c.buf)
	return string(c.buf[start:]) + string(c.buf[:start])
}

// LogManager manages a circular log buffer, optional file logging, and stderr capture.
type LogManager struct {
	buffer     *CircularBuffer
	logFile    *os.File
	logFilePath string
	origStderr *os.File
	stderrW    *os.File
}

// NewLogManager creates a new log manager. If logFilePath is non-empty, logs are also
// appended to that file.
func NewLogManager(logFilePath string) (*LogManager, error) {
	lm := &LogManager{
		buffer: NewCircularBuffer(2 * 1024 * 1024), // 2MB
	}

	if logFilePath != "" {
		f, err := os.OpenFile(logFilePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			return nil, err
		}
		lm.logFile = f
		lm.logFilePath = logFilePath
	}

	// Capture stderr
	origStderr := os.Stderr
	lm.origStderr = origStderr
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	os.Stderr = w
	lm.stderrW = w

	// Also redirect the standard logger to our captured output
	log.SetOutput(io.MultiWriter(lm, origStderr))

	go func() {
		scanner := bufio.NewScanner(r)
		for scanner.Scan() {
			line := scanner.Bytes()
			// Write to original stderr
			origStderr.Write(line)
			origStderr.Write([]byte("\n"))
			// Write to our buffer and optional file
			lm.Write(line)
			lm.Write([]byte("\n"))
		}
	}()

	return lm, nil
}

// Write implements io.Writer. It writes to the circular buffer and optionally the log file.
func (lm *LogManager) Write(p []byte) (int, error) {
	lm.buffer.Write(p)
	if lm.logFile != nil {
		lm.logFile.Write(p)
	}
	return len(p), nil
}

// ReadBuffer returns the current content of the circular buffer.
func (lm *LogManager) ReadBuffer() string {
	return lm.buffer.String()
}

// ReadLogFileTail returns the last n lines from the log file.
// If no log file is configured, it returns an empty string.
func (lm *LogManager) ReadLogFileTail(n int) string {
	if lm.logFile == nil {
		return ""
	}
	// Re-open for reading since the file is open for append
	f, err := os.Open(lm.logFilePath)
	if err != nil {
		return ""
	}
	defer f.Close()

	// Simple approach: read all lines and keep the last n
	scanner := bufio.NewScanner(f)
	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
		if len(lines) > n {
			lines = lines[1:]
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// Close releases resources.
func (lm *LogManager) Close() error {
	if lm.stderrW != nil {
		lm.stderrW.Close()
	}
	if lm.logFile != nil {
		return lm.logFile.Close()
	}
	return nil
}

// HasLogFile returns true if a log file is configured.
func (lm *LogManager) HasLogFile() bool {
	return lm.logFile != nil
}
