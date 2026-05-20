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

cd "${PLAYWRIGHT_DIR}"
echo "=== Starting Playwright browser server ==="
if [ -f Makefile ] ; then
    make up
    make ps
elif [ -f docker-compose.yml ] || [ -f compose.yml ] ; then
    docker compose up -d
fi
