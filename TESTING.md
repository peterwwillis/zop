# Zop Testing Plan

This document defines how all features of `zop` are tested. Every feature listed in [DESIGN.md](DESIGN.md) must have corresponding tests.

## Philosophy

1. **All features must have tests.** No exceptions.
2. **All tests run in Docker.** The test scripts build a Docker image and execute tests inside containers.
3. **Fast unit tests first, then integration, then E2E.** Simpler bugs are caught quicker.
4. **Mock backends for speed, real LLM backends for validation.**
5. **Deterministic tests.** No flakiness.
6. **Audio hardware is optional.** Voice tests detect missing hardware and skip gracefully.

---

## Test Architecture

### Docker-Based Test Execution

The project uses a **multi-stage `Dockerfile`** that compiles C++ libraries (`whisper.cpp`, `sherpa-onnx`). Test scripts build the image and run containers with the project source code mounted as a volume.

```
┌─────────────────────────────────────────┐
│  Docker Host                            │
│  - test scripts (bash)                  │
│  - source code mounted into containers  │
└─────────────────────────────────────────┘
            │ docker run -v $(pwd):/test
            ▼
┌─────────────────────────────────────────┐
│  zop Test Container                     │
│  - whisper.cpp + sherpa-onnx libs       │
│  - Go toolchain                         │
│  - Node.js + @playwright/test           │
│  - source code mounted at /test         │
│  - runs go test / npx playwright test   │
└─────────────────────────────────────────┘
```

This means:
- Libraries are compiled **once** per image build, not per test run
- Tests execute against the **mounted source code** inside the container
- CI/CD can cache the library-compilation layers
- The host filesystem is never modified by tests (temp dirs are inside the container)

### Configuration

All test configuration lives in `.env` (committed defaults) and `.env.local` (your overrides, gitignored):

| Variable | Description | Default |
|----------|-------------|---------|
| `ZOP_DOCKER_CONTEXT` | Docker context for all commands | `default` |
| `ZOP_DOCKER_NETWORK` | Docker network for test services | `ai-agent-lab` |
| `ZOP_WEB_PORT` | Host port for zop web UI during E2E | `18580` |
| `ZOP_TEST_LLM_URL` | LLM endpoint for integration tests | `http://localhost:11400/v1` |
| `ZOP_TEST_MODEL` | Default model for integration tests | `unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL` |
| `PLAYWRIGHT_WS_URI` | Playwright browser server WebSocket | `http://localhost:3000/ws` |
| `ZOP_E2E_DOCKER_CONTEXT` | Docker context for E2E network | `colima-ai-agent-1` |
| `ZOP_E2E_NETWORK` | Docker network name for E2E services | `ai-agent-lab` |
| `ZOP_E2E_PLAYWRIGHT_WS` | Playwright WS from inside Docker | `http://172.20.0.21:3000/ws` |
| `ZOP_E2E_WEB_PORT` | Host port for zop web UI in E2E | `18580` |
| `ZOP_E2E_LLM_URL` | LLM endpoint from inside Docker | `http://host.docker.internal:11400/v1` |
| `ZOP_E2E_MODEL` | Model for E2E tests | `unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL` |

Copy `.env` to `.env.local` and customize:

```bash
cp .env .env.local
# edit .env.local
```

Scripts automatically source `.env` and `.env.local` if present.

### Docker vs Host Networking

Services (llama-swap, Playwright browser) are **on the host**, not in the `ai-agent-lab` network. This means the URL to reach them changes depending on where the client is:

| Service | From host | From inside Docker container |
|---------|-----------|------------------------------|
| Playwright browser WS | `ws://localhost:3000/ws` | `ws://host.docker.internal:3000/ws` |
| llama-swap LLM | `http://localhost:11400/v1` | `http://host.docker.internal:11400/v1` |
| zop web UI | `http://localhost:18580` | `http://localhost:18580` (port-forwarded) or `http://zop-e2e-server:8080` |

In CI, export the Docker-side URLs so scripts pass them into containers. On your local machine, the host-side URLs in `.env` work for everything running directly. The `playwright-tests/test-config.toml` is a dedicated config for E2E tests with `base_url` set to the Docker-side URL so the zop container can reach llama-swap.

### Audio Hardware in Docker

For voice I/O tests, the test container can be started with:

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
| 2 | **Integration Tests** | ~2–5 min | Tests against real LLM backend (if `ZOP_TEST_LLM_URL` is reachable). |
| 3 | **E2E Tests** | ~1–2 min | Playwright browser tests against running Web UI. |

Run all three passes with:

```bash
make test
```

Run individual passes with:

```bash
bash scripts/test-unit.sh        # Pass 1 only
bash scripts/test-integration.sh # Pass 2 only
bash scripts/test-e2e.sh         # Pass 3 only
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
bash scripts/test-unit.sh
```

### Web UI JavaScript Unit Tests (node --test)

The browser code in `internal/webui/static/` is split in two:

| File | Contents |
|------|----------|
| `static/app.js` | DOM wiring, event handlers, fetch calls, SSE stream loop |
| `static/app-lib.js` | Pure helpers: HTML escaping, markdown rendering, speech segmentation, the SSE line parser, `populateSelect` |

`app-lib.js` is loaded as a classic script **before** `app.js` and exports its
helpers as `window.ZopLib`; under node it exports the same object via
`module.exports`. That is what makes it unit testable without a browser.

The tests live in `internal/webui/jstests/` and use the built-in runner — no
jsdom, no vitest/jest, no `node_modules`:

```bash
make test-js
# equivalent to:
node --test internal/webui/jstests/*.test.mjs
```

Covered behaviour (35 tests, ~100 assertions):

- `escapeHtml`: the five HTML-significant characters, `&`-first ordering,
  `null`/`undefined`/number coercion
- `renderMarkdown`: headings h1–h6, `**strong**`/`__strong__`,
  `*em*`/`_em_`, inline code escaping, fenced code kept verbatim and escaped,
  blockquotes, bullet/numbered lists wrapped in `<ul>`, single newlines to
  `<br>`, raw HTML escaped, links restricted to `http(s)` and quote-free
  targets
- `formatAssistantText`: markdown-on vs markdown-off paths
- `splitTextForSpeech`: single segment for short text, sentence packing,
  hard split of runs with no sentence boundary, no empty segments, empty
  input returns `[]`
- `createSSEParser`: one and many events per chunk, arbitrary chunk
  boundaries, CRLF, multi-line `data:` joining, keepalive `:` comments,
  `event:` trimming, empty events not dispatched, `flush()` for a last complete
  line with no blank-line terminator (matches the Go SSE contract test in
  `internal/webui/sse_contract_test.go`)
- `populateSelect`: option list built from items, explicit selection wins,
  previous selection kept when it still exists, stale selection dropped
- `index.html` loads `app-lib.js` before `app.js`

The DOM stub (`jstests/dom-stub.mjs`) implements only
`document.createElement('option')` plus `value`/`textContent`/`appendChild`,
which is the whole DOM surface `app-lib.js` uses. Tests that need it install
and remove it explicitly, so an accidental DOM reference at load time fails
the suite.

These tests run on the host (node only, milliseconds) and in CI as the
`JS unit tests (node --test)` step of the `webui-e2e` job. They are **not**
part of the Docker test image passes, because they need no C++ libraries.

---

## Pass 2: Integration Tests (Real LLM Backend)

Integration tests validate that `zop` works with **real** AI providers. They require a running LLM endpoint.

### Test LLM Endpoint

The test suite checks for the `ZOP_TEST_LLM_URL` environment variable. If the endpoint is **not reachable**, Pass 2 prints a skip message and exits cleanly.

### Integration Test Scenarios

1. **Provider connection** — Each provider (OpenAI-compatible, Anthropic, Google) sends a real prompt and verifies response structure.
2. **Tool calling** — Test `run_command` tool with a real model that supports function calling.
3. **Streaming** — Verify SSE-style streaming works end-to-end.
4. **Model listing** — Test `/api/models` and provider model discovery.
5. **Session persistence** — Create a session, send messages, resume it.
6. **Config roundtrip** — Save config via web API, reload, verify values.

### Running Integration Tests

```bash
# Ensure ZOP_TEST_LLM_URL is set in .env.local or exported
export ZOP_TEST_LLM_URL="http://localhost:11400/v1"
export ZOP_TEST_MODEL="unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL"

bash scripts/test-integration.sh
```

---

## Pass 3: E2E Web UI Tests (Playwright)

End-to-end tests verify the **web UI** through a real browser using Playwright.

### Architecture

```
┌──────────────────────────── Host ──────────────────────────────┐
│  llama-swap (port 11400)     Playwright Browser Server (3000)  │
│                         ▲                         ▲            │
│     host.docker.internal:11400      host.docker.internal:3000  │
│                         │                         │            │
└─────────────────────────┼─────────────────────────┼────────────┘
                          │                         │
            ┌─────────────┼─────────────────────────┼────────────┐
            │             │     Docker (ai-agent-lab network)     │
            │             ▼                         │            │
            │  ┌─────────────────────┐              │            │
            │  │  zop-e2e-server     │              │            │
            │  │  (zop web --addr    │              ▼            │
            │  │   :8080)            │  ┌──────────────────────┐ │
            │  │  config mounted     │  │  zop Test Container  │ │
            │  │  from test-config   │  │  - @playwright/test  │ │
            │  │  .toml              │  │  - connects via WS   │ │
            │  └────────┬────────────┘  └──────────┬───────────┘ │
            │           │ HTTP:8080                 │            │
            │           └──────────────────────────┘            │
            └───────────────────────────────────────────────────┘
```

The Playwright browser server and llama-swap run **on the host**, not in Docker. The `zop-e2e-server` container reaches them via `host.docker.internal`. The test container is volume-mounted with the project source, so changes to test files are immediately visible. The `playwright-tests/test-config.toml` is mounted read-only into zop-e2e-server so it uses the correct LLM endpoint.

### Playwright Test Scenarios

| Test | Description |
|------|-------------|
| `login.spec.ts` | Login with default credentials (`admin`/`admin`). Verify redirect to chat. Test wrong password and session persistence. |
| `chat.spec.ts` | Send a message, verify SSE streaming response appears in the chat area. Test stop button and clear chat. |
| `sessions.spec.ts` | Create, rename, and delete sessions via the sidebar and chat title inline edit. |
| `folders.spec.ts` | Create folders via prompt dialog. Move sessions between folders. |
| `settings.spec.ts` | Open settings modal, verify all 8 tabs, toggle tools, save config. |
| `agent-switch.spec.ts` | Verify agent select and provider select dropdowns are visible. |
| `theme.spec.ts` | Toggle dark/light/auto theme cycle, verify `data-theme` attribute. |
| `responsive.spec.ts` | Resize viewport to mobile, verify sidebar collapses/opens via toggle. |
| `log-viewer.spec.ts` | Open log modal via status bar click, verify log output and monospace font. |
| `tts.spec.ts` | Verify TTS button, auto-read toggle, settings TTS tab, Test Voice button, stream endpoints. |
| `tts-debug.spec.ts` | TTS diagnostic: stream response headers, multi-text PCM validation, no client-side abort on Read Aloud. |
| `session-persistence.spec.ts` | Session persistence across page reload, new chat saves current, switching preserves history. |
| `mode-toggle.spec.ts` | Toggle between Agent/Manual mode, verify control visibility changes. |
| `tools.spec.ts` | Open/close tools dropdown, verify toggle checkbox exists. |
| `logout.spec.ts` | Login, verify app visible, logout, verify redirected to login screen. |
| `config-roundtrip.spec.ts` | Open settings, verify all 8 tab panels, save config, verify success status. |
| `stt.spec.ts` | Verify speech-to-text button visible with correct title.

### Running E2E Tests

```bash
# When running from the HOST:
export PLAYWRIGHT_WS_URI="ws://localhost:3000/ws"
export ZOP_TEST_LLM_URL="http://localhost:11400/v1"

# When running inside Docker (CI, test-e2e.sh):
# The script passes host.docker.internal URLs automatically.
# Set these in .env for the host-side defaults; the Docker
# containers use host.docker.internal for host-native services.

bash scripts/test-e2e.sh
```

If the Playwright browser server is not reachable, the test script exits with an error.

Screenshots are captured automatically during E2E tests (configured in `playwright.config.ts` via `screenshot: 'on'`). They are written to `playwright-tests/screenshots/` inside the test container, which maps to the same path on the host since the project directory is volume-mounted.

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

The Makefile does not invoke Docker directly. Every target delegates to a script in `scripts/`.

| Target | Description | Script |
|--------|-------------|--------|
| `make build-bin` | Build the zop binary in Docker and copy to local directory | `scripts/build.sh` |
| `make test` | Run all three test passes | `scripts/test-all.sh` |
| `make test-unit` | Run unit tests only | `scripts/test-unit.sh` |
| `make test-integration` | Run integration tests only | `scripts/test-integration.sh` |
| `make test-e2e` | Run E2E tests only | `scripts/test-e2e.sh` |
| `make test-playwright` | Run Playwright E2E tests via dedicated docker-compose | `scripts/test-playwright.sh` |
| `make test-host` | Run Go tests directly on the host (requires whisper.cpp + sherpa-onnx built) | — |
| `make test-cli` | Run CLI functional tests | `scripts/test-cli.sh` |
| `make test-js` | Run web UI JavaScript unit tests on the host | `node --test internal/webui/jstests/*.test.mjs` |
| `make test-image-build` | Build the Docker test image | `scripts/build-test-image.sh` |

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

The real pipeline lives in `.github/workflows/test.yml` and runs directly on the
runner (no Docker):

| Job | What it runs |
|-----|--------------|
| `test` | `go vet` + `go build` + `go test -race -coverprofile=coverage.out ./...` (untagged), then the `whisper tts` tagged build/vet/test for the packages with tag-gated tests (`internal/whisper`, `internal/tts`, `internal/webui`), then `go test -tags fyne ./internal/mobileui/` and a headless `go build -tags 'fyne ci' ./cmd/zop-mobile/` |
| `webui-e2e` | Runs the JS unit tests (`make test-js`, node --test), then builds a cgo-free `zop`, starts it with a no-model config, provisions the known admin password, and runs the Playwright specs that need no LLM (`login`, `logout`, `theme`, `web-fixes`) against a browser server |

The Docker-based passes in this document (`make test-unit`, `make test-all`, …)
are the **local** path only: they need a Docker context, a Playwright browser
server and usually a live LLM, so they cannot run on a hosted runner.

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
5. **Add a JS unit test** in `internal/webui/jstests/` if the feature adds
   pure logic to the web UI. Put the logic in `static/app-lib.js` (not
   `app.js`) so it can be tested without a browser, then run `make test-js`.
6. **Run `make test`** to verify everything passes.
7. **Update this document** if the test architecture changes.

## Scripts Reference

| Script | Purpose |
|--------|---------|
| `scripts/build.sh` | Build the zop binary in Docker and copy to local directory |
| `scripts/build-test-image.sh` | Build the Docker test image |
| `scripts/test-all.sh` | Run all three test passes |
| `scripts/test-unit.sh` | Run unit tests in Docker |
| `scripts/test-integration.sh` | Run integration tests in Docker |
| `scripts/test-e2e.sh` | Run Playwright E2E tests in Docker |
| `scripts/test-playwright.sh` | Run Playwright E2E with dedicated docker-compose setup |
| `scripts/test-cli.sh` | Run CLI functional tests |
| `scripts/start-playwright.sh` | Start the Playwright browser server container |

---

## Test Failure Debugging

### Viewing Test Logs

```bash
# Run tests with verbose output
bash scripts/test-unit.sh  # add -v flag in script if needed

# Run a specific test
bash scripts/test-unit.sh  # add -run TestProviderOpenAI in script if needed

# Enter the test container for debugging
docker run -it --rm -v $(pwd):/test -w /test zop-test bash
```

### Common Failures

| Failure | Cause | Fix |
|---------|-------|-----|
| `whisper.cpp not found` | Missing C++ library compilation | Ensure `BUILD_TAGS` includes `whisper` and `make whisper-fetch` ran |
| `audio device not found` | No `/dev/snd` in container | Expected — tests skip automatically |
| `Playwright WS connection refused` | Playwright browser server not running | Verify `PLAYWRIGHT_WS_URI` is correct |
| `LLM connection refused` | Test LLM not running | Start LLM or set `ZOP_TEST_LLM_URL` correctly |

---

## Security Note

Tests never:
- Write to `~/.config/zop/` or `~/.cache/zop/` on the host
- Execute shell commands outside the container
- Send real API calls to paid services (only to the configured test LLM)
- Leave orphaned processes (servers are always terminated in `defer`/`finally`)

---

*Last updated: 2026-12-13*