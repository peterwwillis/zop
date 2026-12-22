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

# check_exit_code <desc> <expected> — assert the exact exit status.
# Usage mistakes are 2 and failed runs are 1 (ding-6611b6ff), so the two cases
# must not be collapsed into "non-zero".
check_exit_code() {
    local desc="$1"; shift
    local want="$1"
    TOTAL=$((TOTAL + 1))
    if [ "${RC}" -eq "${want}" ]; then
        echo "  PASS: ${desc}"
        PASSED=$((PASSED + 1))
    else
        echo "  FAIL: ${desc} (expected exit ${want}, got ${RC})"
        echo "  Output: ${OUTPUT}"
        FAILED=$((FAILED + 1))
    fi
}

# check_path <desc> <path> <present|absent>
check_path() {
    local desc="$1"; shift
    local path="$1"; shift
    local want="$1"
    local exists=absent
    [ -e "${path}" ] && exists=present
    TOTAL=$((TOTAL + 1))
    if [ "${exists}" = "${want}" ]; then
        echo "  PASS: ${desc}"
        PASSED=$((PASSED + 1))
    else
        echo "  FAIL: ${desc} (expected ${want}, ${path} is ${exists})"
        FAILED=$((FAILED + 1))
    fi
}

# Build the binary
echo "Building zop..."
go build -o "${ZOP}" ./cmd/zop
echo ""

# Config and chat sessions both live under the scratch dir: nothing is
# written to the real ~/.config or ~/.cache.
export XDG_CONFIG_HOME="${TEMP_DIR}"
export XDG_CACHE_HOME="${TEMP_DIR}/cache"
mkdir -p "${TEMP_DIR}/zop" "${XDG_CACHE_HOME}"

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
# A default config has empty sections (mcp_servers, tool_policy): they printed
# nothing and used to abort the walk with exit 1 (ding-6b377f1a).
check_no_error "config list exits 0 on a default config"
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

# ──── Config set on a minimal config (max_tokens) ────

echo "--- Config set: defaults are carried over ---"

# A config file that only restates [agents.default] leaves every built-in
# provider/model to the embedded defaults. Setting one field of such a model
# used to write a model with an empty model_id and be refused.
MINIMAL_CONFIG="${TEMP_DIR}/minimal-config.toml"
cat > "${MINIMAL_CONFIG}" <<'EOF'
[agents.default]
provider = "openai"
model = "gpt4o"
EOF

run "${ZOP}" --config "${MINIMAL_CONFIG}" config set models.gpt4o.max_tokens 2048
check_no_error "config set max_tokens works on a default model"
run "${ZOP}" --config "${MINIMAL_CONFIG}" config get models.gpt4o
check_no_error "config get models.gpt4o exits 0 after the set"
check_output "model_id is seeded from the defaults" "model_id=gpt-4o"
check_output "max_tokens is stored" "max_tokens=2048"

run "${ZOP}" --config "${MINIMAL_CONFIG}" config set models.brandnew.max_tokens 1024
check_exit_code "config set of an unknown model is refused (usage: required field first)" 1
check_output "refusal names the missing field" "has empty model_id"
check_output "refusal explains the required-field rule" "required field first"

run "${ZOP}" config set --help
check_no_error "config set --help exits 0"
check_output "config set help states the required fields" "Required fields"
check_output "config set help names models.model_id" "models.model_id"
run "${ZOP}" config unset --help
check_no_error "config unset --help exits 0"
check_output "config unset help says a required field is refused" "is refused"

# ──── Chat session commands ────

echo "--- Chat session commands ---"

SESSIONS_DIR="${TEMP_DIR}/zop/sessions"
mkdir -p "${SESSIONS_DIR}"

run "${ZOP}" chat list
check_no_error "chat list succeeds"

run "${ZOP}" chat show nonexistent-session
check_exit_code "chat show of a missing session exits 1" 1
check_output "chat show reports the missing session" "does not exist"

# A confirmation that read nothing must not look like a successful delete.
run "${ZOP}" chat delete nonexistent-session < /dev/null
check_exit_code "chat delete with an empty stdin exits 1" 1
check_output "chat delete explains the empty stdin" "nothing was read from stdin"
check_output "chat delete points at --force" "--force"

run "${ZOP}" chat delete nonexistent-session --force
check_exit_code "chat delete --force of a missing session exits 1" 1

# ──── Exit codes ────

echo "--- Exit codes ---"

# Usage mistakes (2) must be distinguishable from failed runs (1).
run "${ZOP}" config get
check_exit_code "config get without arguments exits 2" 2
run "${ZOP}" --definitely-not-a-flag
check_exit_code "an unknown flag exits 2" 2

# A provider pointing at a closed port: these runs never leave the machine.
DEAD_CONFIG="${TEMP_DIR}/dead-provider.toml"
cat > "${DEAD_CONFIG}" <<'EOF'
[agents.default]
provider = "local"
model = "test-model"

[providers.local]
engine = "openai"
base_url = "http://127.0.0.1:9/v1"

[models.test-model]
model_id = "test-model"
EOF

run "${ZOP}" --config "${DEAD_CONFIG}" --prompt ""
check_exit_code "--prompt without a value exits 2" 2
run "${ZOP}" config get agents.nope
check_exit_code "config get of a missing entry exits 1" 1
run "${ZOP}" --config /nonexistent-dir/config.toml config show
check_exit_code "an unreadable config exits 1" 1

# ──── Prompts, terminals, interactive mode ────

echo "--- Prompts and terminals ---"

# An empty pipe is a call without a prompt: a usage error, not a provider one.
set +e
printf '' | "${ZOP}" --config "${DEAD_CONFIG}" >"${TEMP_DIR}/empty-pipe.out" 2>&1
RC=$?
set -e
OUTPUT="$(cat "${TEMP_DIR}/empty-pipe.out")"
check_exit_code "an empty piped stdin exits 2" 2
check_output "an empty piped stdin asks for a prompt" "no prompt provided"

# Interactive mode ends cleanly at end of input (Ctrl-D): it used to report a
# read error and exit 1.
run "${ZOP}" --config "${DEAD_CONFIG}" --interactive < /dev/null
check_exit_code "interactive mode exits 0 at end of input" 0

# Bare `zop` on a terminal must show the help instead of blocking on stdin.
if command -v script >/dev/null 2>&1; then
    set +e
    OUTPUT="$(timeout 15 script -qec "${ZOP} --config ${DEAD_CONFIG}" /dev/null </dev/null 2>&1)"
    RC=$?
    set -e
    check_exit_code "bare zop on a terminal exits 0" 0
    check_output "bare zop on a terminal prints the help" "multi-provider AI assistant"
else
    echo "  SKIP: bare zop on a terminal (no 'script' utility)"
fi

# ──── MCP clients ────

echo "--- MCP clients ---"

# A config with tools enabled and one MCP server whose command records that it
# was started. The provider is unreachable on purpose: the run fails after the
# interesting part, and the marker file says whether the server was spawned.
MCP_MARKER="${TEMP_DIR}/mcp.marker"
MCP_CONFIG="${TEMP_DIR}/mcp-config.toml"
cat > "${MCP_CONFIG}" <<EOF
[agents.default]
provider = "local"
model = "test-model"

[providers.local]
engine = "openai"
base_url = "http://127.0.0.1:9/v1"

[models.test-model]
model_id = "test-model"

[tool_policy]
allow_list = [{ tool = "run_command", exact = ["ls"] }]

[mcp_servers.marker]
command = "/bin/sh"
args = ["-c", "echo started >> ${MCP_MARKER}"]
EOF

run "${ZOP}" --config "${MCP_CONFIG}" --no-tools --no-stream -p hello
check_path "--no-tools spawns no MCP server" "${MCP_MARKER}" absent
check_no_output "--no-tools reports no MCP server" "mcp server"

run "${ZOP}" --config "${MCP_CONFIG}" --no-stream -p hello
check_path "tools enabled start the MCP server" "${MCP_MARKER}" present
check_output "an unreachable MCP server warns without --verbose" 'mcp server "marker" unavailable'
rm -f "${MCP_MARKER}"

run "${ZOP}" --config "${MCP_CONFIG}" --no-tools -v --no-stream -p hello
check_no_output "--no-tools -v mentions no MCP connection" "mcp server"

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
