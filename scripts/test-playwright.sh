#!/usr/bin/env bash
# test-playwright.sh — Run Playwright E2E tests inside Docker
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

# Load .env if present
if [ -f "${PROJECT_DIR}/.env" ]; then
  set -a
  source "${PROJECT_DIR}/.env"
  set +a
fi
if [ -f "${PROJECT_DIR}/.env.local" ]; then
  set -a
  source "${PROJECT_DIR}/.env.local"
  set +a
fi

: "${ZOP_E2E_DOCKER_CONTEXT:=colima-ai-agent-1}"
: "${ZOP_E2E_NETWORK:=ai-agent-lab}"
: "${ZOP_E2E_PLAYWRIGHT_WS:=http://172.20.0.21:3000/ws}"
: "${ZOP_E2E_WEB_PORT:=18580}"
: "${ZOP_E2E_LLM_URL:=http://host.docker.internal:11400/v1}"
: "${ZOP_E2E_MODEL:=unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL}"

DOCKER="docker --context ${ZOP_E2E_DOCKER_CONTEXT}"

cleanup() {
  echo "Stopping zop-e2e container..."
  $DOCKER stop zop-e2e 2>/dev/null || true
}
trap cleanup EXIT

echo "=== Building runtime image ==="
$DOCKER build --target runtime -t zop-e2e "${PROJECT_DIR}"

echo "=== Starting zop-e2e ==="
$DOCKER compose -f "${PROJECT_DIR}/playwright-tests/docker-compose.playwright.yml" up -d

echo "=== Waiting for /api/health ==="
for i in $(seq 1 30); do
  if curl -s --max-time 1 "http://localhost:${ZOP_E2E_WEB_PORT}/api/health" >/dev/null 2>&1; then
    echo "Server ready."
    break
  fi
  [ $i -eq 30 ] && { echo "Server failed to start."; exit 1; }
  sleep 1
done

echo "=== Running Playwright tests ==="
$DOCKER run --rm \
  --network "${ZOP_E2E_NETWORK}" \
  -e PLAYWRIGHT_WS_URI="${ZOP_E2E_PLAYWRIGHT_WS}" \
  -e ZOP_WEB_URL="http://zop-e2e:8080" \
  --workdir /test \
  "$(grep 'image:' "${PROJECT_DIR}/playwright-tests/docker-compose.playwright.yml" | head -1 | awk '{print $2}')" \
  bash -c "cd /playwright-tests && npx playwright test --config=playwright.config.ts" 2>&1 || true

echo ""
echo "=== Playwright tests complete ==="
