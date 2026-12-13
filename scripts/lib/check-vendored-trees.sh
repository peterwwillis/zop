#!/usr/bin/env bash
# check-vendored-trees.sh — Fail fast when the gitignored vendored trees are absent.
#
# The Dockerfile COPYs internal/whisper/whisper.cpp and internal/tts/_lib into
# several stages unconditionally, but both trees are gitignored, so a fresh
# clone does not have them and `docker build` dies with an opaque
# "COPY failed: ... no such file or directory". Run this before every build.
#
# Usage (from a test script):
#   bash "${SCRIPT_DIR}/lib/check-vendored-trees.sh" "${PROJECT_DIR}" || exit 1
#
# Exit codes: 0 = both trees present, 1 = at least one is missing.
# It never downloads anything: fetching is owned by `make whisper-fetch tts-fetch`.
set -euo pipefail

PROJECT_DIR="${1:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}"

WHISPER_TREE="internal/whisper/whisper.cpp"
TTS_TREE="internal/tts/_lib"

missing=""
for tree in "${WHISPER_TREE}" "${TTS_TREE}"; do
  if [ ! -d "${PROJECT_DIR}/${tree}" ]; then
    missing="${missing} ${tree}"
  fi
done

if [ -z "${missing}" ]; then
  exit 0
fi

echo "ERROR: vendored build tree(s) missing:${missing}" >&2
echo "ERROR: the Docker build COPYs them, and they are gitignored, so a fresh clone needs: make whisper-fetch tts-fetch" >&2
exit 1
