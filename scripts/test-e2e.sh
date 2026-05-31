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

# When running inside Docker on the ai-agent-lab network, reach Playwright
# by its container name ("playwright"), not localhost.
# Derive the check host from PLAYWRIGHT_WS (strip scheme and path).
CHECK_HOST="$(echo "${PLAYWRIGHT_WS}" | sed -E 's|^https?://||' | cut -d: -f1)"
CHECK_PORT="$(echo "${PLAYWRIGHT_WS}" | sed -E 's|^https?://||' | cut -d: -f2 | cut -d/ -f1)"

echo "=== E2E Pre-flight Checks ==="

# 1. Check PLAYWRIGHT_WS_URI is non-empty
if [ -z "${PLAYWRIGHT_WS}" ]; then
  echo "FATAL: PLAYWRIGHT_WS_URI is not set"
  echo "FATAL: Set PLAYWRIGHT_WS_URI to the Playwright browser server WebSocket endpoint"
  echo "FATAL: Example: export PLAYWRIGHT_WS_URI=\"ws://localhost:9222/ws\""
  exit 1
fi
echo "Playwright WS URI: ${PLAYWRIGHT_WS}"

# 2. Start Playwright container (if not already running)
$SCRIPT_DIR/start-playwright.sh

# 3. Check Playwright container is running
PLAYWRIGHT_CONTAINER="${PLAYWRIGHT_CONTAINER_NAME:-zop-playwright}"
if ! $DOCKER ps --format '{{.Names}}' | grep -q "^${PLAYWRIGHT_CONTAINER}$"; then
  echo "FATAL: Playwright container '${PLAYWRIGHT_CONTAINER}' is not running"
  echo "FATAL: Run '$SCRIPT_DIR/start-playwright.sh' to start it"
  $DOCKER ps -a --filter "name=${PLAYWRIGHT_CONTAINER}" 2>/dev/null || true
  exit 1
fi
echo "Playwright container '${PLAYWRIGHT_CONTAINER}' is running"

# 4. Check Playwright WS endpoint is reachable
if ! curl -s --max-time 5 "http://${CHECK_HOST}:${CHECK_PORT}" >/dev/null 2>&1 && \
   ! curl -s --max-time 5 "http://${CHECK_HOST}:${CHECK_PORT}/json" >/dev/null 2>&1; then
  echo "FATAL: Playwright not reachable at ${CHECK_HOST}:${CHECK_PORT}"
  echo "FATAL: Check that the Playwright browser server is running and WS endpoint is accessible"
  echo "FATAL: Set PLAYWRIGHT_WS_URI to the correct WebSocket endpoint"
  exit 1
fi
echo "Playwright WebSocket endpoint is reachable at ${CHECK_HOST}:${CHECK_PORT}"

echo ""
echo "=== E2E Tests (Playwright) ==="

# Build test image
$DOCKER build --target test -t "${IMAGE}" "${PROJECT_DIR}"

# Start zop web server on the shared network
echo "Starting zop web server..."
$DOCKER run -d --rm \
  --name zop-e2e-server \
  --network "${NETWORK}" \
  -p "${HOST_PORT}:8080" \
  -v "${PROJECT_DIR}/playwright-tests/test-config.toml:/root/.config/zop/config.toml:ro" \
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

# Run Playwright tests inside Docker, connecting to remote WS
$DOCKER run --rm \
  --network "${NETWORK}" \
  -e PLAYWRIGHT_WS_URI="${PLAYWRIGHT_WS}" \
  -e ZOP_WEB_URL="http://localhost:${HOST_PORT}" \
  "${IMAGE}" \
  bash /playwright/run.sh "http://localhost:${HOST_PORT}" 2>&1 || true

echo ""
echo "E2E tests complete."
