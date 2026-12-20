#!/usr/bin/env bash
# test-e2e.sh — Run Playwright E2E tests in Docker against the zop web UI
# Requires: remote Playwright browser server reachable at PLAYWRIGHT_WS_URI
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
PLAYWRIGHT_WS="${PLAYWRIGHT_WS_URI}"

DOCKER="docker --context ${CONTEXT}"

# PLAYWRIGHT_WS_URI is the host-side view (ws://localhost:9222/ws); the runner
# gets the Colima-side view (ws://host.docker.internal:9222/ws) below.
# Derive the check host from PLAYWRIGHT_WS (strip scheme and path).
CHECK_HOST="$(echo "${PLAYWRIGHT_WS}" | sed -E 's#^(wss?|https?)://##' | cut -d: -f1)"
CHECK_PORT="$(echo "${PLAYWRIGHT_WS}" | sed -E 's#^(wss?|https?)://##' | cut -d: -f2 | cut -d/ -f1)"

echo "=== E2E Pre-flight Checks ==="

# 1. Check PLAYWRIGHT_WS_URI is non-empty
if [ -z "${PLAYWRIGHT_WS}" ]; then
  echo "FATAL: PLAYWRIGHT_WS_URI is not set"
  echo "FATAL: Set PLAYWRIGHT_WS_URI to the Playwright browser server WebSocket endpoint"
  echo "FATAL: Example: export PLAYWRIGHT_WS_URI=\"ws://localhost:9222/ws\""
  exit 1
fi
echo "Playwright WS URI: ${PLAYWRIGHT_WS}"

# 2. Check the Playwright browser server is reachable on host loopback. The
# browser runs in the DEFAULT docker context with host networking and binds
# 127.0.0.1 only; Colima containers reach it via host.docker.internal.
if ! curl -s --max-time 5 "http://${CHECK_HOST}:${CHECK_PORT}/json" | grep -q wsEndpointPath; then
  echo "FATAL: Playwright browser server not reachable at ${CHECK_HOST}:${CHECK_PORT}"
  echo "FATAL: start it with ~/bin/playwright-server.sh start"
  exit 1
fi
echo "Playwright browser server is reachable at ${CHECK_HOST}:${CHECK_PORT}"

echo ""
echo "=== E2E Tests (Playwright) ==="

# Fail fast if the gitignored vendored trees are absent (fresh clone). The test
# stage COPYs them regardless of BUILD_TAGS.
bash "${SCRIPT_DIR}/lib/check-vendored-trees.sh" "${PROJECT_DIR}" || exit 1

# Build test image (skip TTS CGO since sherpa-onnx libs aren't needed for web UI tests)
$DOCKER build --target test -t "${IMAGE}" --build-arg BUILD_TAGS="" "${PROJECT_DIR}"

# Start zop web server on the shared network. Its port is published on host
# loopback only. The config is copied in through
# a docker volume seeded from stdin, not a bind mount (colima served stale
# bind-mounted files).
echo "Starting zop web server..."
$DOCKER volume rm zop-e2e-server-config >/dev/null 2>&1 || true
$DOCKER volume create zop-e2e-server-config >/dev/null
$DOCKER run --rm -i -v zop-e2e-server-config:/cfg --entrypoint sh "${IMAGE}" \
  -c 'cat > /cfg/config.toml' < "${PROJECT_DIR}/playwright-tests/test-config.toml"
$DOCKER run -d --rm \
  --name zop-e2e-server \
  --network "${NETWORK}" \
  -p "127.0.0.1:${HOST_PORT}:8080" \
  -v zop-e2e-server-config:/root/.config/zop \
  -e ZOP_TEST_API_KEY=na \
  "${IMAGE}" \
  /usr/local/bin/zop web --addr :8080

cleanup() {
  echo "Stopping zop web server..."
  $DOCKER stop zop-e2e-server 2>/dev/null || true
}
trap cleanup EXIT

# Wait for server
echo "Waiting for web server..."
for i in $(seq 1 30); do
  if curl -s --max-time 1 "http://localhost:${HOST_PORT}/api/health" >/dev/null 2>&1; then
    echo "Server ready."
    break
  fi
  [ $i -eq 30 ] && { echo "Server failed to start."; exit 1; }
  sleep 1
done

# The Colima test runner reaches the host-networked browser server through
# host.docker.internal (Lima maps that to host loopback). The browser itself
# opens http://127.0.0.1:<HOST_PORT>, where Colima forwards the zop web UI.
RUNNER_PLAYWRIGHT_WS="${ZOP_E2E_PLAYWRIGHT_WS:-ws://host.docker.internal:9222/ws}"
BROWSER_WEB_URL="http://127.0.0.1:${HOST_PORT}"

# Run Playwright tests inside Docker, connecting to remote WS.
# The runner's exit status is propagated: a failing spec must fail this pass.
RC=0
$DOCKER run --rm \
  --network "${NETWORK}" \
  -e PLAYWRIGHT_WS_URI="${RUNNER_PLAYWRIGHT_WS}" \
  -e ZOP_WEB_URL="${BROWSER_WEB_URL}" \
  "${IMAGE}" \
  bash /playwright/run.sh "${BROWSER_WEB_URL}" 2>&1 || RC=$?

echo ""
echo "E2E tests complete (rc=${RC})."
exit "${RC}"
