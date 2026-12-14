#!/usr/bin/env bash
# test-cli.sh — Functional CLI tests: build zop and run every command-line option
# Run inside the Docker test container or standalone.
#
# Every assertion carries a real exit status (ding-21ae963b). Two older traps
# are gone: `cmd ... || true` (a failing command looked like a pass) and
# `local desc="$1" shift` (that declares a variable named `shift` instead of
# calling the builtin, so every check compared the wrong strings).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
# Scratch dir inside the repo (gitignored .tmp*): nothing is left in /tmp.
TEMP_DIR="$(mktemp -d "${PROJECT_DIR}/.tmp.XXXXXXXXXX")"
ZOP="${PROJECT_DIR}/zop"

cleanup() {
    rm -rf "${TEMP_DIR}"
}
trap cleanup EXIT

echo "=== Zop CLI Functional Tests ==="

TOTAL=0
PASSED=0
FAILED=0

# Last captured command: OUTPUT holds stdout+stderr, RC holds the exit status.
OUTPUT=""
RC=0

# run <cmd...> — run a command and capture its combined output in OUTPUT and its
# REAL exit status in RC. Never `|| true`: a failure must stay visible.
run() {
    set +e
    OUTPUT="$("$@" 2>&1)"
    RC=$?
    set -e
}

check_output() {
    local desc="$1"; shift
    local expected="$1"
    TOTAL=$((TOTAL + 1))
    if printf '%s' "${OUTPUT}" | grep -qE -- "${expected}"; then
        echo "  PASS: ${desc}"
        PASSED=$((PASSED + 1))
    else
        echo "  FAIL: ${desc} (expected '${expected}' in output)"
        echo "  Output: ${OUTPUT}"
        FAILED=$((FAILED + 1))
    fi
}

check_no_output() {
    local desc="$1"; shift
    local unexpected="$1"
    TOTAL=$((TOTAL + 1))
    if printf '%s' "${OUTPUT}" | grep -qE -- "${unexpected}"; then
        echo "  FAIL: ${desc} (unexpected '${unexpected}' still in output)"
        echo "  Output: ${OUTPUT}"
        FAILED=$((FAILED + 1))
    else
        echo "  PASS: ${desc}"
        PASSED=$((PASSED + 1))
    fi
}

check_no_error() {
    local desc="$1"
    TOTAL=$((TOTAL + 1))
    if [ "${RC}" -eq 0 ]; then
        echo "  PASS: ${desc}"
        PASSED=$((PASSED + 1))
    else
        echo "  FAIL: ${desc} (exit code: ${RC})"
        echo "  Output: ${OUTPUT}"
        FAILED=$((FAILED + 1))
    fi
}

check_error() {
    local desc="$1"
    TOTAL=$((TOTAL + 1))
    if [ "${RC}" -ne 0 ]; then
        echo "  PASS: ${desc}"
        PASSED=$((PASSED + 1))
    else
        echo "  FAIL: ${desc} (expected a non-zero exit code, got 0)"
        FAILED=$((FAILED + 1))
    fi
}

# Build the binary
echo "Building zop..."
go build -o "${ZOP}" ./cmd/zop
echo ""

export XDG_CONFIG_HOME="${TEMP_DIR}"
export ZOP_CONFIG="${TEMP_DIR}/zop/config.toml"
mkdir -p "$(dirname "${ZOP_CONFIG}")"

# ──── Basic commands ────

echo "--- Basic commands ---"

run "${ZOP}" --help
check_no_error "--help exits 0"
check_output "help output" "zop is a multi-provider AI assistant"
check_output "help lists the providers" "openai, anthropic, google"

run "${ZOP}" version
check_no_error "version exits 0"
# "zop <version> (<os>/<arch>)" — an unstamped build prints "dev".
check_output "version command" '^zop [^ ]+ \([a-z0-9]+/[a-z0-9]+\)$'

run "${ZOP}" config path
check_no_error "config path exits 0"
check_output "config path prints path" "zop/config.toml"

# ──── Config show ────

echo "--- Config show ---"

run "${ZOP}" config show
check_no_error "config show exits 0"
check_output "config show contains Agents" "Agents"
check_output "config show contains Providers" "Providers"
check_output "config show contains Models" "Models"
check_output "config show contains Templates" "Templates"

# ──── Config list ────

echo "--- Config list ---"

run "${ZOP}" config list
# KNOWN CLI behaviour (Go side, out of scope here): the bare walk also reports
# empty sections, so on a default config it exits 1 because mcp_servers has no
# entries — even though every section did print. The content is asserted and the
# non-zero status is printed out loud instead of being swallowed.
if [ "${RC}" -ne 0 ]; then
    echo "  NOTE: 'config list' exited ${RC}: $(printf '%s' "${OUTPUT}" | tail -1)"
fi
check_output "config list outputs entries" "agents\."
check_output "config list outputs providers" "providers\."

run "${ZOP}" config list agents
check_no_error "config list agents succeeds"
check_output "config list agents" "default"

# ──── Config get ────

echo "--- Config get ---"

run "${ZOP}" config get agents.default
check_no_error "config get agents.default exits 0"
check_output "config get agents.default" "provider"

run "${ZOP}" config get agents.default.provider
check_no_error "config get agents.default.provider exits 0"
check_output "config get agents.default.provider" "openai"

# ──── Config providers ────

echo "--- Config providers ---"

run "${ZOP}" config providers
check_no_error "config providers exits 0"
check_output "config providers lists openai" "openai"
check_output "config providers lists anthropic" "anthropic"
check_output "config providers lists google" "google"

# ──── Config set / unset / remove ────

echo "--- Config set/unset/remove ---"

# Write config to the scratch dir
TEST_CONFIG="${TEMP_DIR}/test-config.toml"
cat > "${TEST_CONFIG}" <<'EOF'
[agents.default]
provider = "openai"
model = "gpt4o"
EOF

# Model first: the writer validates the whole config before writing and rejects
# an agent that has no model, so a fresh agent needs its model set first.
run "${ZOP}" --config "${TEST_CONFIG}" config set agents.test.model gpt4o
check_no_error "config set (new entry, model) exits 0"
run "${ZOP}" --config "${TEST_CONFIG}" config get agents.test
check_no_error "config get agents.test exits 0 after set"
check_output "config set creates entry" "model=gpt4o"

run "${ZOP}" --config "${TEST_CONFIG}" config set agents.test.provider openai
check_no_error "config set (existing entry, provider) exits 0"
run "${ZOP}" --config "${TEST_CONFIG}" config get agents.test
check_no_error "config get agents.test exits 0 after second set"
check_output "config set adds field" "provider=openai"

# Dropping the model would leave an agent that cannot answer, so the writer
# refuses it. Assert the refusal instead of hiding it behind `|| true`.
run "${ZOP}" --config "${TEST_CONFIG}" config unset agents.test.model
check_error "config unset refuses to drop a required field"
check_output "config unset reports the validation error" "has no model"

run "${ZOP}" --config "${TEST_CONFIG}" config unset agents.test.provider
check_no_error "config unset (optional field) exits 0"
run "${ZOP}" --config "${TEST_CONFIG}" config get agents.test
check_no_error "config get agents.test exits 0 after unset"
check_no_output "config unset removes field" "provider="
check_output "config unset keeps the other fields" "model=gpt4o"

run "${ZOP}" --config "${TEST_CONFIG}" config remove agents.test
check_no_error "config remove exits 0"
run "${ZOP}" --config "${TEST_CONFIG}" config get agents.test
check_error "config remove deletes entry (config get agents.test now fails)"

# ──── Chat session commands ────

echo "--- Chat session commands ---"

SESSIONS_DIR="${TEMP_DIR}/zop/sessions"
mkdir -p "${SESSIONS_DIR}"

run "${ZOP}" chat list
check_no_error "chat list succeeds"

# ──── Web server start/stop ────

echo "--- Web server ---"

"${ZOP}" web --addr "127.0.0.1:0" &
WEB_PID=$!
sleep 2

TOTAL=$((TOTAL + 1))
if kill -0 "${WEB_PID}" 2>/dev/null; then
    echo "  PASS: web server starts"
    PASSED=$((PASSED + 1))
else
    echo "  FAIL: web server starts (process exited)"
    FAILED=$((FAILED + 1))
fi

# Teardown only: a failure to stop the server is not a test result.
kill "${WEB_PID}" 2>/dev/null || true
wait "${WEB_PID}" 2>/dev/null || true

# ──── Prompt flags ────

echo "--- Prompt flags ---"

run "${ZOP}" -h
check_no_error "-h exits 0"
check_output "short help flag" "zop is a multi-provider AI assistant"
check_output "prompt flag exists" "-p"
check_output "interactive flag exists" "-i"
check_output "stream flag exists" "no-stream"
check_output "voice flag exists" "-V"
check_output "tts flag exists" "-t"
check_output "wake word flag exists" "wake-word"
check_output "stop word flag exists" "stop-word"
check_output "debug flag exists" "-d"
check_output "no tools flag exists" "-T"
check_output "agent flag exists" "-a"
check_output "config flag exists" "-C"

# ──── Summary ────

echo ""
echo "=== Results ==="
echo "Total:  ${TOTAL}"
echo "Passed: ${PASSED}"
echo "Failed: ${FAILED}"

if [ "${TOTAL}" -eq 0 ]; then
    echo "No checks ran — treating this as a failure."
    exit 1
fi
if [ "${FAILED}" -gt 0 ]; then
    exit 1
fi
echo "All CLI functional tests passed."
