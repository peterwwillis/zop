package cli

import (
	"io"
	"os"
)

// isTerminal reports whether r is an interactive character device, i.e. a
// place where asking the user something can actually work.
//
// It is deliberately a small check with no extra dependency: a character
// device that is not a real terminal (for example /dev/null) reports true.
// That is the safe answer for every caller here — none of them may block
// waiting for input that a non-terminal will never send (ding-6611b6ff).
func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}
