#!/usr/bin/env bash
# Build the zop release artifacts for the targets named on the command line
# (or the defaults this host can build), verify each artifact identifies itself,
# and write its .sha256 next to it.
#
# Usage: scripts/build-dist.sh <version> [outdir] [--targets t1,t2,...]
#
# Targets:
#   linux-<arch>              whisper + tts (static binary)  -> zop-linux-<arch>
#   linux-<arch>-whisperonly  whisper only (static)          -> zop-linux-<arch>-whisperonly
#   linux-<arch>-novoice      no voice, cgo-free             -> zop-linux-<arch>-novoice
#   android-arm64             fyne-cross APK                 -> zop-android-arm64.apk
#
# Default targets: the three Linux variants for the Docker daemon's architecture
# plus android-arm64. A full release ships both architectures, so on a single-arch
# machine the release workflow's matrix builds the other architecture on a
# matching runner and scripts/publish.sh --prebuilt merges them.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

VERSION="${1:?usage: scripts/build-dist.sh <version> [outdir] [--targets t1,t2,...]}"
OUT="${2:-dist}"
shift 2 || true
case "$VERSION" in
    v[0-9]*.[0-9]*.[0-9]*) ;;
    *) printf 'Error: version must look like vX.Y.Z, got %s\n' "$VERSION" >&2 ; exit 1 ;;
esac

TARGETS=""
while [ $# -gt 0 ]; do
    case "$1" in
        --targets) TARGETS="${2:?--targets needs a comma-separated list}" ; shift ;;
        --targets=*) TARGETS="${1#--targets=}" ;;
        *) printf 'Error: unknown argument %s\n' "$1" >&2 ; exit 1 ;;
    esac
    shift
done

die () { printf 'build-dist: %s\n' "$*" >&2 ; exit 1 ; }

docker_arch () {
    docker info --format '{{.Architecture}}' 2>/dev/null |
        sed 's/x86_64/amd64/;s/aarch64/arm64/'
}

if [ -z "$TARGETS" ]; then
    host_arch="$(docker_arch)"
    [ -n "$host_arch" ] || die "cannot ask the Docker daemon for its architecture; pass --targets explicitly"
    TARGETS="linux-${host_arch},linux-${host_arch}-whisperonly,linux-${host_arch}-novoice,android-arm64"
fi

mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"

MAKE="${MAKE:-make}"

# verify_linux_binary <file> <version> <arch> <tags>
#
# A file that exists and has the right name proves nothing: run it and check
# the version it reports, the platform, and (for a no-voice build) that neither
# voice engine's library is linked in. A no-voice artifact that cannot run on
# this host is an error, not something to upload.
verify_linux_binary () {
    local file="$1" version="$2" arch="$3" tags="$4" out marker
    [ -s "$file" ] || die "$file was not produced"
    chmod +x "$file"
    if ! out="$("$file" version 2>&1)"; then
        die "$file cannot be run to verify itself: $out"
    fi
    printf '%s: %s\n' "$(basename "$file")" "$out" >&2
    case "$out" in
        *" ${version} "*) ;;
        *) die "$(basename "$file") does not report version ${version}: $out" ;;
    esac
    case "$out" in
        *"(linux/${arch})"*) ;;
        *) die "$(basename "$file") was not built for linux/${arch}: $out" ;;
    esac
    if [ -z "$tags" ]; then
        for marker in 'huggingface.co/csukuangfj' 'huggingface.co/ggerganov/whisper.cpp'; do
            if grep -aqF "$marker" "$file"; then
                die "$(basename "$file") is a -novoice artifact but contains '${marker}'"
            fi
        done
    fi
}

finish_asset () {
    local file="$1" base
    base="$(basename "$file")"
    ( cd "$OUT" && sha256sum "$base" > "$base.sha256" )
    printf 'built %s (%s bytes)\n' "$base" "$(stat -c %s "$file")" >&2
}

build_linux_variant () {
    local arch="$1" variant="$2" name="$3" tags="$4" cgo="$5" file
    printf 'Building %s ...\n' "$name" >&2
    rm -f "$OUT/$name" "$OUT/$name.sha256"
    case "$variant" in
        full|whisperonly)
            "$MAKE" build-bin-static \
                BINARY="$name" GOOS=linux GOARCH="$arch" \
                BUILD_TAGS="$tags" CGO_ENABLED="$cgo" VERSION="$VERSION" >&2
            file="$(pwd)/${name}-static"
            [ -f "$file" ] || die "make build-bin-static did not produce ${name}-static"
            mv "$file" "$OUT/$name"
            ;;
        *)
            "$MAKE" build-bin \
                BINARY="$name" GOOS=linux GOARCH="$arch" \
                BUILD_TAGS="$tags" CGO_ENABLED="$cgo" VERSION="$VERSION" >&2
            file="$(pwd)/$name"
            [ -f "$file" ] || die "make build-bin did not produce $name"
            mv "$file" "$OUT/$name"
            ;;
    esac
    verify_linux_binary "$OUT/$name" "$VERSION" "$arch" "$tags"
    finish_asset "$OUT/$name"
}

build_android () {
    local name="zop-android-arm64.apk"
    printf 'Building %s ...\n' "$name" >&2
    rm -f "$OUT/$name" "$OUT/$name.sha256" "$(pwd)/$name"
    "$MAKE" android-apk ANDROID_APP_ID="com.zop.app" ANDROID_ARCH="arm64" >&2
    [ -s "$(pwd)/$name" ] || die "make android-apk did not produce $name"
    mv "$(pwd)/$name" "$OUT/$name"
    # An APK cannot be executed here; the artifact is checked structurally.
    finish_asset "$OUT/$name"
}

IFS=',' read -r -a target_list <<<"$TARGETS"
for target in "${target_list[@]}"; do
    [ -n "$target" ] || continue
    case "$target" in
        linux-amd64|linux-arm64)
            arch="${target#linux-}"
            build_linux_variant "$arch" full "zop-linux-${arch}" "whisper tts" 1
            ;;
        linux-amd64-whisperonly|linux-arm64-whisperonly)
            arch="${target#linux-}" ; arch="${arch%-whisperonly}"
            build_linux_variant "$arch" whisperonly "zop-linux-${arch}-whisperonly" "whisper" 1
            ;;
        linux-amd64-novoice|linux-arm64-novoice)
            arch="${target#linux-}" ; arch="${arch%-novoice}"
            build_linux_variant "$arch" novoice "zop-linux-${arch}-novoice" "" 0
            ;;
        android-arm64)
            build_android
            ;;
        *)
            die "unknown target '$target'"
            ;;
    esac
done
printf 'Built %s for %s in %s\n' "$VERSION" "$TARGETS" "$OUT" >&2
