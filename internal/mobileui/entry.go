//go:build fyne || android

package mobileui

import (
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/widget"
)

// debounceEntry wraps widget.Entry to suppress rapid duplicate TypedRune calls.
// On Android, when a hardware keyboard is connected and the IME is visible,
// the same character can arrive through both the native key event path and the
// IME TextWatcher path. The forked Fyne driver suppresses the hardware path
// when the keyboard is shown, but this widget provides an additional safety net
// in case any edge cases remain.
type debounceEntry struct {
	widget.Entry

	lastRune    rune
	lastRuneAt  time.Time
	debounceDur time.Duration
}

func newDebounceEntry() *debounceEntry {
	e := &debounceEntry{
		debounceDur: 80 * time.Millisecond,
	}
	e.ExtendBaseWidget(e)
	return e
}

func newDebounceMultiLineEntry() *debounceEntry {
	e := &debounceEntry{
		debounceDur: 80 * time.Millisecond,
	}
	e.MultiLine = true
	e.Wrapping = fyne.TextWrap(fyne.TextTruncateClip)
	e.ExtendBaseWidget(e)
	return e
}

func (e *debounceEntry) TypedRune(r rune) {
	now := time.Now()
	isDupe := r == e.lastRune && now.Sub(e.lastRuneAt) < e.debounceDur
	if isDupe {
		return
	}
	e.lastRune = r
	e.lastRuneAt = now
	e.Entry.TypedRune(r)
}

func (e *debounceEntry) TypedKey(key *fyne.KeyEvent) {
	switch key.Name {
	case fyne.KeyLeft, fyne.KeyRight, fyne.KeyUp, fyne.KeyDown,
		fyne.KeyHome, fyne.KeyEnd, fyne.KeyBackspace, fyne.KeyDelete,
		fyne.KeyReturn, fyne.KeyEnter, fyne.KeyTab:
		e.lastRune = 0
		e.lastRuneAt = time.Time{}
	}
	e.Entry.TypedKey(key)
}
