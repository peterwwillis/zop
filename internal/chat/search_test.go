package chat_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/provider"
)

func saveSearchSession(t *testing.T, m *chat.Manager, name string, msgs ...provider.Message) {
	t.Helper()
	require.NoError(t, m.Save(name, msgs))
}

// Search is case-insensitive, spans sessions, and skips nothing but
// unreadable files.
func TestManagerSearch(t *testing.T) {
	m, err := chat.NewManager(t.TempDir())
	require.NoError(t, err)
	saveSearchSession(t, m, "alpha",
		provider.Message{Role: "user", Content: "Tell me about PENGUINS"},
		provider.Message{Role: "assistant", Content: "Penguins are birds."})
	saveSearchSession(t, m, "beta",
		provider.Message{Role: "user", Content: "unrelated text"},
		provider.Message{Role: "assistant", Content: "nothing to see"})

	matches, err := m.Search("penguin")
	require.NoError(t, err)
	require.Len(t, matches, 2)
	for _, mm := range matches {
		assert.Equal(t, "alpha", mm.Session)
		assert.Contains(t, strings.ToLower(mm.Excerpt), "penguin")
	}
	assert.Equal(t, "user", matches[0].Role)
	assert.Equal(t, "assistant", matches[1].Role)

	none, err := m.Search("zebra")
	require.NoError(t, err)
	assert.Empty(t, none)

	_, err = m.Search("   ")
	assert.Error(t, err, "an empty query is an error, not every message")
}

// A long message is trimmed to the match with an ellipsis on each cut side,
// and the window never splits a multi-byte character.
func TestManagerSearchExcerpt(t *testing.T) {
	m, err := chat.NewManager(t.TempDir())
	require.NoError(t, err)
	long := strings.Repeat("é", 100) + " needle " + strings.Repeat("ü", 100)
	saveSearchSession(t, m, "long", provider.Message{Role: "user", Content: long})

	matches, err := m.Search("needle")
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Contains(t, matches[0].Excerpt, "needle")
	assert.True(t, strings.HasPrefix(matches[0].Excerpt, "..."))
	assert.True(t, strings.HasSuffix(matches[0].Excerpt, "..."))
	assert.True(t, strings.ToValidUTF8(matches[0].Excerpt, "") == matches[0].Excerpt,
		"the excerpt must stay valid UTF-8")
}

// ExportMarkdown writes user and assistant turns and skips system/tool noise.
func TestManagerExportMarkdown(t *testing.T) {
	m, err := chat.NewManager(t.TempDir())
	require.NoError(t, err)
	saveSearchSession(t, m, "chat-one",
		provider.Message{Role: "system", Content: "hidden instructions"},
		provider.Message{Role: "user", Content: "Hello there"},
		provider.Message{Role: "assistant", Content: "General Kenobi"},
		provider.Message{Role: "tool", Content: "tool output"})

	out, err := m.ExportMarkdown("chat-one")
	require.NoError(t, err)
	assert.Contains(t, out, "# chat-one")
	assert.Contains(t, out, "## User\n\nHello there")
	assert.Contains(t, out, "## Assistant\n\nGeneral Kenobi")
	assert.NotContains(t, out, "hidden instructions")
	assert.NotContains(t, out, "tool output")

	_, err = m.ExportMarkdown("missing")
	assert.ErrorIs(t, err, chat.ErrNotExist)
}
