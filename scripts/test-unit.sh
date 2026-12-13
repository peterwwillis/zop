#!/usr/bin/env bash
# test-unit.sh — Run unit tests in Docker
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

# Load .env if present
if [ -f "${PROJECT_DIR}/.env" ]; then
  set -a
  source "${PROJECT_DIR}/.env"
  set +a
fi
# Allow .env.local overrides
if [ -f "${PROJECT_DIR}/.env.local" ]; then
  set -a
  source "${PROJECT_DIR}/.env.local"
  set +a
fi

IMAGE="${ZOP_TEST_IMAGE}"
CONTEXT="${ZOP_DOCKER_CONTEXT}"

DOCKER="docker --context ${CONTEXT}"

echo "=== Unit Tests ==="

# Fail fast if the gitignored vendored trees are absent (fresh clone).
bash "${SCRIPT_DIR}/lib/check-vendored-trees.sh" "${PROJECT_DIR}" || exit 1

$DOCKER build --target test -t "${IMAGE}" "${PROJECT_DIR}"

$DOCKER run --rm \
  --cap-drop ALL --security-opt no-new-privileges:true \
  -v "${PROJECT_DIR}:/test" \
  -w /test \
  "${IMAGE}" \
  go test -tags "whisper tts" -count=1 ./...

echo ""
echo "Unit tests complete."
