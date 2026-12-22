package app

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// ── Session naming seam (ding-8d857aae) ──────────────────────────────────
//
// The naming rules live in sessionNamer now, so they can be tested without a
// controller: base name fallback, agent suffixing, resolution of caller names,
// and suffix stripping on an agent switch.

func TestSessionNamerStored(t *testing.T) {
	tests := []struct {
		name  string
		base  string
		agent string
		want  string
	}{
		{name: "no requested name uses the default", base: "", agent: "default", want: "mobile-default"},
		{name: "explicit base gets the agent suffix", base: "chat", agent: "default", want: "chat-default"},
		{name: "suffixed base is not suffixed twice", base: "chat-default", agent: "default", want: "chat-default"},
		{name: "no agent keeps the base", base: "chat", agent: "", want: "chat"},
		{name: "invalid base falls back to the default", base: "bad/name", agent: "default", want: "mobile-default"},
		{name: "no requested name and no agent", base: "", agent: "", want: "mobile"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := newSessionNamer(tc.base, tc.agent).stored()
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSessionNamerResolve(t *testing.T) {
	namer := newSessionNamer("chat", "default")

	assert.Equal(t, "chat-default", namer.resolve("chat"), "the base name resolves to the stored name")
	assert.Equal(t, "chat-default", namer.resolve("chat-default"), "the stored name resolves to itself")
	assert.Equal(t, "other-default", namer.resolve("other"), "another plain name gets the agent suffix")
	assert.Equal(t, "other-coder-default", namer.resolve("other-coder"),
		"only the ACTIVE agent's suffix is recognised, so a foreign suffix is still suffixed")
	assert.Equal(t, "bad/name", namer.resolve("bad/name"),
		"a name that cannot be suffixed stays as given, so validation still rejects it")

	noAgent := newSessionNamer("chat", "")
	assert.Equal(t, "chat", noAgent.resolve("chat"))
	assert.Equal(t, "other", noAgent.resolve("other"), "without an agent no suffix is added")
}

func TestSessionNamerDropAgentSuffix(t *testing.T) {
	namer, changed := newSessionNamer("chat-default", "default").dropAgentSuffix("default")
	assert.True(t, changed)
	assert.Equal(t, "chat", namer.base)
	assert.Equal(t, "chat-coder", newSessionNamer(namer.base, "coder").stored(),
		"the stripped base must not compound suffixes")

	_, changed = newSessionNamer("chat", "default").dropAgentSuffix("default")
	assert.False(t, changed, "a base without the agent suffix must not change")

	_, changed = newSessionNamer("", "default").dropAgentSuffix("default")
	assert.False(t, changed, "an unset base must not change")

	namer, changed = newSessionNamer("-default", "default").dropAgentSuffix("default")
	assert.False(t, changed, "stripping to an empty base is refused")
	assert.Equal(t, "-default", namer.base)
}
