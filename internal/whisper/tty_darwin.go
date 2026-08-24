//go:build whisper && darwin

package whisper

import "syscall"

const ioctlReadTermios = syscall.TIOCGETA
