package tool

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/peterwwillis/zop/internal/config"
)

// PolicyChecker handles tool call validation against a policy.
type PolicyChecker struct {
	policy  config.ToolPolicy
	regexps map[string]*regexp.Regexp // compiled pattern cache
}

// NewPolicyChecker creates a new PolicyChecker, precompiling every regex in
// the policy. An invalid pattern is reported here instead of silently making
// a rule inert at match time.
func NewPolicyChecker(policy config.ToolPolicy) (*PolicyChecker, error) {
	pc := &PolicyChecker{policy: policy, regexps: make(map[string]*regexp.Regexp)}
	for _, entry := range append(append([]config.ToolEntry{}, policy.DenyList...), policy.AllowList...) {
		if err := pc.compile(entry.Regex); err != nil {
			return nil, err
		}
		for _, pattern := range entry.RegexArray {
			if err := pc.compile(pattern); err != nil {
				return nil, err
			}
		}
	}
	return pc, nil
}

func (pc *PolicyChecker) compile(pattern string) error {
	if pattern == "" {
		return nil
	}
	if _, ok := pc.regexps[pattern]; ok {
		return nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return err
	}
	pc.regexps[pattern] = re
	return nil
}

// lookup returns the compiled pattern, or nil if it was not precompiled
// (callers treat that as "no match", failing closed).
func (pc *PolicyChecker) lookup(pattern string) *regexp.Regexp {
	if pattern == "" {
		return nil
	}
	return pc.regexps[pattern]
}

// IsAllowed checks if a tool call is allowed by the policy.
// toolName is the name of the tool being called.
// args is the JSON-encoded arguments string.
func (pc *PolicyChecker) IsAllowed(toolName string, args string) bool {
	if len(pc.policy.AllowList) == 0 {
		return false
	}

	// 1. Check DenyList (deny always trumps allow). Deny matching is done on
	// an expanded set of command forms so trivial shell shapeshifting ("true;
	// sudo rm -rf /") cannot evade a deny rule.
	for _, entry := range pc.policy.DenyList {
		if pc.matchesDeny(entry, toolName, args) {
			return false
		}
	}

	// 2. Check for DenyTags
	allowed := false
	for _, entry := range pc.policy.AllowList {
		if pc.matchesAllow(entry, toolName, args) {
			// If it matches an allow entry, we still check if it has a denied tag
			if pc.hasDeniedTag(entry.Tags) {
				return false
			}
			// If it matches and we have AllowTags, check if it has at least one allow tag
			if len(pc.policy.AllowTags) > 0 {
				if pc.hasAllowedTag(entry.Tags) {
					allowed = true
				}
			} else {
				allowed = true
			}
		}
	}

	return allowed
}

// matches reports whether the entry targets toolName and applies the given
// match function to its filters.
func (pc *PolicyChecker) matches(entry config.ToolEntry, toolName string, args string, match func(command string, parts []string, rawArgs string) bool) bool {
	// If entry specifies a tool name, it must match.
	// If entry.Tool is empty, we assume it's for 'run_command' for backward compatibility.
	targetTool := entry.Tool
	if targetTool == "" {
		targetTool = "run_command"
	}
	if targetTool != toolName {
		return false
	}

	// If no filters are provided, the tool name match is sufficient.
	if len(entry.Exact) == 0 && entry.Regex == "" && len(entry.RegexArray) == 0 {
		return true
	}

	command := ""
	var parts []string

	// Special handling for 'run_command' to match against the 'command' argument.
	// For other tools (MCP), regex filters apply to the raw JSON arguments string.
	if toolName == "run_command" {
		var input struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal([]byte(args), &input); err != nil {
			return false
		}
		command = input.Command
		parts = pc.detokenize(command)
	}

	if len(entry.Exact) > 0 {
		if len(entry.Exact) == len(parts) {
			match := true
			for i, p := range parts {
				if p != entry.Exact[i] {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
	}

	if entry.Regex != "" && match(command, parts, args) {
		return true
	}

	if len(entry.RegexArray) > 0 {
		if len(entry.RegexArray) <= len(parts) {
			match := true
			for i, pattern := range entry.RegexArray {
				re := pc.lookup(pattern)
				if re == nil || !re.MatchString(parts[i]) {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
	}

	return false
}

// matchesAllow applies allow-list matching. For run_command the pattern is
// matched against the raw command only, preserving user-facing allow-rule
// semantics; for other tools (MCP) it is matched against the raw JSON args.
func (pc *PolicyChecker) matchesAllow(entry config.ToolEntry, toolName string, args string) bool {
	return pc.matches(entry, toolName, args, func(command string, _ []string, rawArgs string) bool {
		re := pc.lookup(entry.Regex)
		if re == nil {
			return false
		}
		if toolName == "run_command" {
			return re.MatchString(command)
		}
		return re.MatchString(rawArgs)
	})
}

// matchesDeny applies deny-list matching against the raw command plus shell
// separator segments and individual tokens, so deny rules cannot be evaded by
// prefixing innocuous commands ("true; sudo ...") or quoting tricks.
func (pc *PolicyChecker) matchesDeny(entry config.ToolEntry, toolName string, args string) bool {
	return pc.matches(entry, toolName, args, func(command string, parts []string, rawArgs string) bool {
		re := pc.lookup(entry.Regex)
		if re == nil {
			return false
		}
		target := command
		if toolName != "run_command" {
			target = rawArgs
			if re.MatchString(target) {
				return true
			}
			return false
		}
		if re.MatchString(target) {
			return true
		}
		for _, segment := range splitShellSegments(target) {
			if re.MatchString(segment) {
				return true
			}
		}
		for _, part := range parts {
			if re.MatchString(part) {
				return true
			}
		}
		return false
	})
}

// splitShellSegments splits a command line on shell list separators
// (;, |, &, and newlines), including their doubled forms, trimming whitespace.
func splitShellSegments(command string) []string {
	segments := strings.FieldsFunc(command, func(r rune) bool {
		return r == ';' || r == '|' || r == '&' || r == '\n'
	})
	var out []string
	for _, s := range segments {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (pc *PolicyChecker) hasDeniedTag(tags []string) bool {
	for _, t := range tags {
		for _, dt := range pc.policy.DenyTags {
			if t == dt {
				return true
			}
		}
	}
	return false
}

func (pc *PolicyChecker) hasAllowedTag(tags []string) bool {
	for _, t := range tags {
		for _, at := range pc.policy.AllowTags {
			if t == at {
				return true
			}
		}
	}
	return false
}

// detokenize handles simple shell-like splitting (quotes, spaces).
func (pc *PolicyChecker) detokenize(s string) []string {
	var parts []string
	var current strings.Builder
	inQuote := false
	var quoteChar rune

	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case (r == '"' || r == '\'') && !inQuote:
			inQuote = true
			quoteChar = r
		case inQuote && r == quoteChar:
			inQuote = false
		case !inQuote && r == ' ':
			if current.Len() > 0 {
				parts = append(parts, current.String())
				current.Reset()
			}
		default:
			current.WriteRune(r)
		}
	}
	if current.Len() > 0 {
		parts = append(parts, current.String())
	}
	return parts
}
