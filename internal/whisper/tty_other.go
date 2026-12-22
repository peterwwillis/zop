//go:build whisper && !linux && !darwin

package whisper

// isTerminalStdin reports whether standard input is an interactive terminal.
// Platforms without a termios-style ioctl implementation conservatively
// report false, disabling the optional Ctrl-D stop watcher.
func isTerminalStdin() bool {
	return false
}
