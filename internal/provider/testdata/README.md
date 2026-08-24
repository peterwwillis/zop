# Provider golden fixtures

Golden files for the provider wire-contract tests in `../golden_test.go`,
one directory per engine:

- `openai/` - OpenAI-compatible engines (openai, openrouter, ollama, azure
  all go through `newOpenAICompatible`)
- `anthropic/` - Anthropic Messages API (`anthropic.go`)
- `google/` - Google generateContent API (`google.go`)

## Files per engine

| File                              | Purpose                                                        |
|-----------------------------------|----------------------------------------------------------------|
| `request.sync.json`               | Exact wire body for the canonical request (no streaming)       |
| `request.stream.json`             | Exact wire body for the canonical request with `stream: true`  |
| `response.sync.json`              | Recorded raw sync reply fed to the parser                      |
| `response.sync.expected.json`     | Expected parsed `provider.CompletionResponse`                  |
| `response.stream.sse`             | Recorded raw SSE stream (text deltas + tool-call accumulation) |
| `response.stream.expected.json`   | Expected parsed result after stream reassembly                 |
| `error.sync.json` / `error.stream.json` | Error payloads that must fail, never parse as success    |

The canonical request covers system+user+assistant+tool roles, one tool
definition, and both sync/streamed variants, so any wire-format regression
(C3/H1/H2/H3/M5-M6 classes) changes bytes here and fails the diff.

Request goldens also assert round-trip stability: decode to generic JSON and
re-encode must be value-identical (deterministic encoding).

## Regenerating

After an intentional wire-format change, or when adding a new scenario:

    go test ./internal/provider -run Golden -update-golden

Review the diff carefully - these files are the contract with each provider's
HTTP API.
