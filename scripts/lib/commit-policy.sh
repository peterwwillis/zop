# shellcheck shell=bash
# The one commit-message policy: how a subject is classified, which subjects are
# skipped, and what a message must contain to be accepted.
#
# Sourced, never executed. The commit-msg hook uses it to decide whether a commit
# may be created, and the release planner uses the same functions to decide the
# bump and the changelog entry. One implementation, so "accepted by the hook" and
# "classifiable by the release tooling" cannot drift apart — the bug this
# replaces was a hook that accepted `docs!: ...` while the planner downgraded it
# to a patch.
#
# The policy, in one place:
#
#   feat            -> minor
#   fix             -> patch
#   docs|chore|refactor|test|ci|build|perf|style|revert -> patch
#   any type with ! -> major (the message must explain it: BREAKING CHANGE:)
#   Merge ... / Revert ... / fixup! / squash! / amend! -> skipped (git's own)
#   chore: release vX.Y.Z -> skipped (a release commit is not content)
#   anything else   -> unknown: an error, never a guessed patch
#
# A scope must be non-empty when parentheses are present: `feat(): x` is
# malformed rather than implicitly unscoped.

# Recognised types, as an alternation for regex use and as words for messages.
CP_TYPES='feat|fix|docs|chore|refactor|test|ci|build|perf|style|revert'
CP_TYPES_WORDS='feat fix docs chore refactor test ci build perf style revert'

# The exact release-commit form. Deliberately not a broad prefix: skipping
# anything that starts with "chore: release" would silently exempt unrelated
# work from ever being released.
CP_RELEASE_RE='^chore: release v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'

# Git-generated subjects that are not conventional commits and never become
# changelog content.
cp_is_skipped_subject () {
    case "$1" in
        'Merge '*|'Revert '*|'fixup!'*|'squash!'*|'amend!'*) return 0 ;;
    esac
    [[ "$1" =~ $CP_RELEASE_RE ]]
}

# cp_classify <subject> -> major | minor | patch | skip | unknown
cp_classify () {
    local subject="$1" type bang=""
    if cp_is_skipped_subject "$subject"; then
        printf 'skip'
        return 0
    fi
    # <type>[(<scope>)][!]: <summary> — the summary must be non-empty.
    if [[ ! "$subject" =~ ^([A-Za-z]+)(\([^\)]+\))?(!)?:\ .+$ ]]; then
        printf 'unknown'
        return 0
    fi
    type="${BASH_REMATCH[1]}"
    bang="${BASH_REMATCH[3]}"
    case "$type" in
        feat)  [ -n "$bang" ] && printf 'major' || printf 'minor' ; return 0 ;;
        fix)   [ -n "$bang" ] && printf 'major' || printf 'patch' ; return 0 ;;
        docs|chore|refactor|test|ci|build|perf|style|revert)
               [ -n "$bang" ] && printf 'major' || printf 'patch' ; return 0 ;;
    esac
    printf 'unknown'
}

# cp_is_release_commit <subject>
cp_is_release_commit () { [[ "$1" =~ $CP_RELEASE_RE ]] ; }

# cp_declares_breaking <subject> -> true when the subject carries '!'
cp_declares_breaking () {
    [[ "$1" =~ ^[A-Za-z]+(\([^\)]+\))?!: ]] && return 0
    return 1
}

# cp_has_breaking_paragraph <msgfile> -> true when the body explains the break.
# Both spellings are accepted deliberately: git's own footer is
# "BREAKING CHANGE:" and "BREAKING-CHANGE:" is the conventional-commits
# equivalent.
cp_has_breaking_paragraph () {
    grep -qiE '^BREAKING[ -]CHANGE:' "$1"
}

# cp_explain_rejection <subject> <msgfile> -> the reason, on stderr
cp_explain_rejection () {
    local subject="$1" msgfile="$2"
    if [[ "$(cp_classify "$subject")" = unknown ]]; then
        cat >&2 <<EOF
Commit subject must follow the conventional-commit format the release tooling
classifies, or the change can never be released automatically:

    <type>[(scope)][!]: <summary>

  types: $CP_TYPES_WORDS
  a scope, when present, must not be empty
  '!' before the colon marks a breaking change (major bump)
  feat -> minor, fix and the rest -> patch

Subject was: $subject

Fix it with: git commit --amend
EOF
        return 0
    fi
    if cp_declares_breaking "$subject" && ! cp_has_breaking_paragraph "$msgfile"; then
        cat >&2 <<EOF
A '!' subject is a breaking change and needs a paragraph explaining it:

    BREAKING CHANGE: what breaks, and what to do instead

Subject was: $subject
EOF
    fi
}

# cp_check_message <msgfile> -> exit 0 when the message may be committed.
# Prints the reason on stderr and returns 1 otherwise.
cp_check_message () {
    local msgfile="$1" subject
    subject="$(sed -n '1p' "$msgfile")"
    case "$(cp_classify "$subject")" in
        unknown) cp_explain_rejection "$subject" "$msgfile" ; return 1 ;;
        # Deliberately accepted: git generated it, or it is a release commit.
        skip) return 0 ;;
    esac
    cp_declares_breaking "$subject" || return 0
    cp_has_breaking_paragraph "$msgfile" && return 0
    cp_explain_rejection "$subject" "$msgfile"
    return 1
}
