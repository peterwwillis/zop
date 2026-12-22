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

IMAGE="${ZOP_TEST_IMAGE}"
NETWORK="${ZOP_DOCKER_NETWORK}"
CONTEXT="${ZOP_DOCKER_CONTEXT}"
LLM_URL="${ZOP_TEST_LLM_URL}"
TEST_MODEL="${ZOP_TEST_MODEL}"

DOCKER="docker --context ${CONTEXT}"

echo "=== Integration Pre-flight Checks ==="

# 0. Fail fast if the gitignored vendored trees are absent (fresh clone).
bash "${SCRIPT_DIR}/lib/check-vendored-trees.sh" "${PROJECT_DIR}" || exit 1

# 1. Check ZOP_TEST_LLM_URL is non-empty
if [ -z "${LLM_URL}" ]; then
  echo "FATAL: ZOP_TEST_LLM_URL is not set"
  echo "FATAL: Set ZOP_TEST_LLM_URL to your LLM server endpoint"
  echo "FATAL: Example: export ZOP_TEST_LLM_URL=\"http://localhost:11434/v1\""
  exit 1
fi
echo "LLM URL: ${LLM_URL}"

# 2. Check LLM is reachable
if ! curl -s --max-time 5 "${LLM_URL%/v1}/health" >/dev/null 2>&1 && \
   ! curl -s --max-time 5 "${LLM_URL}" >/dev/null 2>&1; then
  echo "FATAL: LLM not reachable at ${LLM_URL}"
  echo "FATAL: Check that your LLM server is running and ZOP_TEST_LLM_URL is correct"
  echo "FATAL: Integration tests require a real LLM to run"
  exit 1
fi
echo "LLM is reachable at ${LLM_URL}"
echo "Model: ${TEST_MODEL}"

echo ""
echo "=== Integration Tests ==="

# Build Docker image (provides whisper/sherpa libs for CGO)
$DOCKER build --target test -t "${IMAGE}" "${PROJECT_DIR}"

# Run integration tests in Docker. The tree is streamed in on stdin instead of
# bind-mounted (see test-container.sh): no stale files, no host permission
# dependency.
source "${SCRIPT_DIR}/lib/test-container.sh"
run_in_test_container "${IMAGE}" \
  --network "${NETWORK}" \
  --add-host=host.docker.internal:host-gateway \
  -e "ZOP_TEST_LLM_URL=${LLM_URL}" \
  -e "ZOP_TEST_MODEL=${TEST_MODEL}" \
  -- \
  go test -tags "whisper tts" -count=1 -run 'Integration|LLM|Provider' -v ./...

echo ""
echo "Integration tests complete."
