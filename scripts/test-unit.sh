#!/usr/bin/env bash
set -euo pipefail

# test-unit.sh — Run Pass 1: Unit Tests in Docker
# Usage: ./scripts/test-unit.sh [TEST_ARGS]

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
IMAGE_NAME="${ZOP_TEST_IMAGE:-zop-test}"

echo "=== Zop Unit Tests (Pass 1) ==="
echo "Building test image..."
docker build --target test -t "${IMAGE_NAME}" "${PROJECT_DIR}"

echo "Running unit tests..."
docker run --rm \
    --cap-drop ALL \
    --security-opt no-new-privileges:true \
    "${IMAGE_NAME}" \
    go test -tags "whisper tts" -count=1 "${@:-./...}"

echo "=== Unit tests passed ==="
