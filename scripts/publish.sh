#!/usr/bin/env bash
# The one command that ships a release: audit, candidate, isolated gate, build,
# publish refs, reconcile the release, upload and verify.
#
# It converges instead of stepping through a script: git refs and the forge API
# are the only state, so running it again after a crash, a missing token,
# or a half-finished upload continues where the last run stopped and
# never publishes anything twice.
#
#   scripts/publish.sh              cut and publish everything pending
#   scripts/publish.sh --plan       print what would happen; changes nothing
#   scripts/publish.sh --check      report pending work and drift (exit 0/1/2)
#   scripts/publish.sh --repair     create missing tags, upload missing assets
#   scripts/publish.sh --retrofit   record the completion manifest for releases
#                                   published before manifests existed; nothing
#                                   else is cut, moved or uploaded
#   scripts/publish.sh --only vX.Y.Z  publish one already-cut version
#   scripts/publish.sh --prebuilt     use artifacts already staged in dist/vX.Y.Z/
#                                     (built by the CI matrix jobs) instead of
#                                     gating and building this machine
#   scripts/publish.sh --no-publish   cut, gate and push refs only
#   scripts/publish.sh --no-fetch     inspect local refs only (remote is unknown)
#
# Order for a new release (each step must pass before the next runs):
#   1. audit local refs, tags, changelog and (when reachable) the forge
#   2. create the local candidate commit + tag; nothing is pushed
#   3. materialise that exact commit in a throwaway worktree and run the gate
#      and the artifact build there
#   4. write the expected-artifact manifest from those exact bytes
#   5. push main and the tag atomically, then re-read both refs
#   6. create/reconcile the release object and its notes
#   7. verify or upload each asset by content, upload the manifest last, and
#      re-read the complete remote set
#
# Safety: never force-pushes, never moves or deletes a tag, never overwrites an
# existing release asset, and refuses to run on a dirty tree, a diverged main, a
# failing gate, or a remote state it could not determine.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib/publish-common.sh
. "$SCRIPT_DIR/lib/publish-common.sh"

pr_tmpdir_init
pr_require_tools

# Repo settings live in ./.env, which is read as data: it is never executed, so
# a value cannot be interpolated by accident. The GitHub token is not kept
# there: it comes from GITHUB_TOKEN or GH_TOKEN in the environment, or from
# `gh auth token` when neither is set.
pr_load_env ./.env

ACTION=publish
ONLY=""
DO_FETCH=1
NO_PUBLISH=0
PREBUILT=0
# Absolute: the artifact build runs inside a throwaway worktree, so a relative
# output path would land there instead of next to the repository's dist/.
DIST="$(pwd)/dist"

usage () {
    # Print the leading comment block only. A fixed line range leaked the
    # `set -` line and the cd into --help as soon as the header grew.
    awk 'NR > 1 && /^#/ { sub(/^# ?/, ""); print; next } NR > 1 { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
    case "$1" in
        --plan)       ACTION=plan ;;
        --check)      ACTION=check ;;
        --repair)     ACTION=repair ;;
        --retrofit)   ACTION=retrofit ;;
        --only)       ONLY="${2:?--only needs a version}" ; shift ;;
        --prebuilt)   PREBUILT=1 ;;
        --no-publish) NO_PUBLISH=1 ;;
        --no-fetch)   DO_FETCH=0 ;;
        --help|-h)    usage ; exit 0 ;;
        *) printf 'Error: unknown argument %s\n\n' "$1" >&2 ; usage >&2 ; exit 1 ;;
    esac
    shift
done

LAST_TAG=""
PENDING=""            # "hash|subject|kind" lines of commits a release would cover
NEXT_BUMP=""
NEXT_VERSION=""
DRIFT=()              # human-readable drift lines
SUSPICIOUS=()         # tag-looking names that are not stable SemVer
UNPUBLISHED=()        # tags whose release is confirmed absent
INCOMPLETE=()         # tags whose release exists but is missing expected assets
UNKNOWN=()            # remote checks that could not be completed, with reasons
CANDIDATE=""          # a local-only release tag that is valid resumable state

# --- audit ----------------------------------------------------------------

audit_git () {
    LAST_TAG="$(pr_highest_tag)"
    local range="${LAST_TAG:+$LAST_TAG..}HEAD" line hash subject kind
    PENDING=""
    while IFS= read -r line; do
        [ -n "$line" ] || continue
        hash="${line%%|*}" ; subject="${line#*|}"
        kind="$(pr_classify "$subject")"
        [ "$kind" = skip ] && continue
        [ "$kind" = unknown ] && pr_die "Cannot classify commit $hash: $subject; fix the subject and try again"
        PENDING+="$hash|$subject|$kind"$'\n'
    done < <(git log --no-merges --pretty='%h|%s' "$range")
    if [ -n "$PENDING" ]; then
        NEXT_BUMP="$(pr_bump_of "$range")"
        NEXT_VERSION="$(pr_next_version "${LAST_TAG:-v0.0.0}" "$NEXT_BUMP")"
    fi
}

# Release commits on the published main line must have a tag, the tag must point
# at that commit, the remote tag must name the same commit, and the changelog
# must describe it. Every gap here is what left v2.1-v2.4 unpublishable.
audit_tags () {
    local line hash subject version tag_commit remote_main remote_tag
    if ! pr_remote_refs_load; then
        pr_remote_unknown "origin refs: $PR_REMOTE_ERROR"
        return 0
    fi
    remote_main="$(pr_remote_branch_commit main || true)"
    while IFS= read -r line; do
        [ -n "$line" ] || continue
        hash="${line%%|*}" ; subject="${line#*|}" ; version="${subject#chore: release }"
        tag_commit="$(pr_tag_commit "$version" || true)"
        if [ -z "$tag_commit" ]; then
            DRIFT+=("$version: release commit $hash has no tag")
            continue
        fi
        if [ "$tag_commit" != "$hash" ]; then
            DRIFT+=("$version: tag points at $tag_commit but its release commit is $hash")
            continue
        fi
        if [ "$DO_FETCH" = 1 ]; then
            remote_tag="$(pr_remote_tag_commit "$version" || true)"
            [ -n "$remote_tag" ] || DRIFT+=("$version: tag exists locally but not on origin")
            if [ -n "$remote_tag" ] && [ "$remote_tag" != "$tag_commit" ]; then
                DRIFT+=("$version: origin's tag names $remote_tag but the local tag names $tag_commit")
            fi
        fi
        grep -qE "^## ${version//./\\.}( |\$)" CHANGELOG.md 2>/dev/null ||
            DRIFT+=("$version: no '## $version' section in CHANGELOG.md")
    done < <(pr_release_commits)
}

# A local tag that is not on the remote is either a resumable candidate or
# drift. Only a tag whose commit really is an unpublished release commit, with
# its changelog section and the branch pointing at it, may be resumed.
audit_candidates () {
    local tag commit subject remote_tag candidates=() local_only=()
    if ! pr_remote_refs_load; then
        pr_remote_unknown "origin refs: $PR_REMOTE_ERROR"
        return 0
    fi
    while IFS= read -r tag; do
        [ -n "$tag" ] || continue
        pr_semver_valid "$tag" || continue
        pr_ge "$tag" "$(pr_floor)" || continue
        commit="$(pr_tag_commit "$tag" || true)"
        [ -n "$commit" ] || continue
        remote_tag="$(pr_remote_tag_commit "$tag" || true)"
        [ -z "$remote_tag" ] || continue
        local_only+=("$tag")
        subject="$(git log -1 --pretty='%s' "$commit")"
        [ "$subject" = "chore: release $tag" ] || continue
        git merge-base --is-ancestor origin/main "$commit" 2>/dev/null || continue
        grep -qE "^## ${tag//./\\.}( |\$)" CHANGELOG.md 2>/dev/null || continue
        candidates+=("$tag")
    done < <(git tag --list)

    if [ ${#candidates[@]} -gt 1 ]; then
        pr_die "Several unpublished release tags look resumable (${candidates[*]}); run with --only <version> to choose one"
    fi
    if [ ${#candidates[@]} -eq 1 ]; then
        CANDIDATE="${candidates[0]}"
        pr_note "Found an unpublished candidate: $CANDIDATE at $(pr_tag_commit "$CANDIDATE")"
    fi
    for tag in "${local_only[@]:-}"; do
        [ -n "$tag" ] || continue
        [ "$tag" = "$CANDIDATE" ] && continue
        DRIFT+=("$tag: tag exists locally but not on origin, and it is not a resumable release candidate")
    done
}

# A strict release tag that is not reachable from the published main line is
# outside the single-main-line policy: report it rather than let it pick the next
# version. An unpublished candidate is the one allowed exception.
audit_baseline_tags () {
    local tag
    while IFS= read -r tag; do
        [ -n "$tag" ] || continue
        [ "$tag" = "$CANDIDATE" ] && continue
        DRIFT+=("$tag: not reachable from origin/main, so it is not on the release line and cannot select the next version")
    done < <(pr_tags_not_on_main_line)
}

audit_suspicious_tags () {
    local tag
    while IFS= read -r tag; do
        [ -n "$tag" ] || continue
        SUSPICIOUS+=("$tag")
    done < <(pr_suspicious_tags)
}

# Forge state per published tag. Confirmed absence is the only answer that
# authorizes a back-fill; an unavailable token or a failed request is unknown and
# stops publication.
audit_forge () {
    local tag floor name missing assets
    floor="$(pr_floor)"
    UNPUBLISHED=()
    INCOMPLETE=()
    pr_forge_init
    while IFS= read -r tag; do
        [ -n "$tag" ] || continue
        pr_semver_valid "$tag" || continue
        pr_ge "$tag" "$floor" || continue
        [ -n "$(pr_remote_tag_commit "$tag")" ] || continue
        pr_release_state "$tag"
        case "$PR_STATE" in
            present)
                # A release that exists but is missing expected assets is not
                # done: a crash between two uploads leaves exactly this state,
                # and "the release object exists" must not read as "released".
                missing=0
                assets="$(pr_release_assets "$tag" | cut -f1)"
                while IFS= read -r name; do
                    [ -n "$name" ] || continue
                    if ! pr_list_contains "$assets" "$name"; then
                        pr_warn "$tag: expected asset $name is missing"
                        missing=1
                    fi
                done < <(pr_expected_assets ; pr_manifest_asset)
                [ "$missing" = 0 ] || INCOMPLETE+=("$tag")
                ;;
            absent)  UNPUBLISHED+=("$tag") ;;
            *)       UNKNOWN+=("release $tag: $PR_STATE_REASON") ;;
        esac
    done < <(git tag --list)
}

# require_remote_known stops the publishing modes when origin could not be asked
# about its refs: an empty answer from a failed listing is not an absent tag, and
# proving drift from it would report a lie.
require_remote_known () {
    [ ${#PR_REMOTE_UNKNOWN[@]} -eq 0 ] && return 0
    printf 'Error: the remote refs could not be read, so nothing was assumed missing:\n' >&2
    printf '  %s\n' "${PR_REMOTE_UNKNOWN[@]}" >&2
    pr_die "A failed request is unknown, not absence; fix the remote access and rerun"
}

report_audit () {
    local n=0 line tag
    while IFS= read -r line; do n=$((n + 1)) ; done < <(printf '%s' "$PENDING")
    if [ -z "$PENDING" ]; then
        pr_say "Commits needing a release: none (highest tag ${LAST_TAG:-none})"
    else
        pr_say "Commits needing a release: $n since ${LAST_TAG:-the start} -> $NEXT_VERSION ($NEXT_BUMP)"
        printf '%s' "$PENDING" | while IFS='|' read -r hash subject kind; do
            [ -n "$hash" ] && printf '  %s %s [%s]\n' "$hash" "$subject" "$kind"
        done
    fi
    if [ -n "$CANDIDATE" ]; then
        pr_say "Resumable candidate: $CANDIDATE (local tag only, gated before any push)"
    fi
    if [ ${#SUSPICIOUS[@]} -gt 0 ]; then
        pr_say "Tags that look like releases but are not stable vX.Y.Z (ignored for the baseline):"
        printf '  %s\n' "${SUSPICIOUS[@]}"
    fi
    if [ ${#DRIFT[@]} -gt 0 ]; then
        pr_say "Drift (run with --repair to fix what is fixable):"
        printf '  %s\n' "${DRIFT[@]}"
    fi
    if [ ${#UNKNOWN[@]} -gt 0 ]; then
        pr_say "Remote checks that could not be completed (result unknown):"
        printf '  %s\n' "${UNKNOWN[@]}"
    else
        if [ ${#UNPUBLISHED[@]} -gt 0 ]; then
            pr_say "Tags with no GitHub release: ${UNPUBLISHED[*]}"
        elif [ ${#INCOMPLETE[@]} -gt 0 ]; then
            pr_say "Tags with an incomplete release: ${INCOMPLETE[*]}"
        else
            pr_say "Tags with no GitHub release and no incomplete release: none (at or above $(pr_floor))"
        fi
    fi
}

# --- candidate, gate and artifacts ----------------------------------------

# pr_toolchain_json -> the toolchain the artifacts were built with, as JSON.
#
# The pinned image is the toolchain when Docker builds are enabled; its id is
# recorded so a manifest says exactly which compiler produced those bytes. When
# Docker is disabled the host Go is recorded instead, labelled so nobody mistakes
# it for the pinned one.
pr_toolchain_json () {
    local image="${ZOP_BUILD_IMAGE:-zop-build:local}" context="${ZOP_DOCKER_CONTEXT:-}" id="" go_version
    if [ -n "${PR_TOOLCHAIN_JSON:-}" ]; then
        printf '%s' "$PR_TOOLCHAIN_JSON"
        return 0
    fi
    if command -v docker >/dev/null 2>&1; then
        if [ -n "$context" ]; then
            id="$(docker --context "$context" image inspect --format '{{.Id}}' "$image" 2>/dev/null || true)"
        else
            id="$(docker image inspect --format '{{.Id}}' "$image" 2>/dev/null || true)"
        fi
    fi
    if [ -n "$id" ]; then
        printf '{"image":"%s","source":"pinned-image"}' "$id"
        return 0
    fi
    go_version="$(go version 2>/dev/null || printf 'unknown')"
    python3 -c 'import json,sys; print(json.dumps({"go": sys.argv[1], "source": "host-toolchain"}))' "$go_version"
}

# stage_dir <version> -> the version-specific staging directory.
stage_dir () { printf '%s/%s\n' "$DIST" "$1" ; }

manifest_path () { printf '%s/expected-manifest.json\n' "$(stage_dir "$1")" ; }

# write_manifest <version> <commit>
#
# The expected-artifact manifest is generated from the staged bytes *before* the
# first upload. It is deterministic (no timestamp) because it is published and
# compared on every rerun: an existing manifest is immutable evidence, not
# something to regenerate.
write_manifest () {
    local version="$1" commit="$2" stage toolchain names
    stage="$(stage_dir "$version")"
    mkdir -p "$stage"
    toolchain="$(pr_toolchain_json)"
    names="$(pr_expected_assets | tr '\n' ' ')"
    python3 - "$(manifest_path "$version")" "$version" "$commit" "$stage" "$PR_BUILD_DIST" "$toolchain" "$names" <<'PY'
import hashlib, json, os, subprocess, sys
from pathlib import Path
path, version, commit, stage, build_dist, toolchain, names = sys.argv[1:8]

def sha256(p):
    h = hashlib.sha256()
    with open(p, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()

try:
    go_version = subprocess.run(["go", "version"], capture_output=True, text=True).stdout.strip()
except Exception:
    go_version = "unknown"
try:
    build_dist_sha = sha256(build_dist)
except Exception:
    build_dist_sha = "unknown"

assets = []
missing = []
for name in sorted(names.split()):
    p = Path(stage) / name
    if not p.is_file() or p.stat().st_size == 0:
        missing.append(name)
        continue
    assets.append({"name": p.name, "size": p.stat().st_size, "sha256": sha256(p)})
if missing:
    print("staged artifacts missing or empty: %s" % " ".join(missing), file=sys.stderr)
    sys.exit(1)

doc = {
    "version": version,
    "commit": commit,
    "gate": "make gate",
    "build": {"go": go_version, "build_dist_sha256": build_dist_sha,
              "toolchain": json.loads(toolchain)},
    "assets": assets,
}
with open(path, "w") as fh:
    json.dump(doc, fh, indent=2, sort_keys=False)
    fh.write("\n")
PY
}

# verify_stage <version>
#
# The staged bytes must match the manifest, and each checksum file must name and
# hash its own archive. A mismatch is drift, never a reason to rebuild and
# pretend the result is the same artifact.
verify_stage () {
    local version="$1" stage name size want problems=""
    stage="$(stage_dir "$version")"
    [ -f "$(manifest_path "$version")" ] || { printf 'no expected manifest for %s\n' "$version" ; return 1 ; }
    if ! manifest_covers_expected "$version"; then
        printf 'manifest assets of %s differ from the expected set\n' "$version"
        return 1
    fi

    while IFS=$'\t' read -r name size want; do
        [ -n "$name" ] || continue
        if [ ! -f "$stage/$name" ]; then
            problems+="missing staged $name; "
            continue
        fi
        if [ "$(stat -c %s "$stage/$name")" != "$size" ]; then
            problems+="staged $name has the wrong size; "
            continue
        fi
        if [ "$(pr_sha256_file "$stage/$name")" != "$want" ]; then
            problems+="staged $name hashes differently from the manifest; "
        fi
    done < <(manifest_rows "$version")

    local checksum artifact
    while IFS= read -r name; do
        case "$name" in *.sha256) ;; *) continue ;; esac
        artifact="${name%.sha256}"
        if ! reason="$(pr_verify_checksum_file "$stage/$name" "$stage/$artifact")"; then
            problems+="$reason; "
        fi
    done < <(manifest_names "$version")

    [ -z "$problems" ] || { printf '%s' "$problems" ; return 1 ; }
    return 0
}

# manifest_rows <version> -> "name<TAB>size<TAB>sha256" for each recorded asset.
#
# A manifest written before the key was called `size` records the same number
# under `bytes`; both are read so an older published record is still evidence.
manifest_rows () {
    python3 - "$(manifest_path "$1")" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
for a in doc["assets"]:
    size = a["size"] if "size" in a else a["bytes"]
    print("%s\t%s\t%s" % (a["name"], size, a["sha256"]))
PY
}

# normalise_manifest <path>
#
# Rewrites an adopted record in the current schema (`bytes` -> `size`) so every
# published manifest reads the same way. The recorded values are not touched and
# nothing is invented.
normalise_manifest () {
    python3 - "$1" <<'PY'
import json, sys
path = sys.argv[1]
doc = json.load(open(path))
changed = False
assets = []
for a in doc.get("assets", []):
    if "size" not in a and "bytes" in a:
        rebuilt = {}
        for key, value in a.items():
            rebuilt["size" if key == "bytes" else key] = value
        a = rebuilt
        changed = True
    assets.append(a)
if changed:
    doc["assets"] = assets
    with open(path, "w") as fh:
        json.dump(doc, fh, indent=2, sort_keys=False)
        fh.write("\n")
print("normalised" if changed else "unchanged")
PY
}

manifest_names () {
    python3 - "$(manifest_path "$1")" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
for a in doc["assets"]:
    print(a["name"])
PY
}

# manifest_covers_expected <version> -> true when the manifest records exactly
# the expected asset set (same names, no extras). A manifest that omits an
# artifact must never be treated as describing a complete release.
manifest_covers_expected () {
    local version="$1" got want
    got="$(manifest_names "$version" | LC_ALL=C sort)"
    want="$(pr_expected_assets | LC_ALL=C sort)"
    [ "$got" = "$want" ]
}

# stage_prebuilt <version> <commit>
#
# The CI matrix jobs already built each expected artifact from the tag commit
# and copied them into dist/vX.Y.Z/ (plus their .sha256 files). Verify the set is
# complete and every checksum names and hashes its own artifact, then record the
# manifest from those exact bytes before the first upload.
stage_prebuilt () {
    local version="$1" commit="$2" stage name reason
    stage="$(stage_dir "$version")"
    [ -d "$stage" ] || pr_die "--prebuilt: no staged artifacts in $stage"
    if [ -f "$(manifest_path "$version")" ]; then
        if verify_stage "$version" >/dev/null; then
            pr_say "Reusing the staged artifacts recorded by the manifest"
            return 0
        fi
        pr_die "--prebuilt: the staged artifacts in $stage do not match $(manifest_path "$version")"
    fi
    while IFS= read -r name; do
        [ -n "$name" ] || continue
        [ -s "$stage/$name" ] || pr_die "--prebuilt: staged artifact $name is missing or empty"
    done < <(pr_expected_assets)
    while IFS= read -r name; do
        case "$name" in
            *.sha256)
                reason="$(pr_verify_checksum_file "$stage/$name" "$stage/${name%.sha256}")" ||
                    pr_die "--prebuilt: $version: $reason"
                ;;
        esac
    done < <(pr_expected_assets)
    write_manifest "$version" "$commit"
    verify_stage "$version" >/dev/null || pr_die "--prebuilt: the staged artifacts do not verify against their own manifest"
    pr_say "Using the staged artifacts in $stage ($(manifest_names "$version" | wc -l) recorded)"
}

manifest_asset_sha () {
    python3 - "$(manifest_path "$1")" "$2" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
for a in doc["assets"]:
    if a["name"] == sys.argv[2]:
        print(a["sha256"])
PY
}

# remote_set_is_expected <version>
#
# The forged set must be exactly the expected assets plus the manifest when it
# is already there. A record written from a set that is missing an asset, or
# carrying one nothing accounts for, would describe something the release does
# not carry.
remote_set_is_expected () {
    local version="$1" names name problem=""
    local -A expected=()
    names="$(pr_release_assets "$version" | cut -f1)"
    while IFS= read -r name; do
        [ -n "$name" ] || continue
        expected["$name"]=1
        pr_list_contains "$names" "$name" || problem+="missing $name; "
    done < <(pr_expected_assets)
    while IFS= read -r name; do
        [ -n "$name" ] || continue
        expected["$name"]=1
    done < <(pr_manifest_asset)
    while IFS= read -r name; do
        [ -n "$name" ] || continue
        [ -n "${expected[$name]:-}" ] || problem+="unexpected $name; "
    done <<<"$names"
    [ -z "$problem" ] || { printf '%s' "$problem" ; return 1 ; }
    return 0
}

# seed_stage_from_remote <version>
#
# Downloads the published bytes into dist/vX.Y.Z/ and checks every checksum file
# against the archive it is published next to. Used when the build that produced
# them is gone: those bytes are the only truth left, so the record is written
# from them instead of from a rebuild that cannot reproduce them.
seed_stage_from_remote () {
    local version="$1" stage name url reason
    stage="$(stage_dir "$version")"
    mkdir -p "$stage"
    while IFS= read -r name; do
        [ -n "$name" ] || continue
        url="$(pr_asset_url "$version" "$name")"
        pr_http_download "$url" "$stage/$name" ||
            pr_die "Cannot download published $name of $version ($PR_HTTP_ERR)"
        pr_say "  downloaded: $name"
    done < <(pr_expected_assets)
    while IFS= read -r name; do
        case "$name" in *.sha256) ;; *) continue ;; esac
        reason="$(pr_verify_checksum_file "$stage/$name" "$stage/${name%.sha256}")" ||
            pr_die "$version: the published $name does not verify: $reason"
    done < <(pr_expected_assets)
}

# write_observed_manifest <version> <commit>
#
# Records the bytes that are actually published. It invents nothing: no gate and
# no toolchain are claimed, and `provenance` marks the record as taken from the
# published set, so a reader can tell it apart from a build record.
write_observed_manifest () {
    local version="$1" commit="$2" stage names
    stage="$(stage_dir "$version")"
    names="$(pr_expected_assets | tr '\n' ' ')"
    python3 - "$(manifest_path "$version")" "$version" "$commit" "$stage" "$names" <<'PY'
import hashlib, json, sys
from pathlib import Path
path, version, commit, stage, names = sys.argv[1:6]

def sha256(p):
    h = hashlib.sha256()
    with open(p, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()

assets = []
for name in sorted(names.split()):
    p = Path(stage) / name
    if not p.is_file() or p.stat().st_size == 0:
        print("published artifact %s is missing from %s" % (name, stage), file=sys.stderr)
        sys.exit(1)
    assets.append({"name": p.name, "size": p.stat().st_size, "sha256": sha256(p)})

doc = {
    "version": version,
    "commit": commit,
    "provenance": "retrofit",
    "retrofit": {
        "observed_from": "published release assets",
        "note": "taken from the published bytes; the build that produced them is "
                "gone, so this record attests the published set and claims no build",
    },
    "assets": assets,
}
with open(path, "w") as fh:
    json.dump(doc, fh, indent=2, sort_keys=False)
    fh.write("\n")
PY
}

# adopt_published_artifacts <version> <commit>
#
# Reconstructs the staging record for a release whose build is gone. The
# published bytes are downloaded and hashed; the manifest is the one already
# recorded (locally, or published) verified against those bytes, or a record
# written from them and marked as a retrofit. It never papers over a mismatch.
adopt_published_artifacts () {
    local version="$1" commit="$2" recorded problem
    recorded="$DIST/manifests/$version.json"

    pr_release_state "$version"
    [ "$PR_STATE" = present ] ||
        pr_die "Cannot adopt the artifacts of $version: its release is ${PR_STATE}${PR_STATE_REASON:+ ($PR_STATE_REASON)}"
    pr_say "The build for $version is gone and the release is published; adopting the published bytes"
    problem="$(remote_set_is_expected "$version")" ||
        pr_die "The published assets of $version are not the expected set: $problem"
    seed_stage_from_remote "$version"

    if [ ! -f "$(manifest_path "$version")" ] &&
        pr_list_contains "$(pr_release_assets "$version" | cut -f1)" "$(pr_manifest_asset)"; then
        pr_http_download "$(pr_asset_url "$version" "$(pr_manifest_asset)")" "$(manifest_path "$version")" ||
            pr_die "Cannot download the published $(pr_manifest_asset) of $version ($PR_HTTP_ERR)"
        pr_say "  using the manifest that is already published"
    fi
    if [ ! -f "$(manifest_path "$version")" ] && [ -f "$recorded" ]; then
        cp "$recorded" "$(manifest_path "$version")"
        pr_say "  reusing the build record at $recorded"
    fi
    if [ -f "$(manifest_path "$version")" ]; then
        [ "$(normalise_manifest "$(manifest_path "$version")")" = normalised ] &&
            pr_say "  rewrote the adopted record in the current schema (bytes -> size)"
        problem="$(verify_stage "$version")" ||
            pr_die "The recorded manifest of $version does not describe its published bytes: $problem"
    else
        write_observed_manifest "$version" "$commit"
        pr_say "  wrote a record from the published bytes (provenance: retrofit)"
        verify_stage "$version" >/dev/null ||
            pr_die "Internal error: the record just written does not verify against its own bytes"
    fi
}

# stage_for <version> <commit>
#
# Produces the version's artifacts from the exact candidate commit in a throwaway
# worktree, then records their bytes in the manifest.
#
# Resume rules:
#   - staging and manifest exist and agree: reuse those bytes (a rebuild is not
#     guaranteed to produce the same zip, so reusing is the strong option)
#   - staging and manifest disagree while the release has assets: fail, because
#     the staged bytes contradict immutable published ones
#   - staging is gone and the release is published: adopt the published bytes.
#     A rebuild cannot reproduce a published zip, so a record written from one
#     would misdescribe artifacts that can never be replaced
#   - staging is gone and the remote is confirmed empty: build fresh
stage_for () {
    local version="$1" commit="$2" stage
    stage="$(stage_dir "$version")"

    if [ "$PREBUILT" = 1 ]; then
        stage_prebuilt "$version" "$commit"
        return 0
    fi

    if [ -f "$(manifest_path "$version")" ] && [ -d "$stage" ]; then
        if verify_stage "$version" >/dev/null; then
            pr_say "Reusing the staged artifacts recorded by the manifest"
            return 0
        fi
        pr_say "Staged artifacts do not match their manifest; rebuilding is not allowed for a release that may be partly published"
        if remote_has_any_asset "$version"; then
            pr_die "Refusing to rebuild: $stage does not match $version's manifest and the release already has assets. Recover the staged bytes (or cut a new version); never mix artifact generations"
        fi
        rm -rf "$stage"
    fi

    if remote_has_any_asset "$version"; then
        adopt_published_artifacts "$version" "$commit"
        return 0
    fi

    rm -rf "$stage"
    mkdir -p "$stage"
    pr_say "Building release artifacts from $commit in an isolated worktree"
    PR_WORKTREE="$PR_TMP/worktree-$version"
    git worktree add --detach "$PR_WORKTREE" "$commit" >/dev/null 2>&1 ||
        pr_die "Cannot create an isolated worktree for $commit"
    local worktree_head
    worktree_head="$(git -C "$PR_WORKTREE" rev-parse HEAD)"
    [ "$worktree_head" = "$commit" ] || pr_die "The isolated worktree is at $worktree_head, expected $commit"

    # The voice libraries live in gitignored trees, so a fresh worktree does not
    # have them. Copy them from this checkout (they are build inputs, not source)
    # so the gate and the artifact build run on the gated commit.
    local tree
    for tree in internal/whisper/whisper.cpp internal/tts/_lib; do
        if [ -d "$tree" ] && [ ! -d "$PR_WORKTREE/$tree" ]; then
            mkdir -p "$PR_WORKTREE/$(dirname "$tree")"
            cp -a "$tree" "$PR_WORKTREE/$tree" || pr_die "Cannot copy $tree into the isolated worktree"
        fi
    done

    pr_say "Gate: $PR_MAKE gate (isolated worktree)"
    if ! ( cd "$PR_WORKTREE" && "$PR_MAKE" gate ) >"$PR_TMP/gate-$version.log" 2>&1; then
        tail -25 "$PR_TMP/gate-$version.log" >&2
        pr_die "Gate failed for $version. Public refs are untouched; the candidate tag stays local. Fix the failure and rerun, or delete the local tag to abandon the candidate"
    fi
    [ "$(git -C "$PR_WORKTREE" rev-parse HEAD)" = "$commit" ] ||
        pr_die "The gate changed the candidate commit; refusing to build artifacts from something else"
    pr_say "Gate: ok"

    ( cd "$PR_WORKTREE" && "$PR_BUILD_DIST" "$version" "$stage" ) >&2 || {
        pr_die "Building the release artifacts failed for $version"
    }
    [ "$(git -C "$PR_WORKTREE" rev-parse HEAD)" = "$commit" ] ||
        pr_die "The artifact build changed the candidate commit; refusing to publish"

    git worktree remove --force "$PR_WORKTREE" >/dev/null 2>&1 || true
    PR_WORKTREE=""
    write_manifest "$version" "$commit"
    verify_stage "$version" >/dev/null || pr_die "The freshly built artifacts do not verify against their own manifest"
    pr_say "Artifacts: $(manifest_names "$version" | wc -l) recorded in $(manifest_path "$version")"
}

remote_has_any_asset () {
    local version="$1" state
    [ "$PR_TOKEN_READY" = 1 ] || return 0
    pr_release_state "$version"
    [ "$PR_STATE" = present ] || return 1
    [ -n "$(pr_release_assets "$version")" ]
}

# --- refs -----------------------------------------------------------------

# push_refs <version>
#
# Publishes main and the tag together and then proves what landed. `--atomic` is
# requested; if the server refuses it, the script does not fall back to a
# two-step push — it re-reads the remote and reports exactly which ref changed,
# which is the only way a partial publication can be detected instead of assumed
# away.
push_refs () {
    local version="$1" commit remote_main remote_tag
    commit="$(pr_tag_commit "$version")"
    [ -n "$commit" ] || pr_die "Tag $version does not exist locally"

    pr_step "Publishing refs: main and $version"
    if ! git push --atomic origin main "refs/tags/$version" >&2; then
        # The push may have moved something before it failed, so the cached
        # listing is stale: ask origin again.
        pr_remote_refs_reset
        if ! pr_remote_refs_load; then
            pr_remote_unknown "origin refs: $PR_REMOTE_ERROR"
            pr_die "The push failed and the remote refs could not be read afterwards ($PR_REMOTE_ERROR). Do not force anything: rerun once the remote answers; the next run re-reads both refs and converges"
        fi
        remote_main="$(pr_remote_branch_commit main || true)"
        remote_tag="$(pr_remote_tag_commit "$version" || true)"
        pr_warn "The atomic push failed. Remote state now: main=${remote_main:-none} tag=${remote_tag:-none}"
        if [ "$remote_main" = "$commit" ] || [ "$remote_tag" = "$commit" ]; then
            pr_die "Partial publication detected. Do not force anything: rerun once the remote is reachable; the next run re-reads both refs and converges from whatever is published"
        fi
        pr_die "Nothing was published (both refs unchanged on the remote). Fix the push error and rerun"
    fi

    pr_remote_refs_reset
    if ! pr_remote_refs_load; then
        pr_remote_unknown "origin refs: $PR_REMOTE_ERROR"
        require_remote_known
    fi
    remote_main="$(pr_remote_branch_commit main || true)"
    remote_tag="$(pr_remote_tag_commit "$version" || true)"
    [ "$remote_main" = "$commit" ] ||
        pr_die "origin/main is ${remote_main:-none} after the push, expected $commit"
    [ "$remote_tag" = "$commit" ] ||
        pr_die "origin's $version names ${remote_tag:-none} after the push, expected $commit"
    pr_say "Refs verified: main and $version both at $commit"
}

# --- release object and assets --------------------------------------------

# reconcile_release <version> <commit> -> sets PR_RELEASE_ID
#
# Creation happens only on a confirmed absence. An existing release is patched
# with the changelog body, and a failed patch stops the run: a release whose
# notes could not be reconciled did not converge.
reconcile_release () {
    local version="$1" commit="$2" body body_file code
    pr_release_state "$version"
    case "$PR_STATE" in
        absent)
            body="$(pr_changelog_section CHANGELOG.md "$version")"
            [ -n "$body" ] || pr_die "No release body found for $version"
            body_file="$PR_TMP/release-body.json"
            python3 - "$body_file" "$version" "$body" "$commit" <<'PY'
import json, sys
path, version, body, commit = sys.argv[1:5]
json.dump({"tag_name": version, "target_commitish": commit, "name": version,
           "body": body, "draft": False}, open(path, "w"))
PY
            pr_say "Creating the GitHub release for $version ..."
            pr_http POST "/releases" -H 'Content-Type: application/json' --data-binary "@$body_file"
            code="$PR_HTTP_CODE"
            case "$code" in
                200|201) : ;;
                *) pr_die "Creating the release answered HTTP $code: $(pr_safe_error)" ;;
            esac
            printf '%s' "$PR_HTTP_BODY" > "$PR_TMP/created.json"
            [ "$(pr_validate_release_json "$PR_TMP/created.json")" = ok ] ||
                pr_die "The create response is not a usable release object"
            PR_RELEASE_ID="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["id"])' "$PR_TMP/created.json")"
            ;;
        present)
            PR_RELEASE_ID="$(printf '%s' "$PR_RELEASE_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')"
            body="$(pr_changelog_section CHANGELOG.md "$version")"
            [ -n "$body" ] || pr_die "No release body found for $version"
            body_file="$PR_TMP/release-body.json"
            python3 - "$body_file" "$version" "$body" "$commit" <<'PY'
import json, sys
path, version, body, commit = sys.argv[1:5]
json.dump({"tag_name": version, "target_commitish": commit, "name": version,
           "body": body, "draft": False}, open(path, "w"))
PY
            pr_say "Release exists (id $PR_RELEASE_ID); reconciling its notes"
            pr_http PATCH "/releases/$PR_RELEASE_ID" -H 'Content-Type: application/json' --data-binary "@$body_file"
            case "$PR_HTTP_CODE" in
                200) : ;;
                *) pr_die "Updating the release notes answered HTTP $PR_HTTP_CODE: $(pr_safe_error)" ;;
            esac
            ;;
        *)
            pr_die "Cannot determine whether release $version exists: $PR_STATE_REASON"
            ;;
    esac
}

# pr_safe_error prints the forge's error message without any request detail.
pr_safe_error () {
    printf '%s' "${PR_HTTP_BODY:-}" | python3 -c '
import json, sys
try:
    doc = json.load(sys.stdin)
except Exception:
    print("no usable error body")
    sys.exit(0)
msg = doc.get("message") if isinstance(doc, dict) else None
print(msg if isinstance(msg, str) else "no error message")
' 2>/dev/null || printf 'no usable error body'
}

# verify_remote_assets <version> -> confirms every published asset by content
#
# Names are not evidence: each expected asset is downloaded and hashed, its size
# compared, and any unexpected asset reported as drift. Assets that were skipped
# as present are verified here too, because the retry that skipped them did not
# see their bytes.
verify_remote_assets () {
    local version="$1" id="$2" name size want url download problems=""
    local -a unexpected=()
    local -A present=()

    while IFS=$'\t' read -r name size; do
        [ -n "$name" ] || continue
        present["$name"]="$size"
    done < <(pr_release_assets "$version")

    while IFS= read -r name; do
        [ -n "$name" ] || continue
        if [ -z "${present[$name]:-}" ]; then
            problems+="missing remote $name; "
            continue
        fi
        want="$(manifest_rows "$version" | awk -F'\t' -v n="$name" '$1 == n {print $3}')"
        url="$(pr_asset_url "$version" "$name")"
        download="$PR_TMP/verify-$name"
        if ! pr_http_download "$url" "$download"; then
            problems+="cannot download $name ($PR_HTTP_ERR); "
            continue
        fi
        if [ "$(pr_sha256_file "$download")" != "$want" ]; then
            problems+="remote $name does not match the manifest digest; "
        fi
        if [ "$(stat -c %s "$download")" != "${present[$name]}" ]; then
            problems+="remote $name reports a different size than its bytes; "
        fi
        rm -f "$download"
    done < <(manifest_names "$version")

    local manifest_name
    manifest_name="$(pr_manifest_asset)"
    for name in "${!present[@]}"; do
        [ "$name" = "$manifest_name" ] && continue
        if ! pr_list_contains "$(manifest_names "$version")" "$name"; then
            unexpected+=("$name")
        fi
    done
    if [ ${#unexpected[@]} -gt 0 ]; then
        problems+="unexpected remote assets: ${unexpected[*]}; "
    fi

    [ -z "$problems" ] || { printf '%s' "$problems" ; return 1 ; }
    return 0
}

# upload_assets <version> <id>
#
# Uploads whatever is missing, the manifest last, and then re-reads the complete
# set. An asset that is already present is verified rather than replaced: a
# published asset is immutable.
upload_assets () {
    local version="$1" id="$2" name
    local -A present=()

    while IFS=$'\t' read -r name _; do
        [ -n "$name" ] || continue
        present["$name"]=1
    done < <(pr_release_assets "$version")

    while IFS= read -r name; do
        [ -n "$name" ] || continue
        if [ -n "${present[$name]:-}" ]; then
            pr_say "  present: $name (verified by content)"
            continue
        fi
        [ -f "$(stage_dir "$version")/$name" ] || pr_die "Missing built artifact $name"
        upload_asset "$id" "$name" "$(stage_dir "$version")/$name"
    done < <(manifest_names "$version")

    local manifest
    manifest="$(pr_manifest_asset)"
    if [ -n "${present[$manifest]:-}" ]; then
        pr_say "  present: $manifest (completion record already published)"
    else
        upload_asset "$id" "$manifest" "$(manifest_path "$version")"
    fi
}

upload_asset () {
    local id="$1" name="$2" file="$3" code
    pr_say "  uploading: $name"
    # GitHub takes the file as the raw request body, on the uploads host, not as
    # multipart form data on the API host.
    pr_http POST "$PR_UPLOAD_API/releases/$id/assets?name=$name" \
        -H 'Content-Type: application/octet-stream' \
        --data-binary "@$file"
    code="$PR_HTTP_CODE"
    case "$code" in
        200|201|202) : ;;
        # A retry that lost the race finds its own upload already there: that is
        # the same asset, not a failure. GitHub answers 422 already_exists, and
        # only the asset list can tell that from any other validation error.
        409|422)
            if pr_list_contains "$(pr_release_asset_names_by_id "$id" || true)" "$name"; then
                pr_say "  already present after a retry: $name"
            else
                pr_die "Upload of $name answered HTTP $code: $(pr_safe_error)"
            fi
            ;;
        *) pr_die "Upload of $name answered HTTP $code: $(pr_safe_error)" ;;
    esac
}

publish_version () {
    local version="$1" commit state
    pr_forge_init
    commit="$(pr_tag_commit "$version" || true)"
    [ -n "$commit" ] || pr_die "Tag $version does not exist locally"
    [ -n "$(pr_remote_tag_commit "$version")" ] || pr_die "Tag $version is not on origin; push it first"

    pr_step "Publishing $version"
    if ! grep -qE "^## ${version//./\\.}( |\$)" CHANGELOG.md; then
        pr_die "CHANGELOG.md has no '## $version' section"
    fi

    pr_release_state "$version"
    case "$PR_STATE" in
        unknown) pr_die "Cannot inspect release $version: $PR_STATE_REASON" ;;
    esac

    stage_for "$version" "$commit"

    reconcile_release "$version" "$commit"
    upload_assets "$version" "$PR_RELEASE_ID"

    pr_say "Verifying the complete published set ..."
    if ! problem="$(verify_remote_assets "$version" "$PR_RELEASE_ID")"; then
        pr_die "Release $version did not verify: $problem"
    fi

    mkdir -p "$DIST/manifests"
    cp "$(manifest_path "$version")" "$DIST/manifests/$version.json"
    pr_say "Manifest: $DIST/manifests/$version.json"
    pr_say "Released $version: $PR_WEB/releases/tag/$version"
}

# --- actions --------------------------------------------------------------

do_check () {
    pr_forge_init
    audit_git
    if [ "$DO_FETCH" = 1 ]; then
        git fetch -q --prune --tags origin main || UNKNOWN+=("fetch origin: cannot reach the remote")
    else
        UNKNOWN+=("remote refs: not inspected (--no-fetch)")
    fi
    if [ "$DO_FETCH" = 1 ]; then
        audit_tags
        audit_candidates
        if [ ${#PR_REMOTE_UNKNOWN[@]} -gt 0 ]; then
            UNKNOWN+=("${PR_REMOTE_UNKNOWN[@]}")
        fi
    fi
    audit_baseline_tags
    audit_suspicious_tags
    if pr_token_optional; then
        audit_forge
    else
        UNKNOWN+=("GitHub release state: no token available (set GITHUB_TOKEN or run 'gh auth login')")
    fi
    report_audit

    if [ ${#UNKNOWN[@]} -gt 0 ]; then
        [ -n "$PENDING" ] && pr_say "Local pending work exists, but the result is unknown until the unchecked places are inspected"
        exit "$PR_EXIT_UNKNOWN"
    fi
    if [ -n "$PENDING" ] || [ ${#DRIFT[@]} -gt 0 ] || [ ${#UNPUBLISHED[@]} -gt 0 ] || [ ${#INCOMPLETE[@]} -gt 0 ] || [ -n "$CANDIDATE" ]; then
        [ -n "$PENDING" ] && printf 'PENDING: %s (%s commit(s))\n' "$NEXT_VERSION" \
            "$(printf '%s' "$PENDING" | grep -c . || true)"
        [ -n "$CANDIDATE" ] && printf 'PENDING: resume the unpublished candidate %s\n' "$CANDIDATE"
        [ ${#INCOMPLETE[@]} -gt 0 ] && printf 'PENDING: complete the release for %s\n' "${INCOMPLETE[*]}"
        exit "$PR_EXIT_PENDING"
    fi
    pr_say "Everything is released and in sync"
    exit "$PR_EXIT_OK"
}

do_plan () {
    pr_forge_init
    local remote_unknown=0
    audit_git
    if [ "$DO_FETCH" = 1 ]; then
        git fetch -q --prune --tags origin main || { UNKNOWN+=("fetch origin: cannot reach the remote") ; remote_unknown=1 ; }
        audit_tags
        audit_candidates
        if [ ${#PR_REMOTE_UNKNOWN[@]} -gt 0 ]; then
            UNKNOWN+=("${PR_REMOTE_UNKNOWN[@]}")
            remote_unknown=1
        fi
    else
        UNKNOWN+=("remote refs: not inspected (--no-fetch)")
        remote_unknown=1
    fi
    audit_baseline_tags
    audit_suspicious_tags
    if pr_token_optional; then
        audit_forge
        [ ${#UNKNOWN[@]} -gt 0 ] && remote_unknown=1
    else
        UNKNOWN+=("GitHub release state: no token available")
        remote_unknown=1
    fi
    report_audit

    pr_say ""
    if [ -n "$ONLY" ]; then
        pr_say "Plan: publish only $ONLY (no new version is cut)"
    elif [ -n "$CANDIDATE" ]; then
        pr_say "Plan: gate the unpublished candidate $CANDIDATE in an isolated worktree, build its artifacts,"
        pr_say "      then push main + $CANDIDATE atomically and publish/verify every expected asset plus the manifest"
    elif [ -n "$PENDING" ]; then
        pr_say "Plan: cut $NEXT_VERSION locally, gate it in an isolated worktree, build and verify every"
        pr_say "      expected asset, push main + tag atomically, then create the release and verify by content"
    fi
    for tag in "${UNPUBLISHED[@]:-}"; do
        [ -n "$tag" ] || continue
        pr_say "Plan: gate and back-fill the confirmed-missing release for $tag"
    done
    for tag in "${INCOMPLETE[@]:-}"; do
        [ -n "$tag" ] || continue
        pr_say "Plan: verify and complete the partially published release $tag"
    done
    if [ ${#DRIFT[@]} -gt 0 ]; then
        pr_say "Plan: --repair would fix the drift above"
    fi
    if [ "$NO_PUBLISH" = 1 ]; then
        pr_say "Plan: --no-publish stops after the ref push is verified (no release-host work)"
    fi
    if [ "$remote_unknown" = 1 ]; then
        pr_say ""
        pr_say "Remote-dependent steps are UNKNOWN: this is not a complete publication plan."
        printf '  %s\n' "${UNKNOWN[@]}"
        exit "$PR_EXIT_UNKNOWN"
    fi
    exit "$PR_EXIT_OK"
}

do_repair () {
    pr_forge_init
    pr_require_clean_main
    pr_sync
    audit_git
    audit_tags
    require_remote_known
    audit_baseline_tags
    audit_suspicious_tags

    local line hash subject version tag_commit remote_tag
    if [ ${#DRIFT[@]} -gt 0 ]; then
        pr_step "Repairing tags"
        while IFS= read -r line; do
            [ -n "$line" ] || continue
            hash="${line%%|*}" ; subject="${line#*|}" ; version="${subject#chore: release }"
            tag_commit="$(pr_tag_commit "$version" || true)"
            if [ -z "$tag_commit" ]; then
                pr_say "Tagging $version at $hash"
                git tag -a "$version" -m "Release $version" "$hash"
            elif [ "$tag_commit" != "$hash" ]; then
                pr_warn "$version: tag points at $tag_commit, release commit is $hash; not moving it"
                continue
            fi
            remote_tag="$(pr_remote_tag_commit "$version")" || require_remote_known
            if [ -z "$remote_tag" ]; then
                pr_say "Pushing tag $version"
                git push origin "refs/tags/$version"
                pr_remote_refs_reset
            fi
        done < <(pr_release_commits)
        DRIFT=()
        audit_tags
    fi
    [ ${#DRIFT[@]} -eq 0 ] || { printf '  %s\n' "${DRIFT[@]}" ; pr_die "Drift remains; fix the lines above by hand" ; }

    pr_token_init
    audit_forge
    [ ${#UNKNOWN[@]} -eq 0 ] || { printf '  %s\n' "${UNKNOWN[@]}" ; pr_die "Cannot determine the forge state; nothing was published" ; }
    if [ ${#UNPUBLISHED[@]} -gt 0 ] || [ ${#INCOMPLETE[@]} -gt 0 ]; then
        pr_say "Back-filling releases: ${UNPUBLISHED[*]:-} ${INCOMPLETE[*]:-}"
        for version in "${UNPUBLISHED[@]:-}" "${INCOMPLETE[@]:-}"; do
            [ -n "$version" ] && publish_version "$version"
        done
    fi
    pr_say "Repair complete"
}

# retrofit_version <version>
#
# Completes one published release. The artifacts are adopted from the forge
# because the build is gone, the manifest is uploaded last if it is missing, and
# the whole set is then re-read and verified by content. Refs and release notes
# are not touched: a retrofit completes a record, it does not re-describe a
# release. The expected set is checked first, so the only thing that can be
# uploaded is the manifest itself.
retrofit_version () {
    local version="$1" commit id problem
    pr_forge_init
    commit="$(pr_tag_commit "$version" || true)"
    [ -n "$commit" ] || pr_die "Tag $version does not exist locally"
    [ -n "$(pr_remote_tag_commit "$version")" ] || pr_die "Tag $version is not on origin"

    pr_step "Retrofitting $version"
    pr_release_state "$version"
    [ "$PR_STATE" = present ] ||
        pr_die "Release $version is ${PR_STATE}${PR_STATE_REASON:+ ($PR_STATE_REASON)}; a retrofit only completes a published release"
    id="$(pr_release_id "$version")"
    problem="$(remote_set_is_expected "$version")" ||
        pr_die "The published assets of $version are not the expected set: $problem"

    stage_for "$version" "$commit"
    upload_assets "$version" "$id"

    pr_say "Verifying the complete published set ..."
    problem="$(verify_remote_assets "$version" "$id")" ||
        pr_die "Release $version did not verify: $problem"

    mkdir -p "$DIST/manifests"
    cp "$(manifest_path "$version")" "$DIST/manifests/$version.json"
    pr_say "Manifest: $DIST/manifests/$version.json"
    pr_say "Retrofitted $version: $PR_WEB/releases/tag/$version"
}

# do_retrofit: complete releases published before the manifest existed.
#
# It refuses to cut, move or publish anything else: the only write it makes to
# the forge is a manifest, for a release that already exists and is fully
# populated. Unknown remote state stops it, exactly as it stops a publication.
do_retrofit () {
    pr_forge_init
    pr_require_clean_main
    if [ "$DO_FETCH" = 1 ]; then
        git fetch -q --prune --tags origin main || pr_die "Cannot fetch origin/main"
    fi
    pr_require_not_behind

    audit_git
    if [ "$DO_FETCH" = 1 ]; then
        audit_tags
        audit_candidates
    fi
    require_remote_known
    audit_baseline_tags
    audit_suspicious_tags
    if [ ${#DRIFT[@]} -gt 0 ]; then
        printf 'Error: the history drifts from the changelog/tags:\n' >&2
        printf '  %s\n' "${DRIFT[@]}" >&2
        pr_die "Run scripts/publish.sh --repair first"
    fi

    pr_step "Checking the GitHub token"
    pr_token_init
    pr_say "Token: ok"

    audit_forge
    if [ ${#UNKNOWN[@]} -gt 0 ]; then
        printf 'Error: the forge state could not be determined, so nothing will be recorded:\n' >&2
        printf '  %s\n' "${UNKNOWN[@]}" >&2
        pr_die "Inspect the remote (or fix the token) and rerun"
    fi
    if [ ${#UNPUBLISHED[@]} -gt 0 ]; then
        pr_die "Tags with no release at all: ${UNPUBLISHED[*]}; a retrofit completes a published release, so publish those first"
    fi
    if [ ${#INCOMPLETE[@]} -eq 0 ]; then
        pr_say "Every published release carries its completion record; nothing to retrofit"
        return 0
    fi

    pr_say "Retrofitting the completion record for: ${INCOMPLETE[*]}"
    local version
    for version in "${INCOMPLETE[@]}"; do
        retrofit_version "$version"
    done
    pr_step "Done"
    printf ' %s\n' "retrofitted ${INCOMPLETE[*]}"
}

do_publish () {
    pr_forge_init
    if [ -n "$ONLY" ]; then
        # An explicit one-version publish is also how CI publishes a tag: it may
        # be a detached checkout of the tag commit, and main may have moved on
        # since. The tag/commit checks below are the contract instead.
        [ -z "$(git status --porcelain --untracked-files=no)" ] ||
            pr_die "Working tree must be clean"
    else
        pr_require_clean_main
    fi
    if [ "$DO_FETCH" = 1 ]; then
        git fetch -q --prune --tags origin main || pr_die "Cannot fetch origin/main"
    fi
    [ -n "$ONLY" ] || pr_require_not_behind

    audit_git
    if [ "$DO_FETCH" = 1 ]; then
        audit_tags
        audit_candidates
    fi
    require_remote_known
    audit_baseline_tags
    audit_suspicious_tags
    # Cutting a release commit on top of a local-only main is the normal case
    # here: this command pushes main itself.
    PR_ALLOW_AHEAD=1
    if [ ${#DRIFT[@]} -gt 0 ]; then
        printf 'Error: the history drifts from the changelog/tags:\n' >&2
        printf '  %s\n' "${DRIFT[@]}" >&2
        pr_die "Run scripts/publish.sh --repair first"
    fi

    # Authenticate before any expensive step: a missing token is the one thing
    # that cannot be discovered by building, so it belongs at the top.
    pr_step "Checking the GitHub token"
    pr_token_init
    pr_say "Token: ok"

    audit_forge
    if [ ${#UNKNOWN[@]} -gt 0 ]; then
        printf 'Error: the forge state could not be determined, so nothing will be created or uploaded:\n' >&2
        printf '  %s\n' "${UNKNOWN[@]}" >&2
        pr_die "Inspect the remote (or fix the token) and rerun; absence is the only thing that authorizes a create"
    fi
    if [ -z "$PENDING" ] && [ ${#UNPUBLISHED[@]} -eq 0 ] && [ ${#INCOMPLETE[@]} -eq 0 ] && [ -z "$ONLY" ] && [ -z "$CANDIDATE" ]; then
        pr_say "Nothing to publish: main is released and every tag has a release"
        return 0
    fi

    local version=""
    if [ -n "$ONLY" ]; then
        version="$ONLY"
        pr_semver_valid "$version" || pr_die "--only needs a stable vX.Y.Z version, got '$version'"
        pr_tag_commit "$version" >/dev/null || pr_die "--only $version: no such tag locally"
        [ "$(git log -1 --pretty='%s' "$(pr_tag_commit "$version")")" = "chore: release $version" ] ||
            pr_die "--only $version: the tag does not point at a release commit"
        [ -n "$(pr_remote_tag_commit "$version")" ] || pr_die "--only $version is not on origin; push it first"
        [ "$NO_PUBLISH" = 1 ] && { pr_say "Nothing to do with --only and --no-publish" ; return 0 ; }
    elif [ -n "$CANDIDATE" ]; then
        version="$CANDIDATE"
        pr_step "Resuming the unpublished candidate $version"
    elif [ -n "$PENDING" ]; then
        pr_step "Cutting $NEXT_VERSION"
        version="$(pr_cut_release)"
        pr_say "Cut $version locally; nothing is pushed until its gate and artifacts pass"
    fi

    # A new version is gated *before* its refs exist on the server. A tag that is
    # already on origin is published state: back-filling it must not move
    # anything, so it is only gated and built.
    if [ -n "$version" ]; then
        local commit
        commit="$(pr_tag_commit "$version")"

        if [ -n "$(pr_remote_tag_commit "$version")" ]; then
            [ "$(pr_remote_tag_commit "$version")" = "$commit" ] ||
                pr_die "origin's $version names a different commit; refusing to touch it"
            pr_say "Tag $version is already published; gating its existing commit"
        else
            stage_for "$version" "$commit"
            if [ "$NO_PUBLISH" = 1 ]; then
                push_refs "$version"
                pr_say "Cut, gated and pushed $version; not publishing (--no-publish)"
                return 0
            fi
            push_refs "$version"
        fi
    fi

    local -a todo=()
    for tag in "${UNPUBLISHED[@]:-}" "${INCOMPLETE[@]:-}"; do
        [ -n "$tag" ] || continue
        [ "$tag" = "$version" ] && continue
        todo+=("$tag")
    done
    [ -n "$version" ] && todo+=("$version")
    [ ${#todo[@]} -gt 0 ] || { pr_say "Nothing left to publish" ; return 0 ; }

    for tag in "${todo[@]}"; do publish_version "$tag" ; done
    pr_step "Done"
    printf ' %s\n' "${todo[@]}"
}

# Only run an action when the script is executed. Sourcing it is how the helpers
# are exercised without a forge: the library and the argument parsing load, and
# nothing is published.
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
    case "$ACTION" in
        check)    do_check ;;
        plan)     do_plan ;;
        repair)   do_repair ;;
        retrofit) do_retrofit ;;
        publish)  do_publish ;;
    esac
fi
