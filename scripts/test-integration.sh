#!/usr/bin/env bash
# test-integration.sh — Run integration tests against a real LLM in Docker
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

IMAGE="${ZOP_TEST_IMAGE:-zop-test}"
NETWORK="${ZOP_DOCKER_NETWORK:-ai-agent-lab}"
CONTEXT="${ZOP_DOCKER_CONTEXT:-default}"
LLM_URL="${ZOP_TEST_LLM_URL:-}"
TEST_MODEL="${ZOP_TEST_MODEL:-unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL}"

if [ -z "${LLM_URL}" ]; then
  LLM_URL="http://localhost:11400/v1"
fi

DOCKER="docker"
[ "${CONTEXT}" != "default" ] && DOCKER="docker --context ${CONTEXT}"

echo "=== Integration Tests ==="

# Check LLM availability
if ! curl -s --max-time 3 "${LLM_URL%/v1}/health" >/dev/null 2>&1 && \
   ! curl -s --max-time 3 "${LLM_URL}" >/dev/null 2>&1; then
  echo "WARNING: LLM not reachable at ${LLM_URL}"
  echo "Skipping integration tests."
  echo "  Set ZOP_TEST_LLM_URL or start your LLM to enable."
  exit 0
fi

echo "LLM available at ${LLM_URL}"
echo "Model: ${TEST_MODEL}"

# Build Docker image (provides whisper/sherpa libs for CGO)
$DOCKER build --target test -t "${IMAGE}" "${PROJECT_DIR}"

# Run integration tests in Docker
$DOCKER run --rm \
  --network "${NETWORK}" \
  --add-host=host.docker.internal:host-gateway \
  -v "${PROJECT_DIR}:/test" \
  -w /test \
  -e "ZOP_TEST_LLM_URL=${LLM_URL}" \
  -e "ZOP_TEST_MODEL=${TEST_MODEL}" \
  "${IMAGE}" \
  go test -tags "whisper tts" -count=1 -run 'Integration|LLM|Provider' -v ./...

echo ""
echo "Integration tests complete."
