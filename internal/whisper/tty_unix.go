//go:build whisper && (linux || darwin)

package whisper

import (
	"os"
	"syscall"
	"unsafe"
)

// isTerminalStdin reports whether standard input is an interactive terminal.
// Voice recording only watches for Ctrl-D (EOF) on real terminals; other
// stdin kinds (pipes, regular files, /dev/null - as on mobile) either hit
// EOF immediately or have no meaningful Ctrl-D, and watching them caused
// recordings to abort instantly or watchers to leak.
func isTerminalStdin() bool {
	return isTerminalFD(os.Stdin.Fd())
}

func isTerminalFD(fd uintptr) bool {
	var termios syscall.Termios
	_, _, errno := syscall.Syscall6(
		syscall.SYS_IOCTL,
		fd,
		ioctlReadTermios,
		uintptr(unsafe.Pointer(&termios)),
		0, 0, 0,
	)
	return errno == 0
}
