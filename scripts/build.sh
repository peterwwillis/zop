#!/usr/bin/env bash
# build.sh — Build the zop binary in Docker and copy it to the local directory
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

CONTEXT="${ZOP_DOCKER_CONTEXT}"
IMAGE="${ZOP_BUILD_IMAGE}"
BINARY_OUT="${BINARY}"

DOCKER="docker"
DOCKER="docker --context ${CONTEXT}"

echo "=== Building zop binary in Docker ==="

# Build the go-builder stage
$DOCKER build --target go-builder -t "${IMAGE}" "${PROJECT_DIR}"

# Create a temporary container to extract the binary
CID="$($DOCKER create "${IMAGE}")"
$DOCKER cp "${CID}:/build/zop" "${PROJECT_DIR}/${BINARY_OUT}"
$DOCKER rm "${CID}" >/dev/null

echo "Binary built: ${PROJECT_DIR}/${BINARY_OUT}"
