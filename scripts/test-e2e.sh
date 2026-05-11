#!/usr/bin/env bash
set -euo pipefail
# test-e2e.sh — Run Playwright E2E tests in Docker against the zop web UI
# Requires: remote Playwright browser server reachable at PLAYWRIGHT_WS_URI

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
HOST_PORT="${ZOP_WEB_PORT:-18580}"
PLAYWRIGHT_WS="${PLAYWRIGHT_WS_URI:-http://localhost:3000/ws}"

DOCKER="docker"
[ "${CONTEXT}" != "default" ] && DOCKER="docker --context ${CONTEXT}"

echo "=== E2E Tests (Playwright) ==="

# Check Playwright availability
if ! curl -s --max-time 3 "${PLAYWRIGHT_WS}" >/dev/null 2>&1 && \
   ! curl -s --max-time 3 "$(echo "${PLAYWRIGHT_WS}" | sed 's|/ws$|/json|')" >/dev/null 2>&1; then
  echo "ERROR: Playwright not reachable at ${PLAYWRIGHT_WS}"
  echo "Set PLAYWRIGHT_WS_URI to the correct WebSocket endpoint."
  exit 1
fi

echo "Playwright available at ${PLAYWRIGHT_WS}"

# Build test image
$DOCKER build --target test -t "${IMAGE}" "${PROJECT_DIR}"

# Start zop web server on the shared network
echo "Starting zop web server..."
$DOCKER run -d --rm \
  --name zop-e2e-server \
  --network "${NETWORK}" \
  -p "${HOST_PORT}:8080" \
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