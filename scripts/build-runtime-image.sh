#!/usr/bin/env bash
set -euo pipefail
# build-runtime-image.sh — Build the Docker runtime image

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
IMAGE="${ZOP_RUNTIME_IMAGE:-zop}"

DOCKER="docker"
[ "${CONTEXT}" != "default" ] && DOCKER="docker --context ${CONTEXT}"

echo "=== Building Docker runtime image ==="
$DOCKER build --target runtime -t "${IMAGE}" "${PROJECT_DIR}"
echo "Runtime image built: ${IMAGE}"
