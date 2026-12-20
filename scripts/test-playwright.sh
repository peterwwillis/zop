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
: "${ZOP_E2E_PLAYWRIGHT_WS:=}"
: "${ZOP_E2E_WEB_PORT:=18580}"
: "${ZOP_E2E_LLM_URL:=http://host.docker.internal:11400/v1}"
: "${ZOP_E2E_MODEL:=unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL}"

DOCKER="docker --context ${ZOP_E2E_DOCKER_CONTEXT}"

cleanup() {
  echo "Stopping zop-e2e container..."
  # Teardown only: the container may already be gone, and that is not a result.
  $DOCKER stop zop-e2e 2>/dev/null || true
}
trap cleanup EXIT

echo "=== Building runtime image ==="
# Fail fast if the gitignored vendored trees are absent (fresh clone): both the
# runtime and test stages COPY them.
bash "${SCRIPT_DIR}/lib/check-vendored-trees.sh" "${PROJECT_DIR}" || exit 1

$DOCKER build --target runtime -t zop-e2e "${PROJECT_DIR}"
# Test-runner image: node + @playwright/test + a COPY-fresh snapshot of the
# specs (avoids colima bind-mount staleness for frequently-edited files).
$DOCKER build --target test -t zop-test "${PROJECT_DIR}"

# Locate the Playwright browser server via the network gateway (its port is
# published on the Docker host) instead of a hardcoded container IP.
# A configured ZOP_E2E_PLAYWRIGHT_WS is honored, but if it is unreachable
# (e.g. a stale container IP in .env), fall back to gateway discovery.
if [ -n "${ZOP_E2E_PLAYWRIGHT_WS}" ]; then
  WS_HTTP="$(echo "${ZOP_E2E_PLAYWRIGHT_WS}" | sed 's|^ws|http|')"
  if ! curl -s --max-time 3 "${WS_HTTP%/}/json" >/dev/null 2>&1 && \
     ! curl -s --max-time 3 "${WS_HTTP}" >/dev/null 2>&1; then
    echo "WARNING: Playwright browser server at ${ZOP_E2E_PLAYWRIGHT_WS} unreachable; discovering via network gateway"
    ZOP_E2E_PLAYWRIGHT_WS=""
  fi
fi
if [ -z "${ZOP_E2E_PLAYWRIGHT_WS}" ]; then
  GW=$($DOCKER network inspect "${ZOP_E2E_NETWORK}" --format '{{(index .IPAM.Config 0).Gateway}}')
  # 9222 is the host port docker-compose.test.yml publishes for the browser
  # server (container port 3000). Discovering 3000 hit whatever else listened on
  # host port 3000 instead of the browser server. The URI must use the ws://
  # scheme with the /ws path: an http:// URI makes Playwright fetch that URL and
  # parse the reply as JSON, which fails against the server's plain-text answer.
  ZOP_E2E_PLAYWRIGHT_WS="ws://${GW}:9222/ws"
  echo "Playwright browser server: ${ZOP_E2E_PLAYWRIGHT_WS}"
fi

# The browser runs inside the `playwright` container (the generic local browser
# server, started with ~/bin/playwright-server.sh) and must resolve the web
# UI under test as http://zop-e2e:8080, but that container only sits on the
# zop-test network. Attach it to the e2e network too, or every spec fails with
# net::ERR_NAME_NOT_RESOLVED for zop-e2e.
BROWSER_CONTAINER="${PLAYWRIGHT_CONTAINER_NAME:-playwright}"
if $DOCKER ps --format '{{.Names}}' | grep -qx "${BROWSER_CONTAINER}"; then
  $DOCKER network connect "${ZOP_E2E_NETWORK}" "${BROWSER_CONTAINER}" 2>/dev/null || true
fi

echo "=== Starting zop-e2e ==="
# Seed config volume via stdin so colima's stale-file cache can't serve an
# outdated copy of test-config.toml to the container.
echo "=== Seeding e2e config volume ==="
# Recreate the volume so auth state is pristine and the generated admin
# password is guaranteed to be in THIS container's logs.
# The old container must be removed first or it keeps the volume "in use"
# and the rm silently fails, leaving stale web_users.json behind.
$DOCKER rm -f zop-e2e >/dev/null 2>&1 || true
$DOCKER volume rm zop-e2e-config >/dev/null 2>&1 || true
$DOCKER volume create zop-e2e-config >/dev/null
$DOCKER run --rm -i -v zop-e2e-config:/cfg --entrypoint sh zop-e2e \
  -c 'cat > /cfg/config.toml' < "${PROJECT_DIR}/playwright-tests/test-config.toml"

# Seed the TTS model cache if needed: in-container downloads fail with x509
# under colima even with CA certs installed, so install from a host archive.
if ! $DOCKER run --rm -v zop-e2e-cache:/c --entrypoint sh zop-e2e \
     -c 'test -d /c/tts/vits-piper-en_US-amy-low' 2>/dev/null; then
  ARCHIVE="${ZOP_E2E_TTS_ARCHIVE:-$HOME/.cache/zop-e2e/vits-piper-en_US-amy-low.tar.bz2}"
  if [ -f "${ARCHIVE}" ]; then
    echo "Seeding TTS model from ${ARCHIVE}"
    # decompress host-side: the runtime image ships no bzip2
    bzcat "${ARCHIVE}" | $DOCKER run --rm -i -v zop-e2e-cache:/c --entrypoint sh zop-e2e \
      -c 'mkdir -p /c/tts && tar xf - -C /c/tts'
  else
    # An intentional, announced skip: the suite still runs and reports a real
    # exit code, only the specs that need a TTS model can fail.
    echo "[SKIP] TTS model archive not found at ${ARCHIVE}"
    echo "       fetch it from ${ZOP_TTS_MODEL_URL:-https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models/vits-piper-en_US-amy-low.tar.bz2} and re-run if the TTS specs matter"
  fi
fi
$DOCKER compose -f "${PROJECT_DIR}/playwright-tests/docker-compose.playwright.yml" build
$DOCKER compose -f "${PROJECT_DIR}/playwright-tests/docker-compose.playwright.yml" up -d --force-recreate
# Guard against silent staleness: the runtime binary must contain markers from
# the CURRENT source tree (compose won't rebuild images on its own, and colima
# has served stale inode content before).
if ! $DOCKER run --rm --entrypoint sh "${COMPOSE_PROJECT_NAME:-playwright-tests}-zop-e2e" \
     -c 'grep -aq auth/check /usr/local/bin/zop' 2>/dev/null; then
  echo "WARNING: runtime image appears stale; forcing no-cache rebuild"
  $DOCKER compose -f "${PROJECT_DIR}/playwright-tests/docker-compose.playwright.yml" build --no-cache
  $DOCKER compose -f "${PROJECT_DIR}/playwright-tests/docker-compose.playwright.yml" up -d --force-recreate
fi

echo "=== Waiting for /api/health ==="
for i in $(seq 1 120); do
  if curl -s --max-time 1 "http://localhost:${ZOP_E2E_WEB_PORT}/api/health" >/dev/null 2>&1; then
    echo "Server ready."
    break
  fi
  [ $i -eq 120 ] && { echo "Server failed to start."; exit 1; }
  sleep 1
done

echo "=== Ensuring known test credentials ==="
# C2 removed admin/admin; on first boot zop generates a random password
# (logged once) and forces a change. Provision the known e2e password via
# the API so specs can log in regardless of volume state.
E2E_USER="admin"
E2E_PASS="e2e-test-password!2025"
TMPD="$(mktemp -d .tmp.XXXXXXXXXX)"
JAR="${TMPD}/cookies.txt"
login_ok() {
  curl -s -c "$JAR" -H 'Content-Type: application/json' \
    -d "{\"username\":\"${E2E_USER}\",\"password\":\"$1\"}" \
    "http://localhost:${ZOP_E2E_WEB_PORT}/api/login" | grep -q '"status":"ok"'
}
if ! login_ok "${E2E_PASS}"; then
  GEN="$($DOCKER logs zop-e2e 2>&1 | grep -oP 'generated password: \K\S+' | head -1)"
  if [ -z "${GEN}" ]; then
    echo "Could not obtain the generated admin password from container logs."
    rm -r "${TMPD}"; exit 1
  fi
  login_ok "${GEN}" || { echo "Login with generated password failed."; rm -r "${TMPD}"; exit 1; }
  curl -s -b "$JAR" -H 'Content-Type: application/json' \
    -d "{\"current_password\":\"${GEN}\",\"new_password\":\"${E2E_PASS}\"}" \
    "http://localhost:${ZOP_E2E_WEB_PORT}/api/password"
  echo
  login_ok "${E2E_PASS}" || { echo "Known password provisioning failed."; rm -r "${TMPD}"; exit 1; }
fi
rm -r "${TMPD}"
echo "Test credentials ready."

echo "=== Running Playwright tests ==="
RC=0
$DOCKER run --rm \
  --network "${ZOP_E2E_NETWORK}" \
  -e PLAYWRIGHT_WS_URI="${ZOP_E2E_PLAYWRIGHT_WS}" \
  -e ZOP_WEB_URL="http://zop-e2e:8080" \
  --workdir /playwright-tests \
  zop-test \
  bash -c "npx playwright test --config=playwright.config.ts" 2>&1 || RC=$?

echo ""
echo "=== Playwright tests complete (rc=${RC}) ==="
exit "${RC}"
