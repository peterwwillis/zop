package tts

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSanitizeMarkdown(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected []string // Check if it contains these strings
	}{
		{
			name:     "basic markdown",
			input:    "**bold** and *italic* and `code`",
			expected: []string{"bold", "italic", "code"},
		},
		{
			name:     "headers and lists",
			input:    "# Header\n- Item 1\n- Item 2\n1. Numbered",
			expected: []string{"Header", "Item 1", "Item 2", "Numbered"},
		},
		{
			name:     "links",
			input:    "Check this [link](https://example.com) and <https://example.com>",
			expected: []string{"Check this link", "and"},
		},
		{
			name:     "code blocks",
			input:    "Some text\n```go\nfmt.Println(\"Hello\")\n```\nMore text",
			expected: []string{"Some text", "More text"},
		},
		{
			name:     "complex markdown",
			input:    "## Section\n> Quote block\n\n- [ ] Task\n***\nFinal line.",
			expected: []string{"Section", "Quote block", "Task", "Final line"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sanitizeMarkdown(tt.input)
			for _, exp := range tt.expected {
				if !strings.Contains(got, exp) {
					t.Errorf("sanitizeMarkdown() = %q, want it to contain %q", got, exp)
				}
			}
			// Check that markdown characters are gone
			for _, char := range []string{"**", "__", "```", "[ ]"} {
				if strings.Contains(got, char) {
					t.Errorf("sanitizeMarkdown() = %q, still contains markdown char %q", got, char)
				}
			}
		})
	}
}

func TestSplitIntoChunks(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		chunkSize int
		expected  []string
	}{
		{
			name:      "short text",
			input:     "Hello world.",
			chunkSize: 10,
			expected:  []string{"Hello world."},
		},
		{
			name:      "split by sentence",
			input:     "This is the first sentence. This is the second sentence. This is the third.",
			chunkSize: 10, // ~40 characters limit
			expected: []string{
				"This is the first sentence.",
				"This is the second sentence.",
				"This is the third.",
			},
		},
		{
			name:      "forced split by space",
			input:     "A very long sentence without any punctuation that should eventually be split at a space if it exceeds the limit by too much.",
			chunkSize: 10, // ~40 characters limit
			// It splits at "A very long sentence without any" (at 32 chars)
			// Then remaining is "punctuation that should eventually be split at a space if it exceeds the limit by too much."
			// Next split is at "punctuation that should eventually be" (at 38 chars)
			// Then "split at a space if it exceeds the limit by too much."
			expected: []string{
				"A very long sentence without any",
				"punctuation that should eventually be",
				"split at a space if it exceeds the limit by too much.",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := splitIntoChunks(tt.input, tt.chunkSize)
			if !reflect.DeepEqual(got, tt.expected) {
				t.Errorf("splitIntoChunks() = %v, want %v", got, tt.expected)
			}
		})
	}
}

// M17: chunk splitting must never sever multi-byte runes; the chunks must
// reassemble to the original text and every chunk must be valid UTF-8.
func TestSplitIntoChunksUTF8Safe(t *testing.T) {
	// Multi-byte runes (CJK + emoji + accented), no ASCII spaces to split on
	// beyond a few, forcing hard splits inside multi-byte sequences.
	text := strings.Repeat("こんにちは世界🎉 café naïve", 40)

	chunks := splitIntoChunks(text, 10) // charLimit = 40 runes
	require.NotEmpty(t, chunks)

	var rebuilt strings.Builder
	for i, c := range chunks {
		if !utf8.ValidString(c) {
			t.Fatalf("chunk %d is not valid UTF-8: %q", i, c)
		}
		rebuilt.WriteString(c)
	}
	// Boundary whitespace is trimmed per chunk (long-standing behavior);
	// what must hold is that no non-whitespace content is lost or corrupted.
	stripSpace := func(s string) string { return strings.Join(strings.Fields(s), "") }
	assert.Equal(t, stripSpace(text), stripSpace(rebuilt.String()))

	// Same for pure CJK without any spaces at all.
	cjk := strings.Repeat("你好世界", 500)
	for i, c := range splitIntoChunks(cjk, 5) {
		if !utf8.ValidString(c) {
			t.Fatalf("chunk %d is not valid UTF-8: %q", i, c)
		}
	}
}

// M15: an unset chunk_size still produces chunking at the speaker level via
// defaultChunkSize; splitIntoChunks itself only disables chunking when asked.
func TestSplitIntoChunksDefaultDisabled(t *testing.T) {
	text := strings.Repeat("a b ", 1000)
	assert.Len(t, splitIntoChunks(text, 0), 1, "explicit <=0 keeps legacy behavior")
	assert.Greater(t, len(splitIntoChunks(text, defaultChunkSize)), 1,
		"defaultChunkSize must produce multiple chunks for long text")
}
