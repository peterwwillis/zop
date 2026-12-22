package app

import (
	"strings"

	"github.com/peterwwillis/zop/internal/chat"
)

// sessionNamer decides which transcript file a conversation is stored in.
//
// A session has two names:
//   - the base name, which is what a caller asked for ("chat"), and
//   - the stored name, which is the file name and carries the active agent
//     suffix ("chat-default").
//
// The suffix gives every agent its own transcript, so switching agents cannot
// mix two histories. Names can arrive from a URL or a form, so no stored name
// is used without validation.
//
// These rules used to be inline branches spread over the Controller; they live
// here so naming is one small, testable unit (ding-8d857aae).
type sessionNamer struct {
	base  string
	agent string
}

// newSessionNamer returns the naming rules for a requested base name and an
// active agent. An empty base name means "no name requested" and resolves to
// the default session name.
func newSessionNamer(base, agent string) sessionNamer {
	return sessionNamer{base: base, agent: agent}
}

// stored returns the name the current session is stored under.
func (n sessionNamer) stored() string {
	base := n.validBase()
	if n.agent == "" {
		return base
	}
	suffix := "-" + n.agent
	if strings.HasSuffix(base, suffix) {
		return base
	}
	candidate := base + suffix
	if chat.ValidateName(candidate) != nil {
		// The suffix would make the name illegal (or too long). Keep the valid
		// base name instead of refusing to save at all.
		return base
	}
	return candidate
}

// validBase returns the requested base name, replaced by the default session
// name when it is empty or not a legal session name.
func (n sessionNamer) validBase() string {
	if n.base == "" || chat.ValidateName(n.base) != nil {
		return defaultSessionName
	}
	return n.base
}

// resolve turns a caller-supplied name into the stored form the controller
// uses for files. A name that matches the active base (or its stored form)
// resolves to the current stored name; any other name gets the active agent
// suffix, so a rename or folder assignment references the same file a save
// will use.
func (n sessionNamer) resolve(name string) string {
	stored := n.stored()
	if name == n.base || name == stored {
		return stored
	}
	if n.agent != "" && !strings.HasSuffix(name, "-"+n.agent) {
		candidate := name + "-" + n.agent
		if chat.ValidateName(candidate) == nil {
			return candidate
		}
	}
	return name
}

// dropAgentSuffix returns the rules of the same session namespace under a
// different agent: the given agent's suffix is removed from the base so the
// next resolution does not compound suffixes ("chat-default" with agent
// "coder" must become "chat-coder", not "chat-default-coder"). It reports
// whether the base changed.
func (n sessionNamer) dropAgentSuffix(agent string) (sessionNamer, bool) {
	if agent == "" || n.base == "" {
		return n, false
	}
	base, found := strings.CutSuffix(n.base, "-"+agent)
	if !found || base == "" {
		return n, false
	}
	n.base = base
	return n, true
}
