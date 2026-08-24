package webui

import (
	"io"
	"log"
	"os"
	"strings"
	"sync"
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
	logFile     *os.File
	logFilePath string
	origStderr  *os.File
	stderrW     *os.File
}

// NewLogManager creates a new log manager. If logFilePath is non-empty, logs are also
// appended to that file. It captures all stderr output (including log package output)
// into a circular buffer.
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
func (lm *LogManager) ReadLogFileTail(n int) string {
	if lm.logFile == nil {
		return ""
	}
	f, err := os.Open(lm.logFilePath)
	if err != nil {
		return ""
	}
	defer f.Close()

	// Read all and keep last n lines
	data, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n") + "\n"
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
	if lm.logFile != nil {
		err := lm.logFile.Close()
		lm.logFile = nil
		return err
	}
	return nil
}

// HasLogFile returns true if a log file is configured.
func (lm *LogManager) HasLogFile() bool {
	return lm.logFile != nil
}
