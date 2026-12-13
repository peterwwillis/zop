#!/usr/bin/env bash
# build-test-image.sh — Build the Docker test image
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

CONTEXT="${ZOP_DOCKER_CONTEXT:-default}"
IMAGE="${ZOP_TEST_IMAGE:-zop-test}"

DOCKER="docker --context ${CONTEXT}"

echo "=== Building Docker test image ==="

# Fail fast if the gitignored vendored trees are absent (fresh clone).
bash "${SCRIPT_DIR}/lib/check-vendored-trees.sh" "${PROJECT_DIR}" || exit 1

$DOCKER build --target test -t "${IMAGE}" "${PROJECT_DIR}"
echo "Test image built: ${IMAGE}"
