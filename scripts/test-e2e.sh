#!/usr/bin/env bash
set -euo pipefail
# test-e2e.sh — Run Playwright E2E tests against the zop web UI
# Requires: remote Playwright browser server at PLAYWRIGHT_WS (or localhost:3000/ws)
# The zop web server is started in Docker on the ai-agent-lab network.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
IMAGE="zop-test"
NETWORK="${ZOP_DOCKER_NETWORK:-ai-agent-lab}"
CONTEXT="${ZOP_DOCKER_CONTEXT:-colima-ai-agent-1}"
HOST_PORT="${ZOP_WEB_PORT:-18580}"

DOCKER="docker"
[ "${CONTEXT}" != "default" ] && DOCKER="docker --context ${CONTEXT}"

IN_DOCKER=false
[ -f /.dockerenv ] || grep -q docker /proc/1/cgroup 2>/dev/null && IN_DOCKER=true

if $IN_DOCKER; then
  PLAYWRIGHT_WS="http://playwright:3000/ws"
else
  PLAYWRIGHT_WS="${PLAYWRIGHT_WS_URI:-http://localhost:3000/ws}"
fi

echo "=== E2E Tests (Playwright) ==="

# Check Playwright availability
if ! curl -s --max-time 3 "${PLAYWRIGHT_WS}" >/dev/null 2>&1 && \
   ! curl -s --max-time 3 "$(echo "${PLAYWRIGHT_WS}" | sed 's|/ws$|/json|')" >/dev/null 2>&1; then
  echo "ERROR: Playwright not reachable at ${PLAYWRIGHT_WS}"
  echo "Start it with:"
  echo "  docker --context ${CONTEXT} run -d --name playwright \\"
  echo "    --network ${NETWORK} -p 3000:3000 \\"
  echo "    mcr.microsoft.com/playwright:v1.58.2-noble \\"
  echo "    npx playwright launch-server chromium --port=3000 --ws-path=/ws"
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

# Run Playwright tests from the host, connecting to remote WS
PLAYWRIGHT_WS_URI="${PLAYWRIGHT_WS}" \
  bash "${SCRIPT_DIR}/../playwright-tests/run.sh" \
  "http://localhost:${HOST_PORT}" 2>&1 || true

echo ""
echo "E2E tests complete."