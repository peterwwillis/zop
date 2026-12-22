#!/usr/bin/env bash
# test-container.sh — shared helper: run a command in the test image against a
# FRESH copy of the working tree, with no bind mount.
#
# Why: a colima/9p bind mount served stale file contents (tests compiled an old
# file next to a new one) and a repo directory with mode 0700 was unreadable by
# the container user. Streaming the tree into the container with `tar` on stdin
# gives every run exactly the files that are on disk right now, and works with
# --cap-drop ALL as root.
#
# Usage (after sourcing this file):
#   run_in_test_container <image> [docker run args...] -- <command> [args...]
#
# The working tree is extracted to /work and the command runs there. The
# CGO_*_FLAGS baked into the image still point at /test, where the image built
# whisper.cpp and sherpa-onnx, so those libraries keep working.
#
# Exit status is the command's own status. A source-hash guard fails the run if
# the container does not see the same Go sources as the host.

# _source_hash prints a hash of every Go file in the tree. Same find/args on
# both sides so the two values are comparable.
_zop_source_hash() {
  find . \
    -path ./.git -prune -o \
    -path ./fyne-cross -prune -o \
    -path './.tmp.*' -prune -o \
    -name '*.go' -type f -print0 \
    | LC_ALL=C sort -z \
    | xargs -0 sha256sum \
    | sha256sum | cut -d' ' -f1
}

run_in_test_container() {
  local image="$1"; shift
  local -a docker_args=()
  while [ "$#" -gt 0 ] && [ "$1" != "--" ]; do
    docker_args+=("$1")
    shift
  done
  if [ "$#" -eq 0 ] || [ "$1" != "--" ]; then
    echo "run_in_test_container: missing '-- <command>'" >&2
    return 2
  fi
  shift

  local project_dir="${PROJECT_DIR:?PROJECT_DIR must be set before sourcing test-container.sh}"
  local hash
  hash="$(cd "${project_dir}" && _zop_source_hash)" || return 1

  tar -C "${project_dir}" -cf - \
    --exclude=./.git \
    --exclude=./fyne-cross \
    --exclude='./.tmp.*' \
    --exclude=./node_modules \
    . \
  | $DOCKER run --rm -i \
      "${docker_args[@]}" \
      -e ZOP_SOURCE_HASH="${hash}" \
      "${image}" \
      sh -c '
        set -e
        mkdir -p /work
        tar --no-same-owner --no-same-permissions -xf - -C /work
        cd /work
        actual="$(find . \
          -path ./.git -prune -o \
          -path ./fyne-cross -prune -o \
          -path "./.tmp.*" -prune -o \
          -name "*.go" -type f -print0 \
          | LC_ALL=C sort -z \
          | xargs -0 sha256sum \
          | sha256sum | cut -d" " -f1)"
        if [ "$actual" != "$ZOP_SOURCE_HASH" ]; then
          echo "FATAL: container source hash $actual != host $ZOP_SOURCE_HASH (stale copy)" >&2
          exit 90
        fi
        exec "$@"
      ' sh "$@"
}
