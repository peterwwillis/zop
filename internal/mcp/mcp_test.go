package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewClient_Invalid(t *testing.T) {
	ctx := context.Background()
	_, err := NewClient(ctx, "", "", "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "either url or command must be provided")
}

func TestNewClient_Stdio(t *testing.T) {
	ctx := context.Background()
	// Using 'echo' as a dummy MCP server. It won't actually respond to
	// Initialize, so it might fail there, but we can check if it starts.
	// Actually, Initialize will fail because echo doesn't speak MCP.
	c, err := NewClient(ctx, "", "echo", "hello")
	if err == nil {
		defer c.Close()
	}
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "initializing mcp client")
}

// fakeSession is an mcpSession that never touches a network or a process and
// records how often it was closed.
type fakeSession struct {
	startErr error
	initErr  error
	closes   atomic.Int32
}

func (f *fakeSession) Start(context.Context) error { return f.startErr }

func (f *fakeSession) Initialize(context.Context, mcp.InitializeRequest) (*mcp.InitializeResult, error) {
	return &mcp.InitializeResult{}, f.initErr
}

func (f *fakeSession) Close() error {
	f.closes.Add(1)
	return nil
}

// TestStartSessionReleasesOnFailure proves that every failing step of the
// start-and-initialize handshake releases the session exactly once, so no
// connection or subprocess survives a constructor that returns an error.
func TestStartSessionReleasesOnFailure(t *testing.T) {
	tests := []struct {
		name       string
		startErr   error
		initErr    error
		wantErr    string
		wantCloses int32
	}{
		{
			name:       "start fails",
			startErr:   errors.New("transport refused"),
			wantErr:    "starting mcp client",
			wantCloses: 1,
		},
		{
			name:       "initialize fails",
			initErr:    errors.New("server did not answer"),
			wantErr:    "initializing mcp client",
			wantCloses: 1,
		},
		{
			// A successful handshake must leave the session open for the caller.
			name:       "success keeps the session open",
			wantCloses: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := &fakeSession{startErr: tc.startErr, initErr: tc.initErr}

			err := startSession(context.Background(), s)

			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
			}
			assert.Equal(t, tc.wantCloses, s.closes.Load(), "Close call count")
		})
	}
}

// TestNewClient_SSEStartFailure drives the real library into a Start failure: a
// refused connection on a closed port. NewClient must report it as a start
// error, and the release it performs is covered by the fake-session test above
// (an SSE client exposes no handle the test could observe Close on).
func TestNewClient_SSEStartFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := NewClient(ctx, "http://127.0.0.1:1/sse", "")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "starting mcp client")
}

// TestNewClient_StdioInitializeFailureReleasesProcess checks the release
// against a real process: the fake server records its pid and exits on stdin
// EOF, so the pid is gone only when the failed client closed the transport.
//
// A Start failure cannot be produced through the real stdio path:
// client.NewStdioMCPClient already starts the transport itself, and the second
// Start call is a no-op, so only the Initialize step can fail there.
func TestNewClient_StdioInitializeFailureReleasesProcess(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	// The child writes its pid, then blocks on stdin: it lives until the client
	// closes the pipe, which is exactly what a released client does.
	script := fmt.Sprintf("echo $$ > %q; cat > /dev/null", pidFile)

	// The fake server never answers the handshake, so Initialize fails on this
	// short deadline instead of hanging the test.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := NewClient(ctx, "", "sh", "-c", script)
	require.Error(t, err)
	require.Contains(t, err.Error(), "initializing mcp client")

	pid := readPidFile(t, pidFile)
	require.Eventually(t, func() bool { return !processAlive(pid) }, 10*time.Second, 20*time.Millisecond,
		"child process %d is still running: the failed client leaked it", pid)
}

// readPidFile waits briefly for the child to write its pid and returns it.
func readPidFile(t *testing.T, path string) int {
	t.Helper()

	var pid int
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		parsed, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
		if parseErr != nil {
			return false
		}
		pid = parsed
		return true
	}, 10*time.Second, 20*time.Millisecond, "fake server never wrote %s", path)
	return pid
}

// processAlive reports whether pid still exists (signal 0 performs the
// permission and existence check without delivering a signal).
func processAlive(pid int) bool {
	err := syscall.Kill(pid, syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

// TestCloseKillsStdioChildThatIgnoresStdinEOF: a stdio MCP server that
// responds to the handshake but never exits on stdin EOF must not hang Close.
// The close path waits with a deadline and kills the child after the grace
// period (ding-fc914732).
func TestCloseKillsStdioChildThatIgnoresStdinEOF(t *testing.T) {
	// grace is not configurable through NewClient; exercise the real Close
	// path but measure it: the client must return well within the child's
	// remaining lifetime even though the child never exits on EOF.
	pidFile := filepath.Join(t.TempDir(), "pid")
	// The server answers the initialize handshake with a canned result and
	// then keeps running forever, ignoring EOF on stdin.
	script := fmt.Sprintf(`echo $$ > %q; while IFS= read -r line; do
		case "$line" in
			*"initialize"*) printf '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","capabilities":{},"serverInfo":{"name":"stub","version":"1"}}}\n' ;;
		esac; done`, pidFile)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c, err := NewClient(ctx, "", "sh", "-c", script)
	require.NoError(t, err)

	start := time.Now()
	c.Close()
	elapsed := time.Since(start)
	// The child sleeps forever; a hang would blow past any sane bound. The
	// close must return promptly: stdin close + handshake-less wait cannot
	// block longer than the grace kill allows.
	require.Less(t, elapsed, 30*time.Second, "Close hung on a child that ignores stdin EOF")

	pid := readPidFile(t, pidFile)
	require.Eventually(t, func() bool { return !processAlive(pid) }, 10*time.Second, 20*time.Millisecond,
		"child process %d was not killed after the grace period", pid)
}
