#!/usr/bin/env bash
# render-config.sh — write a copy of playwright-tests/test-config.toml whose
# provider base_url points at the mock LLM endpoint.
#
# The checked-in test-config.toml stays untouched: it keeps pointing at the
# real llama-swap on host.docker.internal:11400, which is what the local
# full-stack passes use. Only the run that has a mock LLM renders a config.
#
# Usage:
#   render-config.sh <output-path>
#
# Environment:
#   MOCK_LLM_URL  provider base_url to write
#                 (default http://127.0.0.1:18080/v1)
#
# The provider section is [providers.llamaswap] — the one agents.default
# references, and the name the web-fixes spec expects to see in Settings.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TEST_CONFIG="$(cd "${SCRIPT_DIR}/.." && pwd)/test-config.toml"

MOCK_LLM_URL="${MOCK_LLM_URL:-http://127.0.0.1:18080/v1}"
TARGET="${1:?usage: render-config.sh <output-path>}"

if [ ! -f "${TEST_CONFIG}" ]; then
  echo "FATAL: test config not found at ${TEST_CONFIG}" >&2
  exit 1
fi

# rewrite_base_url replaces the base_url line inside [providers.llamaswap]
# only, so a config with more providers keeps their endpoints.
rewrite_base_url() {
  awk -v url="${MOCK_LLM_URL}" '
    /^\[/ { in_provider = ($0 == "[providers.llamaswap]") }
    in_provider && /^[[:space:]]*base_url[[:space:]]*=/ {
      print "base_url = \"" url "\""
      replaced++
      next
    }
    { print }
    END {
      if (replaced != 1) {
        printf "FATAL: expected exactly one base_url in [providers.llamaswap], rewrote %d\n", replaced > "/dev/stderr"
        exit 1
      }
    }
  ' "${TEST_CONFIG}"
}

mkdir -p "$(dirname "${TARGET}")"
rewrite_base_url > "${TARGET}"

echo "Rendered $(basename "${TARGET}") with provider base_url ${MOCK_LLM_URL}"
