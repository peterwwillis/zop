#!/usr/bin/env bash
set -euo pipefail
# test-integration.sh — Run integration tests against a real LLM

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
IMAGE="zop-test"
NETWORK="${ZOP_DOCKER_NETWORK:-ai-agent-lab}"
CONTEXT="${ZOP_DOCKER_CONTEXT:-colima-ai-agent-1}"

DOCKER="docker"
[ "${CONTEXT}" != "default" ] && DOCKER="docker --context ${CONTEXT}"

IN_DOCKER=false
[ -f /.dockerenv ] || grep -q docker /proc/1/cgroup 2>/dev/null && IN_DOCKER=true

LLM_URL="${ZOP_TEST_LLM_URL:-}"
if [ -z "${LLM_URL}" ]; then
  if $IN_DOCKER; then
    LLM_URL="http://host.docker.internal:11400/v1"
  else
    LLM_URL="http://localhost:11400/v1"
  fi
fi
TEST_MODEL="${ZOP_TEST_MODEL:-unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL}"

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

# Run on host, with Docker networking to reach LLM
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
