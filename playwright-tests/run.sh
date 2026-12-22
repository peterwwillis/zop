#!/usr/bin/env bash
set -euo pipefail
# run.sh — Run Playwright E2E tests inside Docker against a remote browser server
# Args: $1 = zop web UI base URL (e.g. http://localhost:8080)

ZOP_WEB_URL="${1:-http://localhost:8080}"
PLAYWRIGHT_WS="${PLAYWRIGHT_WS_URI:-ws://host.docker.internal:9222/ws}"
# Health probe goes to the bare host:port (/json), not the /ws path.
PLAYWRIGHT_HTTP="$(echo "${PLAYWRIGHT_WS}" | sed -E 's|^ws|http|; s#^(https?://[^/]+).*#\1#')"
TEST_DIR="/playwright-tests"

if ! curl -s --max-time 5 "${PLAYWRIGHT_HTTP}/json" | grep -q wsEndpointPath; then
  echo "ERROR: Playwright browser server not reachable at ${PLAYWRIGHT_WS}"
  echo "Set PLAYWRIGHT_WS_URI to the correct WebSocket endpoint."
  exit 1
fi

echo "Running Playwright E2E tests..."
echo "  Web UI: ${ZOP_WEB_URL}"
echo "  Browser WS: ${PLAYWRIGHT_WS}"

cd "${TEST_DIR}"

# Run tests
PLAYWRIGHT_WS_URI="${PLAYWRIGHT_WS}" \
  npx playwright test --config=playwright.config.ts 2>&1

echo ""
echo "Playwright tests complete."