//go:build whisper && linux

package whisper

import "syscall"

const ioctlReadTermios = syscall.TCGETS
