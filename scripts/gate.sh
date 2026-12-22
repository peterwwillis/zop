#!/usr/bin/env bash
# The local gate: one command, run by `make gate` and by the release publisher.
# A green gate means every required check actually ran.
#
# What it runs, all inside the Docker test image (Dockerfile `test` stage):
#
#   1. gofmt      — no Go file may need formatting
#   2. go vet     — required static analysis, with the default voice tags
#   3. JS tests   — node --test on internal/webui/jstests
#   4. Go tests   — go test -tags "whisper tts" -count=1 -json ./... through
#                   tools/testjson, which fails on any skip not in
#                   scripts/test-skip-allowlist.txt and on an empty run
#   5. build      — the binary, which must run and report the injected version
#
# Missing prerequisites are hard failures with instructions: the vendored trees
# are never fetched silently, and there is no host-toolchain fallback.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

die () { printf 'gate: %s\n' "$*" >&2 ; exit 1 ; }

# .env / .env.local are parsed as KEY=VALUE data, never executed.
load_env_file () {
    local file="$1" line key value
    [ -f "$file" ] || return 0
    while IFS= read -r line || [ -n "$line" ]; do
        case "$line" in
            ''|'#'*) continue ;;
        esac
        case "$line" in
            *=*) key="${line%%=*}" ; value="${line#*=}" ;;
            *) continue ;;
        esac
        key="${key%"${key##*[![:space:]]}"}"
        key="${key#"${key%%[![:space:]]*}"}"
        [[ "$key" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] || continue
        case "$value" in
            \"*\") value="${value#\"}" ; value="${value%\"}" ;;
            \'*\') value="${value#\'}" ; value="${value%\'}" ;;
        esac
        printf -v "$key" '%s' "$value"
        export "${key:?}"
    done < "$file"
}
load_env_file .env
load_env_file .env.local

IMAGE="${ZOP_TEST_IMAGE:-zop-test}"
CONTEXT="${ZOP_DOCKER_CONTEXT:-default}"

command -v docker >/dev/null 2>&1 ||
    die "docker is required for the gate; install it (or fix PATH) and rerun"
[ -f Dockerfile ] || die "Dockerfile is missing"
bash scripts/lib/check-vendored-trees.sh "$(pwd)" ||
    die "the voice libraries are missing; run 'make whisper-fetch tts-fetch' once and rerun"

DOCKER="docker --context ${CONTEXT}"
PROJECT_DIR="$(pwd)"
VERSION="${VERSION:-$(git describe --tags --always 2>/dev/null || echo dev)}"

printf '\n== Toolchain\n' >&2
$DOCKER build --target test -t "${IMAGE}" "${PROJECT_DIR}" >&2 ||
    die "cannot build the test image ${IMAGE}"
IMAGE_ID="$($DOCKER image inspect --format '{{.Id}}' "${IMAGE}" 2>/dev/null || true)"
[ -n "$IMAGE_ID" ] || die "the test image ${IMAGE} is not available after build"
printf 'image: %s (%s)\n' "${IMAGE}" "${IMAGE_ID}" >&2

# shellcheck source=scripts/lib/test-container.sh
. scripts/lib/test-container.sh

run_in_test_container "${IMAGE}" \
    --cap-drop ALL --security-opt no-new-privileges:true \
    -e VERSION="${VERSION}" \
    -- \
    bash -euo pipefail -c '
        step() { printf "\n== %s\n" "$*" >&2; }

        step "Formatting (gofmt)"
        bad="$(find . -name "*.go" \
            -not -path "./.git/*" \
            -not -path "./internal/whisper/whisper.cpp/*" \
            -not -path "./internal/tts/_lib/*" \
            -not -path "./fyne-cross/*" \
            | xargs gofmt -l)"
        if [ -n "$bad" ]; then
            printf "gofmt needed for:\n%s\n" "$bad" >&2
            printf "run gofmt on those files and commit the result\n" >&2
            exit 1
        fi

        step "Static analysis (go vet)"
        CGO_ENABLED=1 go vet -tags "whisper tts" ./... >&2

        step "JS tests (node --test)"
        node --test internal/webui/jstests/*.test.mjs >&2

        step "Go tests (tags whisper tts, skip-enforced)"
        git init -q -b main >/dev/null
        git config user.email gate@test.com
        git config user.name Gate
        git commit --allow-empty -q -m init >/dev/null
        CGO_ENABLED=1 go test -tags "whisper tts" -count=1 -json ./... \
            | go run ./tools/testjson -layer go -allowlist scripts/test-skip-allowlist.txt

        step "Build"
        CGO_ENABLED=1 go build -tags "whisper tts" -trimpath \
            -ldflags "-s -w -X github.com/peterwwillis/zop/internal/cli.Version=${VERSION}" \
            -o /tmp/zop-gate ./cmd/zop
        [ -x /tmp/zop-gate ] || { echo "the build produced no binary" >&2; exit 1; }
        OUT="$(/tmp/zop-gate version)"
        case "$OUT" in
            *" ${VERSION} "*) ;;
            *) printf "the built binary reports %s, not version %s\n" "$OUT" "${VERSION}" >&2; exit 1 ;;
        esac
        printf "built /tmp/zop-gate (%s)\n" "$OUT" >&2
    '

printf '\ngate: ok\n' >&2
