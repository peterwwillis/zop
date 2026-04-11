//go:build fyne || android

package mobileui

import (
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/widget"
)

type debounceEntry struct {
	widget.Entry

	mu          sync.Mutex
	lastRune    rune
	lastRuneAt  time.Time
	debounceDur time.Duration
}

func newDebounceEntry() *debounceEntry {
	e := &debounceEntry{
		debounceDur: 50 * time.Millisecond,
	}
	e.ExtendBaseWidget(e)
	return e
}

func newDebounceMultiLineEntry() *debounceEntry {
	e := &debounceEntry{
		debounceDur: 50 * time.Millisecond,
	}
	e.MultiLine = true
	e.Wrapping = fyne.TextWrap(fyne.TextTruncateClip)
	e.ExtendBaseWidget(e)
	return e
}

func (e *debounceEntry) TypedRune(r rune) {
	e.mu.Lock()
	now := time.Now()
	isDupe := r == e.lastRune && now.Sub(e.lastRuneAt) < e.debounceDur
	if !isDupe {
		e.lastRune = r
		e.lastRuneAt = now
	}
	e.mu.Unlock()

	if isDupe {
		return
	}
	e.Entry.TypedRune(r)
}

func (e *debounceEntry) TypedKey(key *fyne.KeyEvent) {
	switch key.Name {
	case fyne.KeyLeft, fyne.KeyRight, fyne.KeyUp, fyne.KeyDown,
		fyne.KeyHome, fyne.KeyEnd, fyne.KeyBackspace, fyne.KeyDelete,
		fyne.KeyReturn, fyne.KeyEnter, fyne.KeyTab:
		e.mu.Lock()
		e.lastRune = 0
		e.lastRuneAt = time.Time{}
		e.mu.Unlock()
	}
	e.Entry.TypedKey(key)
}
