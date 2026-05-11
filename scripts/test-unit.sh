#!/usr/bin/env bash
set -euo pipefail
# test-unit.sh — Run unit tests on the host (builds Docker image for whisper/tts libs)

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
IMAGE="zop-test"
CONTEXT="${ZOP_DOCKER_CONTEXT:-colima-ai-agent-1}"

DOCKER="docker"
[ "${CONTEXT}" != "default" ] && DOCKER="docker --context ${CONTEXT}"

echo "=== Unit Tests ==="

# Build Docker image (provides whisper/sherpa libs for CGO)
$DOCKER build --target test -t "${IMAGE}" "${PROJECT_DIR}"

# Run tests on the host using the Docker-built environment
$DOCKER run --rm \
  --cap-drop ALL --security-opt no-new-privileges:true \
  -v "${PROJECT_DIR}:/test" \
  -w /test \
  "${IMAGE}" \
  go test -tags "whisper tts" -count=1 ./...

echo ""
echo "Unit tests complete."
