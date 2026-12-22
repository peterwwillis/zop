//go:build fyne

package mobileui

import (
	"testing"
	"time"

	"fyne.io/fyne/v2"
)

func TestDebounceEntry_RapidDuplicate(t *testing.T) {
	e := newDebounceEntry()
	e.debounceDur = 100 * time.Millisecond
	e.ExtendBaseWidget(e)

	e.TypedRune('a')
	e.TypedRune('a')
	if got := e.Text; got != "a" {
		t.Fatalf("rapid duplicate should be debounced: expected %q, got %q", "a", got)
	}
}

func TestDebounceEntry_SlowDuplicate(t *testing.T) {
	e := newDebounceEntry()
	e.debounceDur = 50 * time.Millisecond
	e.ExtendBaseWidget(e)

	e.TypedRune('a')
	time.Sleep(100 * time.Millisecond)
	e.TypedRune('a')
	if got := e.Text; got != "aa" {
		t.Fatalf("slow duplicates should not be debounced: expected %q, got %q", "aa", got)
	}
}

func TestDebounceEntry_DifferentRunes(t *testing.T) {
	e := newDebounceEntry()
	e.debounceDur = 100 * time.Millisecond
	e.ExtendBaseWidget(e)

	e.TypedRune('a')
	e.TypedRune('b')
	if got := e.Text; got != "ab" {
		t.Fatalf("different runes should not be debounced: expected %q, got %q", "ab", got)
	}
}

func TestDebounceEntry_KeyResetsDebounce(t *testing.T) {
	e := newDebounceEntry()
	e.debounceDur = 100 * time.Millisecond
	e.ExtendBaseWidget(e)

	e.TypedRune('a')
	e.TypedKey(&fyne.KeyEvent{Name: fyne.KeyBackspace})
	e.TypedRune('b')
	if got := e.Text; got != "b" {
		t.Fatalf("key event should reset debounce: expected %q, got %q", "b", got)
	}
}

func TestDebounceEntry_ArrowKeyResetsDebounce(t *testing.T) {
	e := newDebounceEntry()
	e.debounceDur = 100 * time.Millisecond
	e.ExtendBaseWidget(e)

	e.TypedRune('a')
	e.TypedRune('b')
	e.TypedKey(&fyne.KeyEvent{Name: fyne.KeyLeft})
	e.TypedRune('c')
	if got := e.Text; got != "acb" {
		t.Fatalf("arrow key should reset debounce: expected %q, got %q", "acb", got)
	}
}

func TestDebounceMultiLineEntry(t *testing.T) {
	e := newDebounceMultiLineEntry()
	e.ExtendBaseWidget(e)

	if !e.MultiLine {
		t.Fatal("expected MultiLine to be true")
	}

	e.TypedRune('h')
	e.TypedRune('i')
	if got := e.Text; got != "hi" {
		t.Fatalf("expected Text=%q, got %q", "hi", got)
	}
}
