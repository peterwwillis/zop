# Copilot Instructions for zop

## Repository overview

`zop` is a multi-provider AI CLI tool in Go with an embedded web UI and a Fyne
Android app.

- Entrypoints: `cmd/zop` (CLI + `zop web`) and `cmd/zop-mobile` (Android app,
  built with the `fyne` or `android` tag).
- Core packages under `internal/`:
  - `cli` — Cobra commands, flags, config subcommands, `zop web`
  - `app` — shared controller used by mobile and web (providers, tools, TTS,
    sessions, prompt templates)
  - `config` — TOML config loading, validation, raw editing; defaults live in
    `internal/config/configs/default.toml` and are embedded at build time
  - `provider` — OpenAI/OpenRouter/Ollama/Azure, Anthropic, Google adapters
  - `chat` — chat session storage
  - `tool` — tool registry and tool policy checks
  - `mcp` — MCP client integration
  - `whisper` — voice input (build tag `whisper`, requires `whisper.cpp`)
  - `tts` — voice output (build tag `tts`, requires `sherpa-onnx`)
  - `webui` — HTTP server, SSE API, static SPA
  - `mobileui` — Fyne UI (build tag `fyne`/`android`)

## Build and test

Tests must run in Docker, not on the host (see [AGENTS.md](../AGENTS.md)):

```sh
make whisper-fetch tts-fetch   # once per clone (vendored trees are gitignored)
make test-unit                 # Go unit suite in the Docker test image
make test-cli                  # CLI functional tests (needs only Go)
make test-js                   # web UI JS unit tests (needs node >= 18)
```

Other build checks:

```sh
make vet
make build
make build-bin
```

The full local stack (`make test`) additionally needs a Docker context, a
Playwright browser server and usually a live LLM; see
[TESTING.md](../TESTING.md) for details. CI (`.github/workflows/test.yml`) runs
the untagged and `whisper tts` tagged Go suites, the Fyne tests, the JS unit
tests, and a Playwright suite against a mock LLM.

Manual verification ideas:
- Basic CLI: `zop -p "Hello"` (requires a configured provider/API key).
- Chat sessions: `zop --chat demo "Start"` then `zop --chat demo "Follow up"`.
- Config commands: `zop config show`, `zop config get agents.default`,
  `zop config set models.gpt4o.max_tokens 2048`.
- Web UI: `zop web --addr 127.0.0.1:8080` and check `/api/health`.

## Documentation

- [README.md](../README.md) — user guide, flags, config, web UI, Android app
- [DESIGN.md](../DESIGN.md) — architecture and subsystem design
- [TESTING.md](../TESTING.md) — test pipelines and CI
