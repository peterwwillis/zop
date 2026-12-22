package chat

import (
	"fmt"
	"strings"

	"github.com/peterwwillis/zop/internal/provider"
)

// SearchMatch is one message whose content contains the search query.
type SearchMatch struct {
	Session string
	Role    string
	Excerpt string
}

// excerptRadius is how many characters of context an excerpt shows on each
// side of the match.
const excerptRadius = 40

// Search finds messages containing query (case-insensitive) across every
// session. Results are grouped by session in List order.
func (m *Manager) Search(query string) ([]SearchMatch, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("search query required")
	}
	names, err := m.List()
	if err != nil {
		return nil, err
	}
	lower := strings.ToLower(query)
	var matches []SearchMatch
	for _, name := range names {
		msgs, err := m.Get(name)
		if err != nil {
			continue // an unreadable session must not hide the others
		}
		for _, msg := range msgs {
			idx := strings.Index(strings.ToLower(msg.Content), lower)
			if idx < 0 {
				continue
			}
			matches = append(matches, SearchMatch{
				Session: name,
				Role:    msg.Role,
				Excerpt: excerptAround(msg.Content, idx, len(query)),
			})
		}
	}
	return matches, nil
}

// excerptAround returns a single-line window of text around byte offset idx.
func excerptAround(text string, idx, length int) string {
	start := idx - excerptRadius
	if start < 0 {
		start = 0
	}
	end := idx + length + excerptRadius
	if end > len(text) {
		end = len(text)
	}
	// Do not split a UTF-8 sequence at the window edges: advance to a rune
	// start, and back off to one for the end.
	for start > 0 && start < len(text) && text[start]&0xC0 == 0x80 {
		start--
	}
	for end < len(text) && end > 0 && text[end]&0xC0 == 0x80 {
		end++
	}
	out := strings.Join(strings.Fields(text[start:end]), " ")
	prefix := ""
	if start > 0 {
		prefix = "..."
	}
	suffix := ""
	if end < len(text) {
		suffix = "..."
	}
	return prefix + out + suffix
}

// ExportMarkdown renders a session as Markdown: a title, then each user and
// assistant turn with its role as a heading. System and tool messages are not
// part of the conversation a reader wants, so they are skipped.
func (m *Manager) ExportMarkdown(name string) (string, error) {
	if err := ValidateName(name); err != nil {
		return "", err
	}
	exists, err := m.Exists(name)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", fmt.Errorf("session %q %w", name, ErrNotExist)
	}
	msgs, err := m.Get(name)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s\n", name)
	writeTurn := func(role string, msg provider.Message) {
		if strings.TrimSpace(msg.Content) == "" {
			return
		}
		title := strings.ToUpper(role[:1]) + role[1:]
		fmt.Fprintf(&sb, "\n## %s\n\n%s\n", title, strings.TrimSpace(msg.Content))
	}
	for _, msg := range msgs {
		switch msg.Role {
		case "user", "assistant":
			writeTurn(msg.Role, msg)
		}
	}
	return sb.String(), nil
}
