package cli

import (
	"bytes"
	"net"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/webui"
)

// zop web --reset-password --password-stdin writes the new password to the
// store, prints no password, and does not start a server.
func TestWebResetPasswordFromStdin(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	cmd := newWebCmd(&globalFlags{})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetIn(strings.NewReader("stdinpassword1\n"))
	cmd.SetArgs([]string{"--reset-password", "--password-stdin", "--addr", "127.0.0.1:0"})
	require.NoError(t, cmd.Execute())

	assert.NotContains(t, out.String(), "stdinpassword1", "a supplied password must not be echoed")
	assert.Contains(t, out.String(), `"admin"`)

	store, err := webui.NewUserStore("")
	require.NoError(t, err)
	assert.True(t, store.Authenticate("admin", "stdinpassword1"))
	assert.True(t, store.MustChangePassword("admin"))
}

// A generated reset prints the password once so the operator can read it.
func TestWebResetPasswordGeneratesAndPrints(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	cmd := newWebCmd(&globalFlags{})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--reset-password", "--addr", "127.0.0.1:0"})
	require.NoError(t, cmd.Execute())

	line := ""
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(l, "New password: ") {
			line = strings.TrimPrefix(l, "New password: ")
		}
	}
	require.NotEmpty(t, line, "the generated password must be printed")

	store, err := webui.NewUserStore("")
	require.NoError(t, err)
	assert.True(t, store.Authenticate("admin", line))
}

// --password-stdin without --reset-password is a usage error.
func TestWebPasswordStdinNeedsReset(t *testing.T) {
	cmd := newWebCmd(&globalFlags{})
	cmd.SetArgs([]string{"--password-stdin"})
	err := cmd.Execute()
	require.Error(t, err)
	assert.True(t, isUsageError(err))
}

// A reset refuses to run while something listens on --addr, because a running
// server would undo the write from memory.
func TestWebResetPasswordRefusesWhileRunning(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cmd := newWebCmd(&globalFlags{})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"--reset-password", "--addr", ln.Addr().String()})
	err = cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already listening")
}
