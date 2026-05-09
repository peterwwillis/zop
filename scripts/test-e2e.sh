#!/usr/bin/env bash
set -euo pipefail

# test-e2e.sh — Run Pass 3: Playwright E2E Tests in Docker
# Usage: ./scripts/test-e2e.sh
# Requires: Playwright container running with WebSocket endpoint

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
IMAGE_NAME="${ZOP_TEST_IMAGE:-zop-test}"

PLAYWRIGHT_WS_URI="${PLAYWRIGHT_WS_URI:-}"
PLAYWRIGHT_CONTAINER="${PLAYWRIGHT_CONTAINER:-zop-playwright}"

echo "=== Zop E2E Tests (Pass 3) ==="

# Check if Playwright container is running
if ! docker ps --format '{{.Names}}' | grep -q "^${PLAYWRIGHT_CONTAINER}\$"; then
    echo "ERROR: Playwright container '${PLAYWRIGHT_CONTAINER}' is not running."
    echo ""
    echo "Please start it with:"
    echo "  docker run -d --name ${PLAYWRIGHT_CONTAINER} \\"
    echo "    -p 9222:9222 \\"
    echo "    mcr.microsoft.com/playwright:v1.58.2-noble \\"
    echo "    npx playwright launch-server chromium --port=9222 --ws-path=/ws"
    echo ""
    echo "Then set the WebSocket URI:"
    echo "  export PLAYWRIGHT_WS_URI=\"ws://localhost:9222/ws\""
    exit 1
fi

# Prompt for WS URI if not set
if [[ -z "${PLAYWRIGHT_WS_URI}" ]]; then
    echo "Enter the Playwright WebSocket URI (e.g., ws://localhost:9222/ws):"
    read -r PLAYWRIGHT_WS_URI
    if [[ -z "${PLAYWRIGHT_WS_URI}" ]]; then
        echo "ERROR: PLAYWRIGHT_WS_URI is required."
        exit 1
    fi
fi

echo "Building test image..."
docker build --target test -t "${IMAGE_NAME}" "${PROJECT_DIR}"

# Create a shared Docker network
NETWORK_NAME="zop-test-network"
if ! docker network ls --format '{{.Name}}' | grep -q "^${NETWORK_NAME}\$"; then
    echo "Creating Docker network ${NETWORK_NAME}..."
    docker network create "${NETWORK_NAME}"
fi

# Connect Playwright container to the network
if ! docker network inspect "${NETWORK_NAME}" --format '{{json .Containers}}' | grep -q "${PLAYWRIGHT_CONTAINER}"; then
    echo "Connecting Playwright container to network..."
    docker network connect "${NETWORK_NAME}" "${PLAYWRIGHT_CONTAINER}" || true
fi

echo "Running Playwright E2E tests..."
docker run --rm \
    --network "${NETWORK_NAME}" \
    --cap-drop ALL \
    --security-opt no-new-privileges:true \
    -e "PLAYWRIGHT_WS_URI=${PLAYWRIGHT_WS_URI}" \
    -e "CI=1" \
    -v "${PROJECT_DIR}/playwright-tests:/playwright-tests:ro" \
    "${IMAGE_NAME}" \
    bash -c '
        # Install Node.js and Playwright in the test container
        apt-get update && apt-get install -y --no-install-recommends nodejs npm curl >/dev/null 2>&1
        mkdir -p /e2e && cd /e2e
        npm init -y >/dev/null 2>&1
        npm install @playwright/test@1.58.2 >/dev/null 2>&1
        npx playwright install chromium >/dev/null 2>&1
        cp -r /playwright-tests/* .
        PLAYWRIGHT_WS_URI="${PLAYWRIGHT_WS_URI}" npx playwright test
    '

echo "=== E2E tests passed ==="
