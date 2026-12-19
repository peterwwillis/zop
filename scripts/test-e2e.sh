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

# 2. Check Playwright container is running (assumed pre-started by user).
# The default name is the one docker-compose.test.yml gives the browser server
# (container_name: zop-playwright) and the one scripts/start-playwright.sh
# prints; the old default 'playwright' matched neither, so a correctly started
# server failed this pre-flight. PLAYWRIGHT_CONTAINER_NAME still overrides, and
# a container named 'playwright' (an older setup) is still accepted.
RUNNING_CONTAINERS="$($DOCKER ps --format '{{.Names}}')"
find_playwright_container() {
  local candidate
  for candidate in "${PLAYWRIGHT_CONTAINER_NAME:-}" zop-playwright playwright; do
    [ -n "${candidate}" ] || continue
    if grep -qx "${candidate}" <<< "${RUNNING_CONTAINERS}"; then
      PLAYWRIGHT_CONTAINER="${candidate}"
      return 0
    fi
  done
  return 1
}

if ! find_playwright_container; then
  echo "FATAL: no Playwright container is running (looked for ${PLAYWRIGHT_CONTAINER_NAME:-zop-playwright})"
  echo "FATAL: Start a playwright browser server and set PLAYWRIGHT_WS_URI to the"
  echo "FATAL: ws URL it prints (scripts/start-playwright.sh prints both)."
  $DOCKER ps -a --filter "name=playwright" 2>/dev/null || true
  exit 1
fi
echo "Playwright container '${PLAYWRIGHT_CONTAINER}' is running"

# 3. Check Playwright WS endpoint is reachable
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

# Fail fast if the gitignored vendored trees are absent (fresh clone). The test
# stage COPYs them regardless of BUILD_TAGS.
bash "${SCRIPT_DIR}/lib/check-vendored-trees.sh" "${PROJECT_DIR}" || exit 1

# Build test image (skip TTS CGO since sherpa-onnx libs aren't needed for web UI tests)
$DOCKER build --target test -t "${IMAGE}" --build-arg BUILD_TAGS="" "${PROJECT_DIR}"

# Start zop web server on the shared network. The config is copied in through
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
  -p "${HOST_PORT}:8080" \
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

# Derive Docker-side Playwright WS URI (localhost -> host.docker.internal)
# from inside a container, localhost is the container itself, not the host.
DOCKER_PLAYWRIGHT_WS="${PLAYWRIGHT_WS}"
if echo "${DOCKER_PLAYWRIGHT_WS}" | grep -q '//localhost'; then
  DOCKER_PLAYWRIGHT_WS="$(echo "${DOCKER_PLAYWRIGHT_WS}" | sed 's|//localhost|//host.docker.internal|')"
fi

# Translate http:// to ws:// for the Playwright test runner (playwright expects ws://)
# but keep the http:// prefix for curl-based pre-flight checks.
DOCKER_PLAYWRIGHT_WS="$(echo "${DOCKER_PLAYWRIGHT_WS}" | sed 's|^http://|ws://|')"
if echo "${DOCKER_PLAYWRIGHT_WS}" | grep -q '/ws$'; then
  DOCKER_PLAYWRIGHT_WS="${DOCKER_PLAYWRIGHT_WS%/ws}"
fi

# Run Playwright tests inside Docker, connecting to remote WS.
# Both containers are on ai-agent-lab network, so the test container
# reaches zop-e2e-server by its container name (port 8080, internal).
# The runner's exit status is propagated: a failing spec must fail this pass.
RC=0
$DOCKER run --rm \
  --network "${NETWORK}" \
  -e PLAYWRIGHT_WS_URI="${DOCKER_PLAYWRIGHT_WS}" \
  -e ZOP_WEB_URL="http://zop-e2e-server:8080" \
  "${IMAGE}" \
  bash /playwright/run.sh "http://zop-e2e-server:8080" 2>&1 || RC=$?

echo ""
echo "E2E tests complete (rc=${RC})."
exit "${RC}"
