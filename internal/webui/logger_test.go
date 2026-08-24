package webui

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestCircularBufferUnderCapacity(t *testing.T) {
	cb := NewCircularBuffer(100)
	cb.Write([]byte("hello world"))
	if got := cb.String(); got != "hello world" {
		t.Fatalf("String() = %q, want %q", got, "hello world")
	}
}

func TestCircularBufferWrapsCorrectly(t *testing.T) {
	cb := NewCircularBuffer(10)
	cb.Write([]byte("0123456789")) // exactly fills
	if got := cb.String(); got != "0123456789" {
		t.Fatalf("after fill: String() = %q, want %q", got, "0123456789")
	}
	cb.Write([]byte("abc"))
	want := "3456789abc" // newest 10 bytes of "0123456789abc"
	if got := cb.String(); got != want {
		t.Fatalf("after wrap: String() = %q, want %q", got, want)
	}
	// Multiple wraps keep the newest capacity bytes in write order.
	for i := 0; i < 7; i++ {
		fmt.Fprint(cb, "xyz")
	}
	got := cb.String()
	if len(got) != 10 {
		t.Fatalf("len = %d, want 10 (%q)", len(got), got)
	}
	if !strings.HasSuffix(got, "xyz") {
		t.Fatalf("newest data must be at the end: %q", got)
	}
	// The content must be a suffix of the infinite repetition of writes.
	var all strings.Builder
	for i := 0; i < 30; i++ {
		all.WriteString("xyz")
	}
	if !strings.HasSuffix(all.String(), got) {
		t.Fatalf("%q is not the newest 10 bytes of writes", got)
	}
}

func TestCircularBufferLargeSingleWrite(t *testing.T) {
	cb := NewCircularBuffer(8)
	payload := strings.Repeat("abcdefghij", 3) // 30 bytes into an 8-byte buffer
	cb.Write([]byte(payload))
	if got := cb.String(); got != "cdefghij" {
		t.Fatalf("String() = %q, want last 8 bytes %q", got, "cdefghij")
	}
}

func TestCircularBufferZeroCapacity(t *testing.T) {
	cb := NewCircularBuffer(0)
	n, err := cb.Write([]byte("data"))
	if n != 4 || err != nil {
		t.Fatalf("Write to zero-capacity buffer returned (%d, %v)", n, err)
	}
	if got := cb.String(); got != "" {
		t.Fatalf("String() = %q, want empty", got)
	}
}

func TestCircularBufferConcurrentWrites(t *testing.T) {
	cb := NewCircularBuffer(64)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				cb.Write([]byte("goroutine"))
			}
		}()
	}
	wg.Wait()
	if got := cb.String(); len(got) != 64 {
		t.Fatalf("expected exactly 64 retained bytes, got %d", len(got))
	}
}
