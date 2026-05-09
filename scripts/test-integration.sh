#!/usr/bin/env bash
set -euo pipefail

# test-integration.sh — Run Pass 2: Integration Tests in Docker
# Usage: ./scripts/test-integration.sh
# Requires: ZOP_TEST_LLM_URL environment variable

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
IMAGE_NAME="${ZOP_TEST_IMAGE:-zop-test}"

ZOP_TEST_LLM_URL="${ZOP_TEST_LLM_URL:-}"
ZOP_TEST_MODEL="${ZOP_TEST_MODEL:-unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL}"

echo "=== Zop Integration Tests (Pass 2) ==="

if [[ -z "${ZOP_TEST_LLM_URL}" ]]; then
    echo "WARNING: ZOP_TEST_LLM_URL is not set."
    echo "Integration tests require a running LLM endpoint."
    echo ""
    echo "To run integration tests, set:"
    echo "  export ZOP_TEST_LLM_URL=\"http://host.docker.internal:11400/v1\""
    echo "  export ZOP_TEST_MODEL=\"${ZOP_TEST_MODEL}\""
    echo ""
    echo "Skipping integration tests."
    exit 0
fi

echo "Building test image..."
docker build --target test -t "${IMAGE_NAME}" "${PROJECT_DIR}"

echo "Running integration tests against ${ZOP_TEST_LLM_URL}..."
docker run --rm \
    --cap-drop ALL \
    --security-opt no-new-privileges:true \
    --add-host=host.docker.internal:host-gateway \
    -e "ZOP_TEST_LLM_URL=${ZOP_TEST_LLM_URL}" \
    -e "ZOP_TEST_MODEL=${ZOP_TEST_MODEL}" \
    "${IMAGE_NAME}" \
    go test -tags "whisper tts" -count=1 -run 'Integration|LLM|Provider' -v ./...

echo "=== Integration tests passed ==="
