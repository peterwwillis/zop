# Testing zop

How the test suites are built, where they run, and what each one needs. The
commands below are the ones that actually exist in the [Makefile](Makefile),
[scripts/](scripts/) and [.github/workflows/test.yml](.github/workflows/test.yml).

## Quick start

```bash
make whisper-fetch tts-fetch   # once per clone: see "Vendored trees" below
make test-unit                 # the one command for the unit suite
```

`make test-unit` is the single local entry point for the Go unit tests. It
builds the `test` stage of the [Dockerfile](Dockerfile) and runs

```
go test -tags "whisper tts" -count=1 ./...
```

inside the container, with the checkout bind-mounted at `/test`.

**Docker is required.** `make test-unit` talks to a Docker daemon (the context
named by `ZOP_DOCKER_CONTEXT` in `.env`) and nothing falls back to the host
when it is missing.

**Never run `go test` on the host machine.** This is a hard project rule (see
[AGENTS.md](AGENTS.md)): the CGO voice libraries, the audio stack and the
temp-dir layout only match inside the test image, so a host run proves nothing
and leaves stray binaries behind. Use `make test-unit`.

The one exception is `make test-host`, which runs the same `go test` on the
host and expects `whisper.cpp` and `sherpa-onnx` to be already built locally
(it will fetch and compile them if they are not). Use it only for that case,
not as a substitute for the Docker run.

Other useful targets:

```bash
make vet                                    # go vet with the default tags
BUILD_TAGS="" CGO_ENABLED=0 make vet        # go vet without the voice tags
make test TEST_ARGS="-race -coverprofile=cov.out"   # unit pass with race+coverage
make test BUILD_TAGS="" CGO_ENABLED=0               # unit pass without voice
```

## How the Docker test path works

The `test` stage of the Dockerfile is a Debian image with:

- `build-essential`, `libasound2-dev`, `ffmpeg`, `pkg-config`, `nodejs`, `npm`,
  `golang-go`
- the statically linked `whisper.cpp` and `sherpa-onnx` libraries baked in by
  earlier build stages, with `CGO_CFLAGS`/`CGO_LDFLAGS` pointing at them
- `CGO_ENABLED=1` and `BUILD_TAGS` from the build arg (default `whisper tts`)
- `@playwright/test` installed under `/playwright-tests`, plus
  `/playwright/run.sh`

Every test script builds that stage itself (`docker build --target test`) and
then runs it with the checkout mounted at `/test`, so editing a `_test.go` file
is picked up without rebuilding the libraries. `docker --cap-drop ALL
--security-opt no-new-privileges:true` is used by `scripts/test-unit.sh` and
`scripts/test-all.sh`.

Scripts source `.env` (committed defaults) and then `.env.local` (yours,
gitignored), so a variable can be overridden without editing the scripts.
Variables the scripts read:

| Variable | Used by | Meaning |
|---|---|---|
| `ZOP_DOCKER_CONTEXT` | every script | Docker context (`default` if unset) |
| `ZOP_TEST_IMAGE` | every script | Test image tag to build/reuse |
| `ZOP_DOCKER_NETWORK` | `test-all.sh`, `test-integration.sh`, `test-e2e.sh` | Network that joins the containers |
| `ZOP_WEB_PORT` | `test-all.sh`, `test-e2e.sh` | Host port for the `zop web` under test |
| `ZOP_TEST_LLM_URL`, `ZOP_TEST_MODEL` | `test-all.sh`, `test-integration.sh` | LLM endpoint/model for the integration pass |
| `PLAYWRIGHT_WS_URI` | `test-all.sh`, `test-e2e.sh`, `playwright.config.ts` | Playwright browser server (`ws://host:port/path`) |
| `PLAYWRIGHT_CONTAINER_NAME` | `test-all.sh`, `test-e2e.sh` | Container name to check for (default `zop-playwright`, the compose service name `start-playwright.sh` starts; a container named `playwright` is still accepted) |
| `PLAYWRIGHT_DIR` | `start-playwright.sh` | Directory to start the browser server from (default: this checkout) |
| `ZOP_E2E_DOCKER_CONTEXT`, `ZOP_E2E_NETWORK`, `ZOP_E2E_PLAYWRIGHT_WS`, `ZOP_E2E_WEB_PORT`, `ZOP_E2E_LLM_URL`, `ZOP_E2E_MODEL` | `test-playwright.sh` | Its own docker-compose style setup |

`BUILD_TAGS` (default `whisper tts`) and `TEST_ARGS` are forwarded to the
in-container `go test` by `scripts/test-all.sh`; `TEST_ARGS` is how you add
`-race`, `-coverprofile` or `-run`.

## Vendored trees

`internal/whisper/whisper.cpp` and `internal/tts/_lib` are **gitignored**, but
the Dockerfile `COPY`s both unconditionally in every stage that needs the
checkout. A fresh clone therefore dies in `docker build` with an opaque
`COPY failed: ... no such file or directory`.

Fetch and compile them once:

```bash
make whisper-fetch
make tts-fetch
```

Every test script runs [scripts/lib/check-vendored-trees.sh](scripts/lib/check-vendored-trees.sh)
before `docker build` and exits with the exact instruction above if either tree
is missing. The check never downloads anything — fetching stays with the make
targets.

## The local passes: `make test`

`make test` runs [scripts/test-all.sh](scripts/test-all.sh), which prints a
banner saying it is the **local full-stack path only**: it wants a colima
Docker context, a pre-started Playwright browser server and usually a live LLM.

| Pass | Runs | Skips when |
|---|---|---|
| 1. Unit | `go test -tags "$BUILD_TAGS" -count=1 $TEST_ARGS ./...` in the test image | never |
| 2. Integration | `go test ... -run 'Integration\|LLM\|Provider' -v ./...` with `ZOP_TEST_LLM_URL`/`ZOP_TEST_MODEL` in the environment | `ZOP_TEST_LLM_URL` is empty or not reachable (a skip, not a failure) |
| 3. E2E | `scripts/test-e2e.sh` (Playwright) | `PLAYWRIGHT_WS_URI` is unset or the Playwright container is not running |

Each pass can be run alone:

```bash
make test-unit          # scripts/test-unit.sh  — pass 1 only
make test-integration   # scripts/test-integration.sh — pass 2 only
make test-e2e           # scripts/test-e2e.sh — pass 3 only
make test-playwright    # scripts/test-playwright.sh — Playwright via its own images/volumes
make test-cli           # scripts/test-cli.sh — CLI functional tests
make test-image-build   # scripts/build-test-image.sh — build the image only
```

`scripts/test-unit.sh` is the simplest of them and the one to copy from when
adding a new case: build the image, then one `docker run` with the checkout
mounted.

## CI pipeline

[.github/workflows/test.yml](.github/workflows/test.yml) runs on `main` pushes
and on every pull request. It never uses Docker for the Go suite, because none
of the local scripts can pass on a hosted runner.

### Job `test` — Go suite

1. `make deps`
2. ensures `ffmpeg` is present (`internal/webui` decodes generated audio with
   it in the `tts` tagged run)
3. **untagged pass:** `go vet ./...`, `CGO_ENABLED=0 go build ./...`,
   `go test -race -coverprofile=coverage.out ./...`, `go tool cover
   -func=coverage.out`, upload `coverage.out`
4. fetches the vendored trees: `make whisper-fetch`, `make tts-fetch`
5. **voice pass:** `CGO_ENABLED=1 go vet -tags "whisper tts" ./...`,
   `CGO_ENABLED=1 go build -tags "whisper tts" ./...`, then
   `go test -race -tags "whisper tts" -coverprofile=coverage-voice.out
   ./internal/whisper/ ./internal/tts/ ./internal/webui/ ./internal/app/` and
   uploads `coverage-voice.out`
6. **Fyne pass:** `go test -tags fyne ./internal/mobileui/` and a headless
   `go build -tags 'fyne ci' ./cmd/zop-mobile/`

Only those four packages run with the voice tags: they hold the tag-gated test
files (`whisper` in `internal/whisper`, `tts` in `internal/tts` and
`internal/webui`, and `internal/app` where `controller_tts_stub_test.go` is
`!tts` and so must also build with voice on). Everything else is covered by the
untagged pass.

### Job `webui-e2e` — Playwright, mock LLM

1. runs the JS unit tests (`make test-js`, node --test)
2. `CGO_ENABLED=0 go build -o "${RUNNER_TEMP}/zop-e2e" ./cmd/zop`
   (untagged: the voice packages compile to their stubs, no C++ trees needed)
3. starts the mock LLM on `127.0.0.1:18080`
   (`node playwright-tests/mock-llm/server.js`) and polls `/health`
4. renders a config whose provider points at the mock
   (`playwright-tests/mock-llm/render-config.sh`), so the checked-in
   `test-config.toml` still points at the local llama-swap
5. starts `zop web` on `127.0.0.1:8080` with that config,
   `ZOP_TEST_API_KEY=na`, and `HOME`/`XDG_CONFIG_HOME` pointed at a scratch
   directory, then polls `/api/health`
6. provisions the credentials the specs use: reads the generated admin password
   from the captured log, logs in with it, rotates it to the fixed e2e password
   through `/api/password`
7. starts a pinned `mcr.microsoft.com/playwright` browser server
   (`playwright launch-server --browser chromium`, ws path `/ws`)
8. runs the **whole** suite from `playwright-tests/` except the voice specs:

   ```
   npx playwright test --grep-invert "TTS"
   ```

   Only `tts.spec.ts` and `tts-debug.spec.ts` are excluded: they need a
   `-tags tts` build, `ffmpeg` and a real voice model, none of which this
   cgo-free job has. Everything else (chat, sessions, folders,
   session-persistence, …) runs against the mock LLM.

9. uploads `playwright-tests/screenshots/`, the `playwright-tests/test-results/`
   traces, and the `zop web` + mock LLM logs on failure, then stops the
   services

### Job `release-dry-run-*`

On pull requests, the same workflow cross-builds the release binaries
(`make build-bin` per GOOS/GOARCH, both with and without voice) and the Android
APK (`make android-apk`) after the `test` job succeeds.

### Release workflow

[.github/workflows/release.yml](.github/workflows/release.yml) gates a release
on `make vet BUILD_TAGS="whisper tts"` and `make test BUILD_TAGS="whisper tts"`.
That is the same `scripts/test-all.sh`; on the runner the integration pass skips
(no LLM) and the E2E pass skips (no browser server), so the gate is the unit
pass.

## Playwright E2E

The config is [playwright-tests/playwright.config.ts](playwright-tests/playwright.config.ts):

- `PLAYWRIGHT_WS_URI` is **required** — the config exits with an error when it
  is unset, it does not launch a local browser
- `ZOP_WEB_URL` is the base URL (default `http://localhost:8080`); it must be
  reachable from the browser container, not only from your shell
- a `setup` project logs in once (`tests/auth.setup.ts`) and stores the session
  cookie in `.auth/user.json`; the other specs reuse it, so the server keeps one
  per-session controller instead of one per test. The web UI is single-user
  (one `admin` account, see DESIGN.md §12.3), so this is also the only account
  any spec can use.
- screenshots are written to `playwright-tests/screenshots/`

The specs log in with the fixed credentials in
[playwright-tests/fixtures.ts](playwright-tests/fixtures.ts)
(`admin` / `e2e-test-password!2025`). The instance under test must accept them:
on a fresh server the admin password is generated and printed once, so rotate it
to that value (the web UI does this on first login, or CI does it through
`/api/password`). That is the single account the web UI serves, so the
`/api/password` bootstrap flow is the only way to provision credentials — it is
kept exactly as-is by the single-user model.

### The mock LLM endpoint

Most specs send a prompt, and the chat SSE stream only completes if a provider
answers. [playwright-tests/mock-llm/server.js](playwright-tests/mock-llm/server.js)
is a dependency-free mock of the two OpenAI-compatible calls the web UI makes:

| Route | Answer |
|-------|--------|
| `GET /v1/models` | one model entry, so provider model discovery has something to show |
| `POST /v1/chat/completions` | a fixed reply streamed as `chat.completion.chunk` SSE events, then `data: [DONE]` |

It needs no model, no GPU and answers in milliseconds:

```bash
node playwright-tests/mock-llm/server.js       # http://127.0.0.1:18080/v1
```

Environment: `MOCK_LLM_PORT` (18080), `MOCK_LLM_HOST` (127.0.0.1),
`MOCK_LLM_MODEL` (the model id in `test-config.toml`), `MOCK_LLM_REPLY`,
`MOCK_LLM_DELAY_MS` (10) and `MOCK_LLM_LOG=1` for one log line per request.

To point the server under test at the mock, do **not** edit
`test-config.toml` — that file keeps pointing at the real llama-swap for the
local full-stack passes. Render a copy instead:

```bash
MOCK_LLM_URL=http://127.0.0.1:18080/v1 \
  bash playwright-tests/mock-llm/render-config.sh /some/scratch/config.toml
```

`render-config.sh` rewrites only the `base_url` of `[providers.llamaswap]` and
fails if it finds anything other than exactly one such line.

### Which specs need what

| Spec | Needs |
|------|-------|
| `login`, `logout`, `theme`, `mode-toggle`, `agent-switch`, `tools`, `stt`, `settings`, `config-roundtrip`, `responsive`, `log-viewer` | web server only (no model: they never send a prompt) |
| `chat`, `session-persistence`, `sessions`, `folders` | a completed turn (SSE stream) — mock LLM |
| `web-fixes` | one test sends a prompt (mock LLM); the rest mock `/api/chat/send` or only read config |
| `tts`, `tts-debug` | a `-tags tts` build, `ffmpeg` and a real voice model — **excluded** from the no-voice CI job |

Every voice-dependent test carries `TTS` in its title, so the no-voice run
excludes that whole surface with `--grep-invert "TTS"`. Keep that convention
when adding voice tests.

### Running the full suite locally

```bash
# Starts the browser server from docker-compose.test.yml (service zop-playwright)
bash scripts/start-playwright.sh

# The endpoint and container name the next two lines need:
export PLAYWRIGHT_WS_URI=ws://localhost:9222/ws
export PLAYWRIGHT_CONTAINER_NAME=zop-playwright

make test-e2e                         # or: make test-playwright, which manages its own volumes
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

`scripts/start-playwright.sh` runs
`docker compose -f docker-compose.test.yml up -d zop-playwright`, i.e. it starts
only the browser service of the test compose file (not the `zop-test` service).
The compose file publishes the server's `/ws` path on host port 9222 and names
the container `zop-playwright`, so `PLAYWRIGHT_WS_URI=ws://localhost:9222/ws` and
`PLAYWRIGHT_CONTAINER_NAME=zop-playwright` match it. `PLAYWRIGHT_DIR` is only
needed for a directory other than this checkout that starts a server itself
through a compose file or a `make up` target.

`scripts/test-e2e.sh` starts `zop web` in a container on `ZOP_DOCKER_NETWORK`,
waits for `/api/health`, and runs `/playwright/run.sh` with the WebSocket URI
rewritten for container-to-host access. It looks for the browser container under
the compose name `zop-playwright` (override with `PLAYWRIGHT_CONTAINER_NAME`; a
container named `playwright` from an older setup is still accepted). It runs
whatever the server it started can answer, so give it a config whose provider
resolves — the real llama-swap or the mock LLM.

### Running the suite locally against the mock LLM

Start `zop web` yourself with a mock-LLM config, then run the same specs CI
runs.

**Caution: set `XDG_CONFIG_HOME` first.** `zop web` keeps the user store in
`os.UserConfigDir()/zop/web_users.json`, i.e. under `$XDG_CONFIG_HOME` (or
`~/.config`), and session files next to the config. Starting it from a checkout
without overriding `XDG_CONFIG_HOME` writes a real user store into your desktop
config, and if that store already exists the generated password is *not* printed
again, so the login screen has no discoverable password:

```bash
# Scratch home/config for the server under test.
export HOME="$(mktemp -d)"
export XDG_CONFIG_HOME="${HOME}/.config"
mkdir -p "${XDG_CONFIG_HOME}"

CGO_ENABLED=0 go build -o "${HOME}/zop-e2e" ./cmd/zop

# Mock OpenAI-compatible endpoint (see "The mock LLM endpoint" above), and a
# config whose provider points at it instead of the local llama-swap.
node playwright-tests/mock-llm/server.js &
MOCK_LLM_URL=http://127.0.0.1:18080/v1 \
  bash playwright-tests/mock-llm/render-config.sh "${HOME}/config.toml"

ZOP_TEST_API_KEY=na "${HOME}/zop-e2e" \
  --config "${HOME}/config.toml" \
  web --addr 127.0.0.1:8080 &
```

Rotate the printed admin password to the e2e password (log in through the UI,
or `POST /api/password`), start a browser server:

```bash
docker run -d --name zop-playwright --network host \
  -e PW_VERSION=1.58.2 -e PW_PORT=3000 \
  mcr.microsoft.com/playwright:v1.58.2-noble \
  bash -c 'printf "{\"port\":%s,\"wsPath\":\"/ws\"}" "${PW_PORT}" > /tmp/launch.json && exec npx -y "playwright@${PW_VERSION}" launch-server --browser chromium --config /tmp/launch.json'
```

If the Playwright browser server is not reachable, the test script exits with an error.

The same browser server is available as a compose service (`docker compose -f
docker-compose.test.yml up -d zop-playwright`), which publishes it on
`ws://localhost:9222/ws` (host 9222 → container 3000; `launch-server` has no
`--port` flag, so the port comes from the JSON `--config`). That service also
resolves `host.docker.internal`, so a `zop web` started on the host is reachable
as `host.docker.internal:8080`.

The mock LLM is a compose service too (`docker compose -f docker-compose.test.yml
up -d zop-mock-llm`, reachable as `http://zop-mock-llm:18080/v1` from the
`zop-test` network). It is optional: without it the suites use the real LLM in
`playwright-tests/test-config.toml`.

Screenshots are captured automatically during E2E tests (configured in `playwright.config.ts` via `screenshot: 'on'`). They are written to `playwright-tests/screenshots/` inside the test container, which maps to the same path on the host since the project directory is volume-mounted.

---

## CLI Functional Tests

The built `zop` binary is executed with every command-line option to verify behavior:

| Command | Verification |
|---------|-------------|
| `zop --help` | Output contains expected flags and subcommands |
| `zop config show` | Output contains config sections |
| `zop config get agents.default` | Returns correct provider/model |
| `zop config set agents.test.model gpt4o` | Config file is updated (the model comes first: a new agent without a model is refused) |
| `zop config unset agents.test.model` | **Refused** with `agent "test" has no model`; the file is unchanged |
| `zop config unset agents.test.provider` | Optional key is removed from config |
| `zop config set models.gpt4o.max_tokens 2048` | Works on a config that only restates `[agents.*]`: `model_id` is carried over from the defaults |
| `zop config path` | Prints valid path |
| `zop chat list` | Lists created sessions |
| `zop chat show <session>` | Shows session messages; a missing session exits 1 |
| `zop chat delete <session>` | Session is removed after a `y` answer; an empty stdin is an error, `--force` skips the question |
| `zop version` | Version string is printed |
| `zop web --addr :0` | Server starts and responds to `/api/health` |
| `zop -p "hello"` (with mock provider) | Returns mock response |
| `zop -i` | Interactive mode starts (tested with piped stdin) and exits 0 at end of input |
| `zop --resume <session>` | Resumes session with metadata restored |
| `zop`, `zop config get`, `zop --nope` | Usage mistakes exit 2; runtime failures exit 1 |
| `zop -T -p "hello"` with an `mcp_servers` entry | No MCP child process is spawned; with tools enabled an unreachable server warns on stderr |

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
| `webui-e2e` | Runs the JS unit tests (`make test-js`, node --test), then builds a cgo-free `zop`, starts the mock LLM (`playwright-tests/mock-llm`) and `zop web` with a rendered mock-LLM config, provisions the known admin password, and runs the full Playwright suite except the voice (`TTS`) specs against a browser server |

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

and run the specs:

```bash
cd playwright-tests
npm install --no-audit --no-fund --no-save "@playwright/test@1.58.2"
PLAYWRIGHT_WS_URI=ws://127.0.0.1:3000/ws ZOP_WEB_URL=http://127.0.0.1:8080 \
  npx playwright test --grep-invert "TTS"
```

That is the whole suite except the voice (TTS) specs, which need a `-tags tts`
build with `ffmpeg` and a real voice model. To exercise those too, run against a
voice build and drop the `--grep-invert`.

Two habits keep the suite reliable when it shares one server and one session:

- wait for the turn to finish before acting on the transcript (`sendPrompt`,
  `persistSession` in `fixtures.ts`), because "New chat" is refused mid-stream
- a session only appears in the sidebar once its transcript file exists, so
  `persistSession` is required before asserting on a session row

## CLI functional tests

`make test-cli` runs [scripts/test-cli.sh](scripts/test-cli.sh). It is a shell
script, not a Go test: it builds `./cmd/zop` on the current machine, points
`XDG_CONFIG_HOME` at a fresh `.tmp.XXXXXXXXXX` scratch directory inside the
repo (removed on exit), and checks output/exit codes for:

- `zop --help`, `zop version`, `zop config path`
- `zop config show`, `zop config list`, `zop config get`, `zop config providers`
- `zop config set` / `unset` / `remove`, including the refusals
  (`config set` needs the model first, `config unset` of a required field) and
  the help text that states those rules
- `zop chat list` / `show` / `delete`, including the exit status of a missing
  session and of a delete that read no confirmation
- `zop web --addr 127.0.0.1:0` starts and stays running
- the prompt flags (`-V`, `-t`, `--wake-word`, `--stop-word`, `-d`, `-T`, `-a`, `-C`)
- the exit status classes: usage mistakes (2), runtime failures (1), clean
  interactive exit at end of input (0)
- that `--no-tools` spawns no MCP server, and that an unreachable one is warned
  about without `--verbose`

Every check carries a real exit status: a command that fails fails the script,
and behaviour the CLI refuses on purpose (for example `config unset` of a
required field) is asserted as a refusal instead of being swallowed.

It does not use Docker, so it needs a working Go toolchain and no voice
libraries (the untagged build compiles the voice packages to their stubs).

## Test data and isolation

- Go tests build their inputs at runtime: configs from
  `config.EnsureConfigFile` plus `config.UpdateRaw`, transcripts written by the
  controller, WAV payloads generated in the test (see
  `minimalWAV` in `internal/webui/transcribe_busy_test.go`).
- Every test gets its own `t.TempDir()`, and the tests that read or write user
  state set `XDG_CONFIG_HOME`/`XDG_CACHE_HOME` to a temp dir, so nothing in
  `~/.config/zop` or `~/.cache/zop` is touched.
- `internal/webui` tests point `ZOP_TTS_MODEL` at a regular file
  (`disableTTSDownloads`) so no test downloads a voice model.
- Checked-in fixtures live in `internal/provider/testdata/` (provider response
  documents). There are no audio fixtures: they are synthesized.

## Debugging a failure

| Symptom | Cause | Fix |
|---|---|---|
| `COPY failed: ... internal/whisper/whisper.cpp` | Vendored trees missing on a fresh clone | `make whisper-fetch tts-fetch` |
| `vendored build tree(s) missing` | The same, caught earlier by the guard script | Same |
| `signal: killed` from the container | OOM under load (whole suite at once) | Re-run, or narrow with `-run` and `TEST_ARGS` |
| `ffmpeg: executable file not found` | Running the `tts` tagged tests outside the image | Use `make test-unit` |
| `Playwright WS connection refused` | Browser server not running / wrong `PLAYWRIGHT_WS_URI` | Start it (see above) and check the port |
| `LLM connection refused` | No LLM behind `ZOP_TEST_LLM_URL` | Start it, or let the integration pass skip |

The Docker path bind-mounts the checkout, so a stale bind mount can serve an old
`_test.go` to the container. If a change is not taking effect, rebuild the image
(`make test-image-build`) or copy the tree into the container instead of
mounting it.

## Adding tests

1. Put unit tests next to the code, in the same package, with `testing` and
   (where it helps) `testify`.
2. Assert on behaviour, not on log text or unexported bookkeeping; when a test
   must look at log output, capture it with the helpers in
   `internal/webui/logassert_test.go`, which print the whole buffer on failure.
3. Tag voice-dependent tests with the build tag their code needs (`whisper`,
   `tts`) or guard them with `tts.IsBuiltIn()`, so both the untagged and tagged
   CI passes are meaningful.
4. Run `make test-unit`, and `BUILD_TAGS="" make test` for the no-voice path.
5. Update this document if the pipeline changes.

---

## Security Note

Tests never:
- Write to `~/.config/zop/` or `~/.cache/zop/` on the host
- Execute shell commands outside the container
- Send real API calls to paid services (only to the configured test LLM)
- Leave orphaned processes (servers are always terminated in `defer`/`finally`)

---

*Last updated: 2026-12-13*

*Last updated: 2026-05-11*
