#!/usr/bin/env bash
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

# Docker context, shared with the other test scripts (see TESTING.md).
CONTEXT="${ZOP_DOCKER_CONTEXT:-}"
if [ -n "${CONTEXT}" ]; then
  DOCKER=(docker --context "${CONTEXT}")
else
  DOCKER=(docker)
fi

# The browser server is defined by this repository's test compose file, so a
# plain checkout needs no PLAYWRIGHT_DIR. Setting PLAYWRIGHT_DIR still points
# the script at another directory that starts the server itself.
PLAYWRIGHT_DIR="${PLAYWRIGHT_DIR:-${PROJECT_DIR}}"

cd "${PLAYWRIGHT_DIR}"
echo "=== Starting Playwright browser server ==="

# start_from_compose starts the browser server from a compose file. The repo
# file also defines zop-test (a large image build needing /dev/snd), so when the
# file has the browser service, only that service is started.
start_from_compose() {
  local file="$1"

  if "${DOCKER[@]}" compose -f "${file}" config --services | grep -qx 'zop-playwright'; then
    "${DOCKER[@]}" compose -f "${file}" up -d zop-playwright
  else
    "${DOCKER[@]}" compose -f "${file}" up -d
  fi
  "${DOCKER[@]}" compose -f "${file}" ps
}

# `make up` is kept for an external PLAYWRIGHT_DIR whose Makefile starts the
# server. The repo's Makefile has no `up` target, so it is not used here.
if [ -f Makefile ] && grep -qE '^up:' Makefile; then
  make up
  make ps
else
  # docker-compose.test.yml is the compose file this repository ships. The old
  # lookup only knew docker-compose.yml/compose.yml, which do not exist, so a
  # run from a checkout started nothing at all. The other names keep an
  # external PLAYWRIGHT_DIR working.
  COMPOSE_FILE=""
  for candidate in docker-compose.test.yml docker-compose.yml compose.yml; do
    if [ -f "${candidate}" ]; then
      COMPOSE_FILE="${candidate}"
      break
    fi
  done

  if [ -z "${COMPOSE_FILE}" ]; then
    echo "FATAL: no compose file and no 'make up' target in ${PWD}" >&2
    echo "FATAL: set PLAYWRIGHT_DIR to a directory that starts the Playwright browser server" >&2
    exit 1
  fi

  start_from_compose "${COMPOSE_FILE}"

  # docker-compose.test.yml publishes the server's WebSocket path /ws on host
  # port 9222 and names the container zop-playwright, which is what the test
  # scripts look for.
  echo ""
  echo "Browser server WebSocket endpoint: ws://localhost:9222/ws"
  echo "  export PLAYWRIGHT_WS_URI=ws://localhost:9222/ws"
  echo "  export PLAYWRIGHT_CONTAINER_NAME=zop-playwright"
fi
