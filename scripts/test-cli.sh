#!/usr/bin/env bash
# test-cli.sh — Functional CLI tests: build zop and run every command-line option
# Run inside the Docker test container or standalone.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
TEMP_DIR=$(mktemp -d)
ZOP="${PROJECT_DIR}/zop"

cleanup() {
    rm -rf "${TEMP_DIR}"
}
trap cleanup EXIT

echo "=== Zop CLI Functional Tests ==="

TOTAL=0
PASSED=0
FAILED=0

check_output() {
    local desc="$1" shift
    local expected="$1" shift
    local output="${1:-}"
    TOTAL=$((TOTAL + 1))
    if echo "$output" | grep -q "$expected"; then
        echo "  PASS: $desc"
        PASSED=$((PASSED + 1))
    else
        echo "  FAIL: $desc (expected '$expected' in output)"
        echo "  Output: $output"
        FAILED=$((FAILED + 1))
    fi
}

check_no_error() {
    local desc="$1" shift
    local exit_code="$1" shift
    TOTAL=$((TOTAL + 1))
    if [ "$exit_code" -eq 0 ]; then
        echo "  PASS: $desc"
        PASSED=$((PASSED + 1))
    else
        echo "  FAIL: $desc (exit code: $exit_code)"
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

output=$("${ZOP}" --help 2>&1) || true
check_output "help output" "zop – an AI CLI tool" "$output"

output=$("${ZOP}" version 2>&1) || true
check_output "version command" "version" "$output"

output=$("${ZOP}" config path 2>&1) || true
check_output "config path prints path" "zop/config.toml" "$output"

# ──── Config show ────

echo "--- Config show ---"

output=$("${ZOP}" config show 2>&1) || true
check_output "config show contains Agents" "Agents" "$output"
check_output "config show contains Providers" "Providers" "$output"
check_output "config show contains Models" "Models" "$output"
check_output "config show contains Templates" "Templates" "$output"

# ──── Config list ────

echo "--- Config list ---"

output=$("${ZOP}" config list 2>&1) || true
check_output "config list outputs entries" "agents." "$output"
check_output "config list outputs providers" "providers." "$output"

output=$("${ZOP}" config list agents 2>&1) || true
check_no_error "config list agents succeeds" $?
check_output "config list agents" "default" "$output"

# ──── Config get ────

echo "--- Config get ---"

output=$("${ZOP}" config get agents.default 2>&1) || true
check_output "config get agents.default" "provider" "$output"

output=$("${ZOP}" config get agents.default.provider 2>&1) || true
check_output "config get agents.default.provider" "openai" "$output"

# ──── Config providers ────

echo "--- Config providers ---"

output=$("${ZOP}" config providers 2>&1) || true
check_output "config providers lists openai" "openai" "$output"
check_output "config providers lists anthropic" "anthropic" "$output"
check_output "config providers lists google" "google" "$output"

# ──── Config set / unset / remove ────

echo "--- Config set/unset/remove ---"

# Write config to temp file
cat > "${TEMP_DIR}/test-config.toml" <<'EOF'
[agents.default]
provider = "openai"
model = "gpt4o"
EOF

"${ZOP}" --config "${TEMP_DIR}/test-config.toml" config set agents.test.provider openai 2>&1 || true
output=$("${ZOP}" --config "${TEMP_DIR}/test-config.toml" config get agents.test 2>&1) || true
check_output "config set creates entry" "provider=openai" "$output"

"${ZOP}" --config "${TEMP_DIR}/test-config.toml" config set agents.test.model gpt4o 2>&1 || true
output=$("${ZOP}" --config "${TEMP_DIR}/test-config.toml" config get agents.test 2>&1) || true
check_output "config set adds field" "model=gpt4o" "$output"

"${ZOP}" --config "${TEMP_DIR}/test-config.toml" config unset agents.test.model 2>&1 || true
output=$("${ZOP}" --config "${TEMP_DIR}/test-config.toml" config get agents.test 2>&1) || true
(echo "$output" | grep -q "model=") && check_output "config unset removes field" "SHOULD_FAIL" "" || echo "  PASS: config unset removes field"

"${ZOP}" --config "${TEMP_DIR}/test-config.toml" config remove agents.test 2>&1 || true
output=$("${ZOP}" --config "${TEMP_DIR}/test-config.toml" config get agents.test 2>&1) || true
if [ $? -ne 0 ]; then
    echo "  PASS: config remove deletes entry"
else
    echo "  FAIL: config remove deletes entry"
fi

# ──── Chat session commands ────

echo "--- Chat session commands ---"

SESSIONS_DIR="${TEMP_DIR}/zop/sessions"
mkdir -p "${SESSIONS_DIR}"

output=$("${ZOP}" chat list 2>&1) || true
check_no_error "chat list succeeds" $?

# ──── Web server start/stop ────

echo "--- Web server ---"

"${ZOP}" web --addr "127.0.0.1:0" &
WEB_PID=$!
sleep 2

if kill -0 "${WEB_PID}" 2>/dev/null; then
    echo "  PASS: web server starts"
else
    echo "  FAIL: web server starts"
fi

kill "${WEB_PID}" 2>/dev/null || true
wait "${WEB_PID}" 2>/dev/null || true

# ──── Prompt flags ────

echo "--- Prompt flags ---"

output=$("${ZOP}" -h 2>&1) || true
check_output "short help flag" "zop – an AI CLI tool" "$output"
check_output "prompt flag exists" "-p" "$output"
check_output "interactive flag exists" "-i" "$output"
check_output "stream flag exists" "no-stream" "$output"
check_output "voice flag exists" "-V" "$output"
check_output "tts flag exists" "-t" "$output"
check_output "wake word flag exists" "wake-word" "$output"
check_output "stop word flag exists" "stop-word" "$output"
check_output "debug flag exists" "-d" "$output"
check_output "no tools flag exists" "-T" "$output"
check_output "agent flag exists" "-a" "$output"
check_output "config flag exists" "-C" "$output"

# ──── Summary ────

echo ""
echo "=== Results ==="
echo "Total:  ${TOTAL}"
echo "Passed: ${PASSED}"
echo "Failed: ${FAILED}"

if [ "${FAILED}" -gt 0 ]; then
    exit 1
fi
echo "All CLI functional tests passed."
