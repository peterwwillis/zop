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
SKIPPED=0
check_pass() { echo "  [PASS] $1"; PASSED=$((PASSED + 1)); }
check_fail() { echo "  [FAIL] $1"; FAILED=$((FAILED + 1)); }
check_skip() { echo "  [SKIP] $1"; SKIPPED=$((SKIPPED + 1)); }

# Forwarded to the in-container `go test`: TEST_ARGS for extra flags (e.g.
# TEST_ARGS="-race -coverprofile=coverage.out") and BUILD_TAGS for the build
# tags (default "whisper tts", empty means a -novoice build).
TEST_ARGS="${TEST_ARGS:-}"
TAGS="${BUILD_TAGS-whisper tts}"

cd "${PROJECT_DIR}"

cat <<'EOF'
=== Zop Test Suite (LOCAL FULL-STACK ONLY) ===
This path needs a colima Docker context (ZOP_DOCKER_CONTEXT), a Playwright
browser server (PLAYWRIGHT_WS_URI) and usually a live LLM (ZOP_TEST_LLM_URL).
It CANNOT pass on a GitHub runner: CI runs the untagged Go suite plus the
no-LLM Playwright job in .github/workflows/test.yml instead.
EOF
echo "Docker context: ${CONTEXT}"
echo "Docker network: ${NETWORK}"
echo "Build tags:     ${TAGS:-<none>}"
echo "Test args:      ${TEST_ARGS:-<none>}"
echo ""

# ── Build test image ──
echo "--- Building test image ---"
# Fail fast if the gitignored vendored trees are absent (fresh clone).
bash "${SCRIPT_DIR}/lib/check-vendored-trees.sh" "${PROJECT_DIR}" || exit 1

$DOCKER build --target test --build-arg BUILD_TAGS="${TAGS}" -t "${IMAGE}" . || {
  echo "Image build failed."
  exit 1
}
echo ""

# Source streamed in on stdin, never bind-mounted (see test-container.sh).
source "${SCRIPT_DIR}/lib/test-container.sh"

# ── Pass 1: Unit Tests ──
echo "=== Pass 1: Unit Tests ==="
if run_in_test_container "${IMAGE}" \
    --cap-drop ALL --security-opt no-new-privileges:true \
    -e TEST_ARGS="${TEST_ARGS}" \
    -- \
    sh -c 'go test -tags "$BUILD_TAGS" -count=1 $TEST_ARGS ./...'; then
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
  if run_in_test_container "${IMAGE}" \
      --network "${NETWORK}" \
      --add-host=host.docker.internal:host-gateway \
      -e ZOP_TEST_LLM_URL="${LLM_URL}" \
      -e ZOP_TEST_MODEL="${TEST_MODEL}" \
      -e TEST_ARGS="${TEST_ARGS}" \
      -e TEST_RUN='Integration|LLM|Provider' \
      -- \
      sh -c 'go test -tags "$BUILD_TAGS" -count=1 $TEST_ARGS -run "$TEST_RUN" -v ./...'; then
    check_pass "Integration tests"
  else
    check_fail "Integration tests"
  fi
else
  echo "LLM not available at ${LLM_URL} — skipping integration tests."
  echo "  Set ZOP_TEST_LLM_URL or start your LLM to enable."
  check_skip "Integration tests (no LLM at ${LLM_URL})"
fi
echo ""

# ── Pass 3: E2E Tests ──
echo "=== Pass 3: E2E Tests ==="

# Playwright is optional tooling here: skip this pass (exit 0) instead of
# hard-failing when the browser server is simply not running.
# The browser server is the generic `playwright` container started by
# ~/bin/playwright-server.sh (docker-compose.test.yml: container_name:
# playwright). PLAYWRIGHT_CONTAINER_NAME overrides the name; the older
# zop-playwright name is still accepted.
PLAYWRIGHT_CONTAINER=""
for candidate in "${PLAYWRIGHT_CONTAINER_NAME:-}" playwright zop-playwright; do
  [ -n "${candidate}" ] || continue
  if $DOCKER ps --format '{{.Names}}' | grep -qx "${candidate}"; then
    PLAYWRIGHT_CONTAINER="${candidate}"
    break
  fi
done
E2E_SKIP=""
if [ -z "${PLAYWRIGHT_WS}" ]; then
  E2E_SKIP="PLAYWRIGHT_WS_URI is not set"
elif [ -z "${PLAYWRIGHT_CONTAINER}" ]; then
  E2E_SKIP="no Playwright container is running (looked for ${PLAYWRIGHT_CONTAINER_NAME:-playwright})"
fi

if [ -n "${E2E_SKIP}" ]; then
  check_skip "E2E tests (${E2E_SKIP})"
  echo "  Start a browser server and re-run with PLAYWRIGHT_WS_URI set to the"
  echo "  ws URL it prints; the exact command is in .github/workflows/test.yml"
  echo "  (webui-e2e job, \"Start Playwright browser server\")."
else
  if bash "${SCRIPT_DIR}/test-e2e.sh"; then
    check_pass "E2E tests"
  else
    check_fail "E2E tests"
  fi
fi
echo ""

# ── Summary ──
echo "=== Results ==="
echo "Passed:  ${PASSED}"
echo "Failed:  ${FAILED}"
echo "Skipped: ${SKIPPED}"
[ "${FAILED}" -gt 0 ] && exit 1
echo "All tests passed."
