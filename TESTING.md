# Zop Testing Plan

This document defines how all features of `zop` are tested. Every feature listed in [DESIGN.md](DESIGN.md) must have corresponding tests.

## Philosophy

1. **All features must have tests.** No exceptions.
2. **Tests run exclusively in Docker.** The host filesystem is never touched by tests.
3. **Fast unit tests first, then integration, then E2E.** Simpler bugs are caught quicker.
4. **Mock backends for speed, real LLM backends for validation.**
5. **Deterministic tests.** No flakiness.
6. **Audio hardware is optional.** Voice tests detect missing hardware and skip gracefully.

---

## Test Architecture

### Single Multi-Stage Dockerfile

The project uses **one** multi-stage `Dockerfile` that:

1. **Compiles C++ libraries** (`whisper.cpp`, `sherpa-onnx`) in early stages
2. **Builds the `zop` binary** in a build stage (copies compiled libraries)
3. **Runs all tests** in a test stage (copies compiled libraries + binary + source)

This means:
- Libraries are compiled **once** per image build, not per test run
- The same compiled artifacts are reused for build and test stages
- CI/CD can cache the library-compilation layers

### Audio Hardware in Docker

For voice I/O tests, the test container is started with:

```bash
docker run --device /dev/snd --group-add audio ...
```

Tests detect missing hardware via:
- Checking `/dev/snd/controlC0` existence
- Catching `malgo` initialization errors
- Calling `t.Skip()` with a descriptive message

In CI environments without audio hardware, voice tests are skipped automatically.

---

## Test Execution Order

Tests are organized into **three passes**, run sequentially:

| Pass | Name | Duration | What Runs |
|------|------|----------|-----------|
| 1 | **Unit Tests** | ~30–60 sec | All Go `*_test.go` with mock providers. No network. No Docker services. |
| 2 | **Integration Tests** | ~2–5 min | Tests against real LLM backend (if `ZOP_TEST_LLM_URL` is set). |
| 3 | **E2E Tests** | ~1–2 min | Playwright browser tests against running Web UI. |

Run all three passes with:

```bash
make test-docker
```

Run individual passes with:

```bash
make test-docker-unit        # Pass 1 only
make test-docker-integration # Pass 2 only
make test-docker-e2e         # Pass 3 only
```

---

## Pass 1: Unit Tests (Fast)

Every internal package must have comprehensive unit tests. Unit tests use **mock HTTP servers** to simulate AI provider APIs. No real network calls are made.

### Test Coverage Requirements

| Package | Target Coverage | Test Strategy |
|---------|-----------------|---------------|
| `internal/provider` | 100% | Mock HTTP server for OpenAI, Anthropic, Google providers. Test streaming, tool calls, model listing, error handling. |
| `internal/cli` | 80%+ | Build binary, run every flag/subcommand combination. Capture stdout/stderr. Test config CRUD. Test chat session commands. |
| `internal/config` | 90%+ | Test TOML parsing, default config generation, template resolution, agent/provider/model lookups. |
| `internal/chat` | 90%+ | Test session save/load, metadata, auto-session naming, deletion, history preservation. |
| `internal/app` | 80%+ | Test controller initialization, agent switching, provider switching, tool execution flow, message combining. |
| `internal/tool` | 90%+ | Test registry, `run_command` execution, policy checker (allow/deny lists, tags, regex). |
| `internal/mcp` | 80%+ | Test MCP client creation (stdio + SSE). Test with a mock stdio MCP server. |
| `internal/webui` | 90%+ | Test all API endpoints with `httptest`. Test auth, chat, sessions, folders, settings, config save. |
| `internal/whisper` | 70% | Test audio helpers. Add integration test with synthesized WAV data. Skip if no audio hardware. |
| `internal/tts` | 70% | Test text sanitization, chunking. Add integration test with synthesized audio. Skip if no audio hardware. |
| `internal/mobileui` | 60% | Test Fyne UI widgets (debounce entry). Screenshot test with `fyne` build tag. |

### Mock Provider Server

A reusable mock HTTP server simulates:
- **OpenAI** `/v1/chat/completions` (streaming and non-streaming)
- **Anthropic** `/v1/messages`
- **Google** `/v1beta/models/...:generateContent`
- **Ollama** `/api/chat`, `/api/tags`

The mock server is defined in `internal/provider/mock_test.go` and used by provider tests and controller tests.

### Running Unit Tests

```bash
# On host (not recommended — may touch host filesystem)
go test ./...

# In Docker (recommended)
make test-docker-unit
```

---

## Pass 2: Integration Tests (Real LLM Backend)

Integration tests validate that `zop` works with **real** AI providers. They require a running LLM endpoint.

### Test LLM Endpoint

```
URL:     http://localhost:11400/v1
Models:  unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL
         library_qwen2.5_1.5b
```

The test suite checks for the `ZOP_TEST_LLM_URL` environment variable. If it is **not set**, Pass 2 prints a skip message and exits cleanly.

### Integration Test Scenarios

1. **Provider connection** — Each provider (OpenAI-compatible, Anthropic, Google) sends a real prompt and verifies response structure.
2. **Tool calling** — Test `run_command` tool with a real model that supports function calling.
3. **Streaming** — Verify SSE-style streaming works end-to-end.
4. **Model listing** — Test `/api/models` and provider model discovery.
5. **Session persistence** — Create a session, send messages, resume it.
6. **Config roundtrip** — Save config via web API, reload, verify values.

### Running Integration Tests

```bash
# Set the endpoint URL
export ZOP_TEST_LLM_URL="http://localhost:11400/v1"
export ZOP_TEST_MODEL="unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL"

make test-docker-integration
```

---

## Pass 3: E2E Web UI Tests (Playwright)

End-to-end tests verify the **web UI** through a real browser using Playwright.

### Architecture

```
┌─────────────────────────────────────────┐
│  Playwright Container                   │
│  mcr.microsoft.com/playwright:v1.58.2   │
│  (user-managed, remote WebSocket)       │
└────────────┬────────────────────────────┘
             │ remote WebSocket connection
             ▼
┌─────────────────────────────────────────┐
│  zop Test Container                     │
│  - zop web UI server running            │
│  - Playwright test runner connects      │
│    via remote WS to browser             │
└─────────────────────────────────────────┘
```

### Playwright Container Setup

The user provides a running Playwright container with an exposed WebSocket endpoint:

```bash
docker run -d --name zop-playwright \
  -p 9222:9222 \
  mcr.microsoft.com/playwright:v1.58.2-noble \
  npx playwright launch-server chromium --port=9222 --ws-path=/ws
```

The test runner prompts for the WebSocket URI if it is not set:

```bash
export PLAYWRIGHT_WS_URI="ws://localhost:9222/ws"
```

### Playwright Test Scenarios

| Test | Description |
|------|-------------|
| `login.spec.ts` | Login with default credentials (`admin`/`admin`). Verify redirect to chat. |
| `chat.spec.ts` | Send a message, verify SSE streaming response appears in the chat area. |
| `sessions.spec.ts` | Create, rename, move, and delete sessions via the sidebar. |
| `folders.spec.ts` | Create and delete folders. Move sessions between folders. |
| `settings.spec.ts` | Open settings modal, edit config fields, save, verify persistence. |
| `agent-switch.spec.ts` | Switch agents from dropdown, verify provider/model update. |
| `theme.spec.ts` | Toggle dark/light mode, verify CSS variables change. |
| `responsive.spec.ts` | Resize viewport to mobile, verify sidebar collapses. |
| `log-viewer.spec.ts` | Open log viewer modal, verify log output appears. |
| `tts.spec.ts` | Click TTS button, verify speech synthesis is triggered (browser API). |

### Running E2E Tests

```bash
# Start Playwright container first
docker run -d --name zop-playwright \
  -p 9222:9222 \
  mcr.microsoft.com/playwright:v1.58.2-noble \
  npx playwright launch-server chromium --port=9222 --ws-path=/ws

# Set the WebSocket URI
export PLAYWRIGHT_WS_URI="ws://localhost:9222/ws"

# Run E2E tests
make test-docker-e2e
```

If the Playwright container is not running, the test script prints:

```
ERROR: Playwright container not found.
Please start it with:
  docker run -d --name zop-playwright -p 9222:9222 \
    mcr.microsoft.com/playwright:v1.58.2-noble \
    npx playwright launch-server chromium --port=9222 --ws-path=/ws
Then set PLAYWRIGHT_WS_URI=ws://localhost:9222/ws
```

---

## CLI Functional Tests

The built `zop` binary is executed with every command-line option to verify behavior:

| Command | Verification |
|---------|-------------|
| `zop --help` | Output contains expected flags and subcommands |
| `zop config show` | Output contains config sections |
| `zop config get agents.default` | Returns correct provider/model |
| `zop config set agents.test.model gpt4o` | Config file is updated |
| `zop config unset agents.test.model` | Key is removed from config |
| `zop config path` | Prints valid path |
| `zop chat list` | Lists created sessions |
| `zop chat show <session>` | Shows session messages |
| `zop chat delete <session>` | Session is removed |
| `zop version` | Version string is printed |
| `zop web --addr :0` | Server starts and responds to `/api/health` |
| `zop -p "hello"` (with mock provider) | Returns mock response |
| `zop -i` | Interactive mode starts (tested with piped stdin) |
| `zop --resume <session>` | Resumes session with metadata restored |

These tests run inside the Docker container against a temporary config directory.

---

## Makefile Targets

| Target | Description |
|--------|-------------|
| `make test-docker` | Run all three test passes in Docker |
| `make test-docker-unit` | Run Pass 1 (unit tests) |
| `make test-docker-integration` | Run Pass 2 (integration tests) |
| `make test-docker-e2e` | Run Pass 3 (Playwright E2E tests) |
| `make test-image-build` | Build the Docker test image |
| `make test` | Run Go tests on host (legacy; uses `go test ./...`) |

---

## Test Data and Fixtures

### Temporary Data in Docker

All test data (configs, sessions, audio files) is created inside the Docker container in temporary directories:

- Configs: `/tmp/zop-test/configs/`
- Sessions: `/tmp/zop-test/sessions/`
- Audio: `/tmp/zop-test/audio/`

These directories are destroyed when the container exits. No host files are modified.

### Synthesized Test Data

Where possible, test data is generated at runtime:

- **WAV files for whisper tests:** A simple sine wave is generated in Go (no checked-in binaries)
- **Complex TOML configs:** Built programmatically in tests
- **Chat sessions:** Created via the `chat.Manager` API in tests

### Checked-In Fixtures (Minimal)

Only complex static data that is hard to generate is checked into `testdata/`:

- `testdata/templates/` — Example template configs for parser tests
- `testdata/audio/silence.wav` — A minimal valid WAV file for format validation

---

## Continuous Integration

### CI Pipeline

```yaml
# Example GitHub Actions workflow
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Build test image
        run: make test-image-build
      - name: Run unit tests
        run: make test-docker-unit
      - name: Start test LLM (if available)
        run: docker run -d --name llm -p 11400:11400 my-llm-image
      - name: Run integration tests
        run: make test-docker-integration
        env:
          ZOP_TEST_LLM_URL: http://host.docker.internal:11400/v1
      - name: Start Playwright container
        run: docker run -d --name playwright -p 9222:9222 mcr.microsoft.com/playwright:v1.58.2-noble npx playwright launch-server chromium --port=9222 --ws-path=/ws
      - name: Run E2E tests
        run: make test-docker-e2e
        env:
          PLAYWRIGHT_WS_URI: ws://host.docker.internal:9222/ws
```

### Caching

- The Docker build caches the `whisper.cpp` and `sherpa-onnx` compilation layers
- Go module downloads are cached via `go mod download` in the Dockerfile
- In CI, use `docker/build-push-action` with `cache-from`/`cache-to`

---

## Adding New Tests

When adding a new feature:

1. **Write unit tests first** in the same package as the feature.
2. **Add mock tests** if the feature calls external APIs.
3. **Add integration tests** if the feature interacts with real backends.
4. **Add E2E tests** if the feature has a web UI component.
5. **Run `make test-docker`** to verify everything passes.
6. **Update this document** if the test architecture changes.

---

## Test Failure Debugging

### Viewing Test Logs

```bash
# Run tests with verbose output
make test-docker-unit TEST_ARGS="-v"

# Run a specific test
make test-docker-unit TEST_ARGS="-v -run TestProviderOpenAI"

# Enter the test container for debugging
make test-docker-shell
```

### Common Failures

| Failure | Cause | Fix |
|---------|-------|-----|
| `whisper.cpp not found` | Missing C++ library compilation | Ensure `BUILD_TAGS` includes `whisper` and `make whisper-fetch` ran |
| `audio device not found` | No `/dev/snd` in container | Expected — tests skip automatically |
| `Playwright WS connection refused` | Playwright container not running | Start container per instructions above |
| `LLM connection refused` | Test LLM not running | Start LLM at `http://localhost:11400/v1` or skip Pass 2 |

---

## Security Note

Tests never:
- Write to `~/.config/zop/` or `~/.cache/zop/` on the host
- Execute shell commands outside the container
- Send real API calls to paid services (only to the configured test LLM)
- Leave orphaned processes (servers are always terminated in `defer`/`finally`)

---

*Last updated: 2026-05-04*
