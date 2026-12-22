# shellcheck shell=bash
# Shared helpers for the release tooling: bump.sh, release.sh and publish.sh.
# Sourced, never executed. The caller sets -euo pipefail; these helpers die
# loudly instead of returning partial state so a caller can never act on an
# ambiguous answer.
#
# The three ideas this file is built around:
#
#   1. A remote question has three answers: present, absent, unknown. Only a
#      confirmed absence may authorize a create or an upload. A transport error,
#      an auth failure, an unexpected status or unparseable JSON is *unknown*,
#      never "empty".
#   2. The commit policy is one implementation (scripts/lib/commit-policy.sh),
#      shared with the commit-msg hook.
#   3. Secrets never travel in argv. The token goes into a 0600 curl config file
#      named on the command line; the value itself does not.

PR_LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib/commit-policy.sh
. "$PR_LIB_DIR/commit-policy.sh"

# Exit contract for the read-only modes. Publishing has its own vocabulary (it
# either converges or stops with an error), but --check/--plan are used by hooks
# and CI, so their statuses are stable and documented:
#   0  every requested check completed and everything is synchronized
#   1  every check completed and found pending work or drift
#   2  at least one check could not be completed, so the result is unknown
PR_EXIT_OK=0
PR_EXIT_PENDING=1
PR_EXIT_UNKNOWN=2

pr_die  () { printf 'Error: %s\n' "$*" 1>&2 ; exit 1 ; }
pr_warn () { printf 'Warning: %s\n' "$*" 1>&2 ; }
pr_note () { printf '%s\n' "$*" 1>&2 ; }
pr_say  () { printf '%s\n' "$*" ; }
pr_step () { printf '\n== %s\n' "$*" 1>&2 ; }

# Test seams. Every external command that is either destructive or expensive can
# be substituted, so the local tests can prove the orchestration without the
# network, a real forge, or a five-minute cross-build. Defaults are the real
# tools.
PR_CURL="${PR_CURL:-curl}"
PR_GH="${PR_GH:-gh}"
PR_MAKE="${PR_MAKE:-make}"
PR_BUILD_DIST="${PR_BUILD_DIST:-$PR_LIB_DIR/../build-dist.sh}"

PR_SEMVER_RE='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'

pr_at_root () { cd "$(git rev-parse --show-toplevel)" || exit 1 ; }

# --- configuration --------------------------------------------------------

# pr_load_env <file>
#
# Read .env as data, not as shell. The file holds settings, not secrets, so
# executing it bought nothing and meant a line like ` rm -rf` would run. Only
# simple KEY=VALUE lines are accepted; anything else is reported and skipped, and
# values are never expanded.
pr_load_env () {
    local file="$1" line key value name
    [ -f "$file" ] || return 0
    while IFS= read -r line || [ -n "$line" ]; do
        case "$line" in
            ''|'#'*) continue ;;
            export\ *) line="${line#export }" ;;
        esac
        case "$line" in
            *=*) key="${line%%=*}" ; value="${line#*=}" ;;
            *) pr_note "Ignoring unrecognised line in $file: $line" ; continue ;;
        esac
        key="${key%"${key##*[![:space:]]}"}"
        key="${key#"${key%%[![:space:]]*}"}"
        if [[ ! "$key" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]]; then
            pr_note "Ignoring invalid key in $file: $line"
            continue
        fi
        # Strip one layer of matching quotes; never expand anything.
        case "$value" in
            \"*\") value="${value#\"}" ; value="${value%\"}" ;;
            \'*\') value="${value#\'}" ; value="${value%\'}" ;;
        esac
        printf -v "$key" '%s' "$value"
        export "${key?}"
    done < "$file"
}

pr_require_tools () {
    local tool
    for tool in git python3 sha256sum go; do
        command -v "$tool" >/dev/null 2>&1 || pr_die "$tool is required but not on PATH"
    done
}

pr_tmpdir_init () {
    [ -n "${PR_TMP:-}" ] || PR_TMP="$(mktemp -d "${TMPDIR:-/tmp}/zop-publish.XXXXXX")"
    [ -n "${PR_CLEANUP_REGISTERED:-}" ] || {
        PR_CLEANUP_REGISTERED=1
        # shellcheck disable=SC2064
        trap 'pr_cleanup' EXIT
    }
}

# pr_cleanup removes the temporary state: the credential file with the rest, so a
# token is never left behind on disk.
pr_cleanup () {
    local status=$?
    if [ -n "${PR_WORKTREE:-}" ] && [ -d "${PR_WORKTREE:-}" ]; then
        git worktree remove --force "$PR_WORKTREE" >/dev/null 2>&1 || rm -rf "$PR_WORKTREE"
    fi
    [ -z "${PR_TMP:-}" ] || rm -rf "$PR_TMP"
    exit "$status"
}

# --- git / refs -----------------------------------------------------------

pr_require_clean_main () {
    [ -z "$(git status --porcelain --untracked-files=no)" ] ||
        pr_die "Working tree must be clean"
    [ "$(git rev-parse --abbrev-ref HEAD)" = main ] ||
        pr_die "Must be on main branch"
}

# Everything the audit needs about main being in step with origin.
pr_sync () {
    git fetch -q --prune --tags origin main || pr_die "Cannot fetch origin/main"
    pr_require_synced
}

pr_require_synced () {
    local behind ahead
    behind=$(git rev-list --count HEAD..origin/main)
    ahead=$(git rev-list --count origin/main..HEAD)
    [ "$behind" = 0 ] || pr_die "Local main is $behind commit(s) behind origin/main"
    [ "$ahead"  = 0 ] || pr_die "Local main is $ahead commit(s) ahead of origin/main; push first"
}

# The publishing path pushes main itself, so local commits waiting to go out are
# the normal case there; only a diverged (behind) main is unacceptable.
pr_require_not_behind () {
    local behind
    behind=$(git rev-list --count HEAD..origin/main)
    [ "$behind" = 0 ] || pr_die "Local main is $behind commit(s) behind origin/main; pull first"
}

# pr_semver_valid <tag> -> true for a strict stable vX.Y.Z with no leading zeros.
pr_semver_valid () { [[ "$1" =~ $PR_SEMVER_RE ]] ; }

# pr_semver_cmp <a> <b> -> -1, 0 or 1
#
# Explicit component comparison. The toolchain used to sort with `sort -V` and a
# workaround for the `stable` tag, whose ordering is locale- and
# version-dependent enough that a release baseline could change silently.
pr_semver_cmp () {
    pr_semver_valid "$1" || pr_die "pr_semver_cmp: '$1' is not a stable SemVer tag"
    pr_semver_valid "$2" || pr_die "pr_semver_cmp: '$2' is not a stable SemVer tag"
    local a="${1#v}" b="${2#v}"
    local -a ap bp
    IFS=. read -r -a ap <<<"$a"
    IFS=. read -r -a bp <<<"$b"
    local i
    for i in 0 1 2; do
        if [ "${ap[$i]}" -gt "${bp[$i]}" ]; then printf '1' ; return 0 ; fi
        if [ "${ap[$i]}" -lt "${bp[$i]}" ]; then printf '%s' '-1' ; return 0 ; fi
    done
    printf '0'
}

# pr_ge <a> <b> -> true when version a >= version b (semver order).
pr_ge () { [ "$(pr_semver_cmp "$1" "$2")" != -1 ] ; }

# Oldest version the automation is responsible for. Tags below it may predate
# tag hygiene or CI-built artifacts; they are reported, never back-filled, so a
# run can never start rebuilding ancient trees by surprise.
pr_floor () { printf '%s\n' "${PUBLISH_FLOOR:-v0.5.0}" ; }

# Tags that look like releases but are not strict stable SemVer. They are never
# used for anything; they are reported so a `v2.6` or `v2.6.0.0` cannot quietly
# change what "the next version" means.
pr_suspicious_tags () {
    git tag --list 'v*' | while IFS= read -r tag; do
        [ -n "$tag" ] || continue
        pr_semver_valid "$tag" || printf '%s\n' "$tag"
    done
}

# The release baseline is the highest stable tag on the *published main line*,
# not the highest tag that happens to exist in this clone. A tag on an unrelated
# branch, or a local-only tag, must never decide the next public version: those
# are reported (pr_tags_not_on_main_line) and stop the run instead.
pr_highest_tag () {
    local tag highest=""
    while IFS= read -r tag; do
        [ -n "$tag" ] || continue
        pr_semver_valid "$tag" || continue
        if [ -z "$highest" ] || [ "$(pr_semver_cmp "$tag" "$highest")" = 1 ]; then
            highest="$tag"
        fi
    done < <(git tag --merged origin/main 2>/dev/null || git tag --merged HEAD)
    printf '%s\n' "$highest"
}

# Tags that are not reachable from origin/main. They are not part of the release
# line, so they are outside the policy the tooling implements and are reported
# for an explicit operator decision.
pr_tags_not_on_main_line () {
    local tag
    while IFS= read -r tag; do
        [ -n "$tag" ] || continue
        pr_semver_valid "$tag" || continue
        if ! git merge-base --is-ancestor "refs/tags/$tag^{commit}" origin/main 2>/dev/null; then
            printf '%s\n' "$tag"
        fi
    done < <(git tag --list)
}

# --- remote refs ----------------------------------------------------------
#
# Every question about what origin has goes through one cached listing. Asking
# per ref cost one HTTP request per tag, which a rate-limited host answers with
# 429 - and a request that failed says nothing about the ref, so it is *unknown*
# rather than absent. A failed listing stops the run instead of reporting drift.
#
# PR_LS_REMOTE is the seam the tests use to fail or count the listing.

PR_LS_REMOTE="${PR_LS_REMOTE:-}"
PR_REMOTE_REFS=""           # the cached ref listing of origin
PR_REMOTE_LOADED=0
PR_REMOTE_ERROR=""          # why the listing failed; empty when it did not
PR_REMOTE_UNKNOWN=()        # reasons origin could not be asked

# pr_ls_remote <args...> is the one command that asks origin about its refs.
pr_ls_remote () {
    if [ -n "$PR_LS_REMOTE" ]; then
        "$PR_LS_REMOTE" "$@"
    else
        git ls-remote "$@"
    fi
}

# pr_remote_refs_reset forgets the cached listing. Anything that changes the
# remote (a push) resets it, so the next question is answered, not remembered.
pr_remote_refs_reset () { PR_REMOTE_REFS="" ; PR_REMOTE_LOADED=0 ; PR_REMOTE_ERROR="" ; }

# pr_remote_refs_load -> 0 when the listing is known, 1 when it is unknown.
# Loaded once, so a repository with fifty tags costs one request.
pr_remote_refs_load () {
    [ "$PR_REMOTE_LOADED" = 1 ] || {
        PR_REMOTE_LOADED=1
        local out
        if out="$(pr_ls_remote --heads --tags origin 2>&1)"; then
            PR_REMOTE_REFS="$out"
            PR_REMOTE_ERROR=""
        else
            # Keep the sentence, not the ref lines a partial listing printed.
            PR_REMOTE_ERROR="$(printf '%s' "$out" | grep -vE '^[0-9a-f]{40}' | head -n 1 | tr -d '\r')"
            [ -n "$PR_REMOTE_ERROR" ] || PR_REMOTE_ERROR="git ls-remote failed"
            PR_REMOTE_ERROR="${PR_REMOTE_ERROR#error: }"
        fi
    }
    [ -z "$PR_REMOTE_ERROR" ]
}

# pr_remote_unknown <reason> records a question the remote could not answer,
# once per distinct reason, so the report stays readable.
pr_remote_unknown () {
    local line
    for line in "${PR_REMOTE_UNKNOWN[@]:-}"; do
        [ "$line" = "$1" ] && return 0
    done
    PR_REMOTE_UNKNOWN+=("$1")
}

pr_highest_remote_tag () {
    local tag highest=""
    pr_remote_refs_load || { pr_remote_unknown "origin refs: $PR_REMOTE_ERROR" ; return 1 ; }
    while IFS= read -r tag; do
        [ -n "$tag" ] || continue
        pr_semver_valid "$tag" || continue
        if [ -z "$highest" ] || [ "$(pr_semver_cmp "$tag" "$highest")" = 1 ]; then
            highest="$tag"
        fi
    done < <(printf '%s\n' "$PR_REMOTE_REFS" |
        awk '$2 ~ /^refs\/tags\// {sub(/^refs\/tags\//, "", $2); print $2}')
    printf '%s\n' "$highest"
}

pr_lowest_tag () {
    local tag lowest=""
    while IFS= read -r tag; do
        [ -n "$tag" ] || continue
        pr_semver_valid "$tag" || continue
        if [ -z "$lowest" ] || [ "$(pr_semver_cmp "$tag" "$lowest")" = -1 ]; then
            lowest="$tag"
        fi
    done < <(git tag --list)
    printf '%s\n' "$lowest"
}

# pr_release_commits -> "hash|vX.Y.Z" for every release commit at or above the
# oldest tag that exists. History before tag hygiene began (v1.1.0-v2.0.0 were
# tagged nowhere) is deliberately out of scope: demanding tags for it would make
# every check fail forever.
pr_release_commits () {
    local floor version hash
    floor="$(pr_lowest_tag)"
    git log origin/main --no-merges --pretty='%H|%s' 2>/dev/null |
        grep -E '\|chore: release v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' |
        sed 's/|chore: release /|/' |
        while IFS='|' read -r hash version; do
            [ -n "$hash" ] || continue
            if [ -n "$floor" ] && [ "$(pr_semver_cmp "$version" "$floor")" = -1 ]; then
                continue
            fi
            printf '%s|%s\n' "$hash" "$version"
        done
}

pr_tag_commit () { git rev-parse -q --verify "refs/tags/$1^{commit}" 2>/dev/null ; }
pr_tag_object () { git rev-parse -q --verify "refs/tags/$1" 2>/dev/null ; }

# pr_remote_tag_commit <tag> -> the *peeled commit* the remote tag points at.
# The remote's representation of an annotated tag differs from the local tag
# object even when both name the same commit, so the comparison is always on the
# commit. Empty means confirmed absence; nonzero means the remote is unknown.
pr_remote_tag_commit () {
    local sha
    if ! pr_remote_refs_load; then
        pr_remote_unknown "origin refs: $PR_REMOTE_ERROR"
        return 1
    fi
    sha="$(printf '%s\n' "$PR_REMOTE_REFS" | awk -v t="refs/tags/$1^{}" '$2 == t {print $1; exit}')"
    [ -n "$sha" ] ||
        sha="$(printf '%s\n' "$PR_REMOTE_REFS" | awk -v t="refs/tags/$1" '$2 == t {print $1; exit}')"
    printf '%s\n' "$sha"
}

pr_remote_branch_commit () {
    local sha
    if ! pr_remote_refs_load; then
        pr_remote_unknown "origin refs: $PR_REMOTE_ERROR"
        return 1
    fi
    sha="$(printf '%s\n' "$PR_REMOTE_REFS" | awk -v r="refs/heads/$1" '$2 == r {print $1; exit}')"
    printf '%s\n' "$sha"
}

# --- version planning -----------------------------------------------------

# pr_classify <subject> -> major | minor | patch | skip | unknown
# Retained as the release-tooling name; the implementation is the shared policy.
pr_classify () { cp_classify "$1" ; }

# pr_desc <subject> -> the bullet text, without the type prefix and its space.
pr_desc () { local t="${1#*:}" ; printf '%s' "${t# }" ; }

# pr_next_version <current> <major|minor|patch>
pr_next_version () {
    local cur="${1#v}" m n p
    m="${cur%%.*}" ; n="${cur#*.}" ; p="${n#*.}" ; n="${n%%.*}"
    case "$2" in
        major) printf 'v%d.0.0\n' "$((m + 1))" ;;
        minor) printf 'v%d.%d.0\n' "$m" "$((n + 1))" ;;
        patch) printf 'v%d.%d.%d\n' "$m" "$n" "$((p + 1))" ;;
        *) pr_die "pr_next_version: unknown bump '$2'" ;;
    esac
}

# pr_plan_section <version> <range> -> the changelog section for that range on stdout.
# Classifies every commit; an unclassifiable subject is fatal, because guessing
# the bump type is exactly what the automation must never do.
pr_plan_section () {
    local version="$1" range="$2" line hash subject kind feats="" fixes="" others="" unknown=""
    while IFS= read -r line; do
        [ -n "$line" ] || continue
        hash="${line%%|*}"
        subject="${line#*|}"
        kind="$(pr_classify "$subject")"
        case "$kind" in
            skip) continue ;;
            unknown) unknown="$unknown  $hash $subject\n" ; continue ;;
            major|minor) feats="$feats- $(pr_desc "$subject") ($hash)\n" ;;
            patch)
                case "$subject" in
                    fix*) fixes="$fixes- $(pr_desc "$subject") ($hash)\n" ;;
                    *)    others="$others- $(pr_desc "$subject") ($hash)\n" ;;
                esac ;;
        esac
    done < <(git log --no-merges --pretty='%h|%s' "$range")

    [ -z "$unknown" ] || pr_die "$(printf 'Cannot classify these commits; the release tooling will not guess:\n%b' "$unknown")Fix the subjects (or rerun scripts/bump.sh interactively for a one-off) and try again."
    [ -n "$feats$fixes$others" ] || pr_die "No commit in $range survived classification; nothing to record"

    local section="## $version ($(date +%F))"
    [ -z "$feats" ]  || section="$section\n\n### Features\n\n${feats%\\n}"
    [ -z "$fixes" ]  || section="$section\n\n### Fixes\n\n${fixes%\\n}"
    [ -z "$others" ] || section="$section\n\n### Other changes\n\n${others%\\n}"
    printf '%b\n' "$section"
}

# pr_bump_of <range> -> major|minor|patch (or nothing when the range is only
# skipped commits). major > minor > patch.
pr_bump_of () {
    local line subject kind major=0 minor=0 any=0
    while IFS= read -r line; do
        [ -n "$line" ] || continue
        subject="${line#*|}"
        kind="$(pr_classify "$subject")"
        case "$kind" in
            major) major=1 ; any=1 ;;
            minor) minor=1 ; any=1 ;;
            patch) any=1 ;;
            unknown) pr_die "Cannot classify commit: $subject" ;;
        esac
    done < <(git log --no-merges --pretty='%h|%s' "$1")
    if [ "$major" = 1 ]; then printf 'major'
    elif [ "$minor" = 1 ]; then printf 'minor'
    elif [ "$any" = 1 ]; then printf 'patch'
    fi
}

# pr_changelog_section <file> <version> -> the body of "## <version>" on stdout.
pr_changelog_section () {
    awk -v v="## $2" '
        index($0, v) == 1 {
            c = substr($0, length(v) + 1, 1)
            if (c == "" || c == " ") { f = 1; print; next }
        }
        f && /^## / { exit }
        f { print }
    ' "$1"
}

# pr_cut_release: changelog section + release commit + annotated tag.
# Nothing is pushed, nothing is built. Prints the new version on stdout and
# every human-facing line on stderr, so callers can capture the version alone.
pr_cut_release () {
    pr_require_clean_main
    if [ "${PR_ALLOW_AHEAD:-0}" = 1 ]; then pr_require_not_behind; else pr_require_synced; fi

    local last range bump version section
    last="$(pr_highest_tag)"
    range="${last:+$last..}HEAD"
    [ -n "$(git log --no-merges --oneline "$range" 2>/dev/null)" ] ||
        pr_die "No commits since ${last:-the start}; nothing to bump"

    bump="$(pr_bump_of "$range")"
    [ -n "$bump" ] || pr_die "Commits since ${last:-the start} only carry release commits; nothing to bump"
    version="$(pr_next_version "${last:-v0.0.0}" "$bump")"

    git rev-parse -q --verify "refs/tags/$version" >/dev/null && pr_die "Tag $version already exists"
    grep -q "^## $version" CHANGELOG.md 2>/dev/null && pr_die "CHANGELOG.md already has a $version section; was a bump interrupted?"

    section="$(pr_plan_section "$version" "$range")"
    awk -v sec="$section" '
        /^# Changelog$/ { print; print ""; printf "%s\n", sec; print ""; next }
        { print }
    ' CHANGELOG.md > CHANGELOG.md.tmp
    mv CHANGELOG.md.tmp CHANGELOG.md

    [[ "$(grep -m1 '^## ' CHANGELOG.md)" == "## $version"* ]] ||
        pr_die "Failed to insert the $version section into CHANGELOG.md"

    git add CHANGELOG.md
    git commit -q -m "chore: release $version"
    git tag -a "$version" -m "Release $version"
    pr_note "Cut $version ($bump bump) from ${last:-the start}; tag created locally"
    printf '%s\n' "$version"
}

# --- forge API: present / absent / unknown --------------------------------

# pr_forge_init derives the API root from origin.
# Forge state for the current version. Initialised empty so `set -u` cannot turn
# "not looked up yet" into a crash in the middle of a run.
PR_RELEASE_JSON=""
PR_STATE_REASON=""
PR_HTTP_CODE=""
PR_HTTP_BODY=""
PR_HTTP_ERR=""
PR_TOKEN_READY=0
PR_STATE=""

pr_forge_init () {
    local url
    url="$(git remote get-url origin)" || pr_die "No origin remote"
    url="${url%.git}"
    PR_OWNER="${url%/*}" ; PR_OWNER="${PR_OWNER##*[/:]}"
    PR_REPO="${url##*[/:]}"
    PR_API="https://api.github.com/repos/$PR_OWNER/$PR_REPO"
    # Asset bytes go to a different host than the REST API on GitHub, and the
    # body is the file itself rather than multipart form data.
    PR_UPLOAD_API="https://uploads.github.com/repos/$PR_OWNER/$PR_REPO"
    PR_WEB="https://github.com/$PR_OWNER/$PR_REPO"
}

# pr_token_read -> the release token on stdout, empty when there is none.
#
# Resolution order: GITHUB_TOKEN, then GH_TOKEN from the environment, then the
# token the GitHub CLI already holds (`gh auth token`). Nothing is prompted for
# and the value is never echoed.
pr_token_read () {
    local tok=""
    if [ -n "${GITHUB_TOKEN:-}" ]; then
        tok="$GITHUB_TOKEN"
    elif [ -n "${GH_TOKEN:-}" ]; then
        tok="$GH_TOKEN"
    else
        tok="$("$PR_GH" auth token 2>/dev/null || true)"
    fi
    printf '%s' "$tok"
}

# pr_write_curlrc <path> <token>
#
# The credential file curl reads through --config. The token goes in a 0600 file
# and never into an argv, a child's environment or a URL.
pr_write_curlrc () {
    local path="$1" tok="$2"
    ( umask 077
      printf 'header = "Authorization: Bearer %s"\n' "$tok" > "$path"
      printf 'header = "Accept: application/vnd.github+json"\n' >> "$path"
      printf 'header = "X-GitHub-Api-Version: 2022-11-28"\n' >> "$path" )
    chmod 600 "$path"
}

# pr_token: the GitHub token, with an error that names the fix. Called before
# any build so a missing credential cannot eat a five-minute test run.
#
# The value is never echoed, never exported into a child's environment, and never
# placed in an argv. It is written to a 0600 curl config which curl reads through
# --config, so `ps` shows the path rather than the secret.
pr_token_init () {
    local tok
    pr_tmpdir_init
    # Tracing stays off while a token is in scope: `set -x` in a caller must not
    # be able to print it.
    set +x
    tok="$(pr_token_read)"
    [ -n "$tok" ] ||
        pr_die "No GitHub token available: export GITHUB_TOKEN (or GH_TOKEN), or run 'gh auth login'. Nothing was changed."
    PR_CURL_CONFIG="$PR_TMP/curlrc"
    pr_write_curlrc "$PR_CURL_CONFIG" "$tok"
    unset tok
    PR_TOKEN_READY=1
}

# pr_token_optional: resolve a token when one is available, without failing or
# prompting interactively. Read-only modes use it so `--check` still works
# without a token, but the result is reported as *unknown*, never as clean.
pr_token_optional () {
    local tok
    pr_tmpdir_init
    set +x
    tok="$(pr_token_read)"
    [ -n "$tok" ] || return 1
    PR_CURL_CONFIG="$PR_TMP/curlrc-optional"
    pr_write_curlrc "$PR_CURL_CONFIG" "$tok"
    unset tok
    PR_TOKEN_READY=1
    return 0
}

# pr_http <METHOD> <path> [curl args...]
#
# Sets PR_HTTP_CODE (000 for a transport failure) and PR_HTTP_BODY. Diagnostics
# go to PR_HTTP_ERR and never include the request headers or the body.
pr_http () {
    local method="$1" path="$2" outfile status url
    shift 2
    pr_tmpdir_init
    case "$path" in
        http://*|https://*) url="$path" ;;
        *) url="$PR_API$path" ;;
    esac
    outfile="$(mktemp "$PR_TMP/http.XXXXXX")"
    set +x
    status="$("$PR_CURL" -sS --max-time "${PR_HTTP_TIMEOUT:-60}" \
        --config "$PR_CURL_CONFIG" \
        -o "$outfile" -w '%{http_code}' \
        -X "$method" "$url" "$@" 2>"$PR_TMP/http.err")" || {
        PR_HTTP_CODE=000
        PR_HTTP_BODY=""
        PR_HTTP_ERR="transport failure: $(head -c 300 "$PR_TMP/http.err" 2>/dev/null)"
        rm -f "$outfile"
        return 0
    }
    PR_HTTP_CODE="$status"
    PR_HTTP_BODY="$(cat "$outfile")"
    PR_HTTP_ERR=""
    rm -f "$outfile"
}

# pr_validate_release_json <file> -> prints "ok", or the reason it is unusable.
pr_validate_release_json () {
    python3 - "$1" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1]))
except Exception as exc:
    print("invalid JSON: %s" % exc)
    sys.exit(0)
if not isinstance(doc, dict):
    print("release is not a JSON object")
    sys.exit(0)
rid = doc.get("id")
if not isinstance(rid, int) or isinstance(rid, bool) or rid <= 0:
    print("missing or invalid release id")
    sys.exit(0)
assets = doc.get("assets")
if assets is None:
    print("missing assets array")
    sys.exit(0)
if not isinstance(assets, list):
    print("assets is not an array")
    sys.exit(0)
for asset in assets:
    if not isinstance(asset, dict) or not isinstance(asset.get("name"), str) or not asset["name"]:
        print("malformed asset entry: %r" % (asset,))
        sys.exit(0)
    if not isinstance(asset.get("size"), int) or isinstance(asset.get("size"), bool):
        print("asset %s has no integer size" % asset["name"])
        sys.exit(0)
print("ok")
PY
}

# pr_release_state <version>
#
# Sets PR_STATE to present, absent or unknown — and on present, PR_RELEASE_JSON
# to the validated release object. On unknown, PR_STATE_REASON says what could
# not be determined and why.
#
# The answer is a global rather than stdout on purpose: `state="$(...)"` runs in
# a subshell, so the parsed JSON would be thrown away and every caller would see
# an empty release. That is precisely how "unknown" turns into "absent" in a
# shell codebase, so the state and the object travel together.
pr_release_state () {
    local version="$1" reason
    PR_RELEASE_JSON=""
    PR_STATE_REASON=""
    pr_http GET "/releases/tags/$version"
    case "$PR_HTTP_CODE" in
        200)
            printf '%s' "$PR_HTTP_BODY" > "$PR_TMP/release.json"
            reason="$(pr_validate_release_json "$PR_TMP/release.json")"
            if [ "$reason" = ok ]; then
                PR_RELEASE_JSON="$PR_HTTP_BODY"
                PR_STATE=present
                return 0
            fi
            PR_STATE_REASON="GET releases/tags/$version returned an unusable response: $reason"
            pr_warn "$PR_STATE_REASON"
            PR_STATE=unknown
            ;;
        404)
            PR_STATE=absent
            ;;
        000)
            PR_STATE_REASON="GET releases/tags/$version could not reach the forge: $PR_HTTP_ERR"
            pr_warn "$PR_STATE_REASON"
            PR_STATE=unknown
            ;;
        401|403)
            PR_STATE_REASON="GET releases/tags/$version was refused (HTTP $PR_HTTP_CODE): the token is missing, expired or lacks access"
            pr_warn "$PR_STATE_REASON"
            PR_STATE=unknown
            ;;
        *)
            PR_STATE_REASON="GET releases/tags/$version answered HTTP $PR_HTTP_CODE"
            pr_warn "$PR_STATE_REASON"
            PR_STATE=unknown
            ;;
    esac
}

# pr_release_id <version> -> the release id on stdout. Dies when the state is
# unknown: an empty id means "absent", and absence is what authorizes a create.
pr_release_id () {
    pr_release_state "$1"
    case "$PR_STATE" in
        present) printf '%s' "$PR_RELEASE_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])' ;;
        absent)  : ;;
        *)       pr_die "Cannot determine whether release $1 exists: $PR_STATE_REASON" ;;
    esac
}

# pr_release_assets <version> -> "name<TAB>size" per asset on stdout.
pr_release_assets () {
    pr_release_state "$1"
    case "$PR_STATE" in
        present)
            printf '%s' "$PR_RELEASE_JSON" | python3 -c '
import json, sys
data = sys.stdin.read().strip()
if not data:
    sys.exit("empty release object")
for asset in json.loads(data).get("assets") or []:
    print("%s\t%s" % (asset["name"], asset["size"]))'
            ;;
        absent) : ;;
        *)      pr_die "Cannot determine the assets of release $1: $PR_STATE_REASON" ;;
    esac
}

# The fourteen artifacts every release carries: seven files, each with a
# separate .sha256 checksum. The manifest is uploaded last and is not part of
# this list: it is the completion record for these fourteen.
pr_expected_assets () {
    local arch variant name
    for arch in amd64 arm64; do
        printf 'zop-linux-%s\n' "$arch"
        printf 'zop-linux-%s.sha256\n' "$arch"
        printf 'zop-linux-%s-whisperonly\n' "$arch"
        printf 'zop-linux-%s-whisperonly.sha256\n' "$arch"
        printf 'zop-linux-%s-novoice\n' "$arch"
        printf 'zop-linux-%s-novoice.sha256\n' "$arch"
    done
    printf 'zop-android-arm64.apk\n'
    printf 'zop-android-arm64.apk.sha256\n'
}

# Name of the published completion manifest.
pr_manifest_asset () { printf 'zop-manifest.json\n' ; }

pr_sha256_file () { sha256sum "$1" | awk '{print $1}' ; }

# pr_list_contains <newline-list> <value> -> true when the list has that line.
#
# Deliberately not `... | grep -qx`: the scripts run with `set -o pipefail`, and
# `grep -q` exits at the first match, so the producer gets SIGPIPE and the
# pipeline reports failure precisely when the match *was* found. That false
# negative made an uploaded asset look missing, and it only showed up when the
# match was early enough in the stream.
pr_list_contains () {
    local line
    while IFS= read -r line; do
        if [ "$line" = "$2" ]; then
            return 0
        fi
    done <<<"$1"
    return 1
}

# pr_verify_checksum_file <sha256 file> <artifact file>
# Checks both halves of the contract: the checksum names the intended artifact,
# and its digest is the artifact's digest. A `.sha256` next to the wrong binary
# is exactly the corruption a name-only check lets through.
pr_verify_checksum_file () {
    local checksum="$1" artifact="$2" line named digest actual
    line="$(head -1 "$checksum")"
    # sha256sum writes optional binary-mode marker `*` before the name.
    named="$(printf '%s' "$line" | awk '{print $2}')"
    named="${named#\*}"
    digest="$(printf '%s' "$line" | awk '{print $1}')"
    [ -n "$named" ] || { printf 'checksum file %s is empty\n' "$checksum" ; return 1 ; }
    [ "$named" = "$(basename "$artifact")" ] ||
        { printf '%s names %s, not %s\n' "$checksum" "$named" "$(basename "$artifact")" ; return 1 ; }
    actual="$(pr_sha256_file "$artifact")"
    [ "$digest" = "$actual" ] ||
        { printf '%s records %s but %s hashes to %s\n' "$checksum" "$digest" "$artifact" "$actual" ; return 1 ; }
    return 0
}

# pr_http_download <url> <outfile>
#
# A binary-safe download. Response bodies are read into shell variables
# elsewhere, which cannot carry NUL bytes; a zip can, so verification downloads
# go straight to a file.
pr_http_download () {
    local url="$1" outfile="$2"
    pr_tmpdir_init
    set +x
    if ! "$PR_CURL" -fsSL --max-time "${PR_HTTP_TIMEOUT:-300}" \
        --config "$PR_CURL_CONFIG" -o "$outfile" "$url" 2>"$PR_TMP/download.err"; then
        PR_HTTP_ERR="download failed: $(head -c 300 "$PR_TMP/download.err" 2>/dev/null)"
        return 1
    fi
    return 0
}

# pr_asset_url <version> <name> -> the URL that serves the asset's bytes.
pr_asset_url () {
    local version="$1" name="$2" url json
    json="${PR_RELEASE_JSON:-}"
    [ -n "$json" ] || json='{}'
    url="$(printf '%s' "$json" | python3 -c '
import json, sys
name = sys.argv[1]
try:
    doc = json.load(sys.stdin)
except Exception:
    doc = {}
for asset in doc.get("assets") or []:
    if asset.get("name") == name:
        print(asset.get("browser_download_url") or "")
        break
' "$name")"
    [ -n "$url" ] || url="$PR_WEB/releases/download/$version/$name"
    printf '%s\n' "$url"
}

# pr_release_asset_names_by_id <release id> -> one asset name per line.
#
# By id rather than by tag: the upload path only has the release id, and it asks
# this after a refused upload to tell "already there" from a real error.
pr_release_asset_names_by_id () {
    local id="$1"
    pr_http GET "/releases/$id/assets?per_page=100"
    [ "$PR_HTTP_CODE" = 200 ] || return 1
    printf '%s' "$PR_HTTP_BODY" | python3 -c '
import json, sys
doc = json.load(sys.stdin)
if not isinstance(doc, list):
    sys.exit(1)
for asset in doc:
    print(asset["name"])'
}
