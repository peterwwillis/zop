package tts

import (
	"regexp"
	"strings"
)

var (
	reCodeBlock      = regexp.MustCompile("(?s)```.*?```")
	reImage          = regexp.MustCompile(`!\[(.*?)\]\(.*?\)`)
	reLink           = regexp.MustCompile(`\[(.*?)\]\(.*?\)|<(.*?)>`)
	reLinkInner      = regexp.MustCompile(`\[(.*?)\]\(.*?\)`)
	reBacktick       = regexp.MustCompile("`")
	reHeading        = regexp.MustCompile(`(?m)^#{1,6}\s+`)
	reBold1          = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	reBold2          = regexp.MustCompile(`__([^_]+)__`)
	reItalic1        = regexp.MustCompile(`\*([^*]+)\*`)
	// Italic underscores only count when not flanked by word characters, so
	// snake_case identifiers (e.g. my_var_name) are left intact.
	reItalic2        = regexp.MustCompile(`(^|[^\w])_([^_]+)_([^\w]|$)`)
	reTaskList       = regexp.MustCompile(`(?m)^\s*[-*+]\s+\[[ xX]\]\s+`)
	reList           = regexp.MustCompile(`(?m)^\s*[-*+]\s+`)
	reNumList        = regexp.MustCompile(`(?m)^\s*\d+\.\s+`)
	reBlockquote     = regexp.MustCompile(`(?m)^\s*>\s+`)
	reHorizontalRule = regexp.MustCompile(`(?m)^\s*(\*\*\*+|---+|___+)\s*$`)
	reSpaces         = regexp.MustCompile(` +`)
	reNewlines       = regexp.MustCompile(`\n{3,}`)
	reSentenceEnd    = regexp.MustCompile(`([.!?])(\s+|$)`)
)

func sanitizeMarkdown(text string) string {
	// 1. Remove code blocks entirely (TTS usually fails on them or reads them weirdly)
	text = reCodeBlock.ReplaceAllString(text, "")

	// 1b. Handle images: ![alt](url) -> alt (must run before plain links or
	// the leading '!' would survive).
	text = reImage.ReplaceAllString(text, "$1")

	// 2. Handle links: [text](url) -> text
	text = reLink.ReplaceAllStringFunc(text, func(s string) string {
		if strings.HasPrefix(s, "<") {
			return "" // Remove <url>
		}
		// Extract text from [text](url)
		matches := reLinkInner.FindStringSubmatch(s)
		if len(matches) > 1 {
			return matches[1]
		}
		return s
	})

	// 3. Remove other markdown formatting but keep the text
	text = reBacktick.ReplaceAllString(text, "")
	text = reHeading.ReplaceAllString(text, "")

	// Bold and Italic - simpler approach
	text = reBold1.ReplaceAllString(text, "$1")
	text = reBold2.ReplaceAllString(text, "$1")
	text = reItalic1.ReplaceAllString(text, "$1")
	text = reItalic2.ReplaceAllString(text, "$1$2$3")

	// Lists and blockquotes
	text = reTaskList.ReplaceAllString(text, "  ") // Task lists
	text = reList.ReplaceAllString(text, "  ")
	text = reNumList.ReplaceAllString(text, "  ")
	text = reBlockquote.ReplaceAllString(text, "  ")

	// Horizontal rules
	text = reHorizontalRule.ReplaceAllString(text, "")

	// Clean up multiple spaces and newlines
	text = reSpaces.ReplaceAllString(text, " ")
	text = reNewlines.ReplaceAllString(text, "\n\n")

	return strings.TrimSpace(text)
}

// defaultChunkSize is the approximate token count per synthesis chunk used
// when the config leaves chunk_size unset.
const defaultChunkSize = 100

func splitIntoChunks(text string, chunkSize int) []string {
	if chunkSize <= 0 {
		return []string{text}
	}

	// Simple heuristic: 1 token ~= 4 characters (runes, so multi-byte text
	// is never severed mid-rune).
	charLimit := chunkSize * 4

	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= charLimit {
		if text == "" {
			return nil
		}
		return []string{text}
	}

	var chunks []string

	pos := 0 // rune index into runes
	for pos < len(runes) {
		remaining := runes[pos:]

		if len(remaining) <= charLimit {
			chunks = append(chunks, strings.TrimSpace(string(remaining)))
			break
		}

		// Find the first sentence end within a reasonable range.
		// If we can't find one within 1.5x charLimit, we force split at a space.
		searchLimit := int(float64(charLimit) * 1.5)
		if searchLimit > len(remaining) {
			searchLimit = len(remaining)
		}

		locs := reSentenceEnd.FindAllStringIndex(string(remaining[:searchLimit]), -1)

		splitAt := -1 // rune offset to slice at
		if len(locs) > 0 {
			// Find the last sentence end that is within charLimit, or the first one if none are.
			for _, loc := range locs {
				if loc[1] <= charLimit {
					splitAt = loc[1]
				} else {
					if splitAt == -1 {
						splitAt = loc[1] // First one even if it exceeds charLimit
					}
					break
				}
			}
		}

		if splitAt == -1 {
			// No sentence end found; split at the last space within charLimit.
			head := string(remaining[:charLimit])
			lastSpace := strings.LastIndex(head, " ")
			if lastSpace == -1 {
				// No space found: hard split at a rune boundary.
				splitAt = charLimit
			} else {
				splitAt = lastSpace + 1 // Include the space
			}
		}

		chunks = append(chunks, strings.TrimSpace(string(remaining[:splitAt])))
		pos += splitAt
	}

	return chunks
}
