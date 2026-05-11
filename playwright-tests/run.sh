#!/usr/bin/env bash
set -euo pipefail
# run.sh — Run Playwright E2E tests against a remote browser server
# Args: $1 = zop web UI base URL (e.g. http://localhost:8080)

ZOP_WEB_URL="${1:-http://localhost:8080}"
PLAYWRIGHT_WS="${PLAYWRIGHT_WS_URI:-http://localhost:3000/ws}"
TEST_DIR="/playwright-tests"

if ! curl -s --max-time 5 "${PLAYWRIGHT_WS}" >/dev/null 2>&1 && \
   ! curl -s --max-time 5 "$(echo "${PLAYWRIGHT_WS}" | sed 's|/ws$|/json|')" >/dev/null 2>&1; then
  echo "ERROR: Playwright browser server not reachable at ${PLAYWRIGHT_WS}"
  echo "Start it with:"
  echo "  docker run -d --name playwright -p 3000:3000 \\"
  echo "    mcr.microsoft.com/playwright:v1.58.2-noble \\"
  echo "    npx playwright launch-server chromium --port=3000 --ws-path=/ws"
  exit 1
fi

echo "Running Playwright E2E tests..."
echo "  Web UI: ${ZOP_WEB_URL}"
echo "  Browser WS: ${PLAYWRIGHT_WS}"

# Install Node + Playwright if not already present
if ! command -v node &>/dev/null; then
  apt-get update -qq && apt-get install -y -qq nodejs npm >/dev/null 2>&1 || true
fi

if ! command -v npx &>/dev/null; then
  npm install -g npx >/dev/null 2>&1 || true
fi

cd "${TEST_DIR}"

# Install Playwright
[ -d node_modules ] || npm init -y >/dev/null 2>&1
[ -d node_modules/@playwright ] || npm install @playwright/test@1.58.2 >/dev/null 2>&1

# Run tests
PLAYWRIGHT_WS_URI="${PLAYWRIGHT_WS}" \
  npx playwright test --config=playwright.config.ts 2>&1

echo ""
echo "Playwright tests complete."
