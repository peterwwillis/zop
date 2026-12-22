package tts

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Underscore italics must not fire inside snake_case identifiers spoken
// aloud (regression: the italic regex mangled snake_case).
func TestSanitizeMarkdownSnakeCasePreserved(t *testing.T) {
	got := sanitizeMarkdown("the config key is my_var_name in file")
	assert.Contains(t, got, "my_var_name", "snake_case identifier must keep its underscores")
}

func TestSanitizeMarkdownUnderscoreItalicStillStripped(t *testing.T) {
	got := sanitizeMarkdown("this is _really_ important")
	assert.NotContains(t, got, "_", "standalone _italic_ markers must be stripped")
	assert.True(t, strings.Contains(got, "really important"), got)
}
