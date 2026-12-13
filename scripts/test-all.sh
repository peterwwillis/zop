#!/usr/bin/env bash
# test-all.sh — Run all zop tests in Docker, three passes
# Pass 1: Unit tests (fast, no network)
# Pass 2: Integration tests (requires LLM, skips if unavailable)
# Pass 3: E2E tests (requires Playwright, skips if unavailable)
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
HOST_PORT="${ZOP_WEB_PORT}"
LLM_URL="${ZOP_TEST_LLM_URL}"
PLAYWRIGHT_WS="${PLAYWRIGHT_WS_URI}"
TEST_MODEL="${ZOP_TEST_MODEL}"

DOCKER="docker --context ${CONTEXT}"

PASSED=0
FAILED=0
check_pass() { echo "  [PASS] $1"; PASSED=$((PASSED + 1)); }
check_fail() { echo "  [FAIL] $1"; FAILED=$((FAILED + 1)); }

cd "${PROJECT_DIR}"

echo "=== Zop Test Suite ==="
echo "Docker context: ${CONTEXT}"
echo "Docker network: ${NETWORK}"
echo ""

# ── Build test image ──
echo "--- Building test image ---"
# Fail fast if the gitignored vendored trees are absent (fresh clone).
bash "${SCRIPT_DIR}/lib/check-vendored-trees.sh" "${PROJECT_DIR}" || exit 1

$DOCKER build --target test -t "${IMAGE}" . || {
  echo "Image build failed."
  exit 1
}
echo ""

# ── Pass 1: Unit Tests ──
echo "=== Pass 1: Unit Tests ==="
if $DOCKER run --rm \
    --cap-drop ALL --security-opt no-new-privileges:true \
    -v "${PROJECT_DIR}:/test" \
    -w /test \
    "${IMAGE}" \
    go test -tags "whisper tts" -count=1 ./...; then
  check_pass "Unit tests"
else
  check_fail "Unit tests"
fi
echo ""

# ── Pass 2: Integration Tests ──
echo "=== Pass 2: Integration Tests ==="
LLM_REACHABLE=false
if curl -s --max-time 3 "${LLM_URL%/v1}/health" >/dev/null 2>&1 || \
   curl -s --max-time 3 "${LLM_URL}" >/dev/null 2>&1; then
  LLM_REACHABLE=true
fi

if $LLM_REACHABLE; then
  echo "LLM available at ${LLM_URL}"
  if $DOCKER run --rm \
      --network "${NETWORK}" \
      --add-host=host.docker.internal:host-gateway \
      -v "${PROJECT_DIR}:/test" \
      -w /test \
      -e ZOP_TEST_LLM_URL="${LLM_URL}" \
      -e ZOP_TEST_MODEL="${TEST_MODEL}" \
      "${IMAGE}" \
      go test -tags "whisper tts" -count=1 -run 'Integration|LLM|Provider' -v ./...; then
    check_pass "Integration tests"
  else
    check_fail "Integration tests"
  fi
else
  echo "LLM not available at ${LLM_URL} — skipping integration tests."
  echo "  Set ZOP_TEST_LLM_URL or start your LLM to enable."
fi
echo ""

# ── Pass 3: E2E Tests ──
echo "=== Pass 3: E2E Tests ==="

$SCRIPT_DIR/test-e2e.sh

echo ""

# ── Summary ──
echo "=== Results ==="
echo "Passed: ${PASSED}"
echo "Failed: ${FAILED}"
[ "${FAILED}" -gt 0 ] && exit 1
echo "All tests passed."
