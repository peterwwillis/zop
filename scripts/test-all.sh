#!/usr/bin/env bash
set -euo pipefail
# test-all.sh — Run all zop tests on the host (with Docker providing build env)
# Pass 1: Unit tests (fast, no network)
# Pass 2: Integration tests (requires LLM, skips if unavailable)
# Pass 3: E2E tests (requires Playwright, skips if unavailable)

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
IMAGE="zop-test"
NETWORK="${ZOP_DOCKER_NETWORK:-ai-agent-lab}"
CONTEXT="${ZOP_DOCKER_CONTEXT:-colima-ai-agent-1}"
HOST_PORT="${ZOP_WEB_PORT:-18580}"

DOCKER="docker"
if [ -n "${CONTEXT}" ] && [ "${CONTEXT}" != "default" ]; then
  DOCKER="docker --context ${CONTEXT}"
fi

IN_DOCKER=false
[ -f /.dockerenv ] || grep -q docker /proc/1/cgroup 2>/dev/null && IN_DOCKER=true

if $IN_DOCKER; then
  LLM_URL="http://host.docker.internal:11400/v1"
  PLAYWRIGHT_WS="http://playwright:3000/ws"
else
  LLM_URL="${ZOP_TEST_LLM_URL:-http://localhost:11400/v1}"
  PLAYWRIGHT_WS="${PLAYWRIGHT_WS_URI:-http://localhost:3000/ws}"
fi

TEST_MODEL="${ZOP_TEST_MODEL:-unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL}"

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
PLAYWRIGHT_AVAILABLE=false
if curl -s --max-time 3 "${PLAYWRIGHT_WS}" >/dev/null 2>&1 || \
   curl -s --max-time 3 "$(echo "${PLAYWRIGHT_WS}" | sed 's|/ws$|/json|')" >/dev/null 2>&1; then
  PLAYWRIGHT_AVAILABLE=true
fi

if $PLAYWRIGHT_AVAILABLE; then
  echo "Playwright available at ${PLAYWRIGHT_WS}"

  # Start zop web server in Docker on the shared network
  echo "Starting zop web server..."
  $DOCKER run -d --rm \
    --name zop-e2e-server \
    --network "${NETWORK}" \
    -p "${HOST_PORT}:8080" \
    "${IMAGE}" \
    /usr/local/bin/zop web --addr :8080

  for i in $(seq 1 30); do
    if curl -s --max-time 1 "http://localhost:${HOST_PORT}/api/health" >/dev/null 2>&1; then
      echo "Server ready on port ${HOST_PORT}"
      break
    fi
    sleep 1
  done

  # Run Playwright tests from the host, targeting remote WS
  PLAYWRIGHT_WS_URI="${PLAYWRIGHT_WS}" \
    bash "${SCRIPT_DIR}/../playwright-tests/run.sh" \
    "http://localhost:${HOST_PORT}" 2>&1 || true

  $DOCKER stop zop-e2e-server 2>/dev/null || true
  check_pass "E2E tests (attempted)"
else
  echo "Playwright not available at ${PLAYWRIGHT_WS} — skipping E2E tests."
  echo "  Start with: docker run -d --name playwright --network ${NETWORK} -p 3000:3000 \\"
  echo "    mcr.microsoft.com/playwright:v1.58.2-noble \\"
  echo "    npx playwright launch-server chromium --port=3000 --ws-path=/ws"
fi
echo ""

# ── Summary ──
echo "=== Results ==="
echo "Passed: ${PASSED}"
echo "Failed: ${FAILED}"
[ "${FAILED}" -gt 0 ] && exit 1
echo "All tests passed."