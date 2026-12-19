# zop
zop: A CLI tool for AI users

## Overview

`zop` is a multi-provider AI CLI tool written in Go. It supports OpenAI, Anthropic,
Google Gemini, OpenRouter, and Ollama (any OpenAI-compatible endpoint), plus
voice input via Whisper in whisper-enabled builds.

## Features

- **Multiple providers**: OpenAI, Anthropic (Claude), Google (Gemini), OpenRouter, Ollama
- **TOML config**: Define multiple named *agents*, *providers*, *models*, and *MCP servers* in `~/.config/zop/config.toml`
- **Tool Calling**: Models can execute tools (on by default if `allow_list` is populated; use `--no-tools` to disable)
- **Model Context Protocol (MCP)**: Connect to external tools via MCP servers
- **Instruction Autoloading**: Automatically loads `ZOP.md` from the config directory as global instructions
- **Chat sessions**: Persistent multi-turn conversations stored locally
- **Streaming**: Real-time token streaming by default (use `--no-stream` to disable)
- **Voice input** *(whisper-enabled builds)*: `--voice` flag for microphone input via Whisper
- **Voice transcription**: Transcription output shown during voice input (with `--verbose`)
- **Voice output** *(tts-enabled builds)*: `--tts` flag for offline speech output via Piper/Sherpa-ONNX
- **Wake Word mode**: Hands-free interactive mode using `--wake-word` and `--stop-word`

## Installation

```sh
go install github.com/peterwwillis/zop/cmd/zop@latest
```

Or download a pre-built binary from the [Releases](https://github.com/peterwwillis/zop/releases) page.

## Quick Start

```sh
# Simple query (uses "default" agent from config)
zop -p "What is the capital of France?"

# Positional prompt still works
zop "What is the capital of France?"

# Use a template with @template syntax (use quotes!)
zop -p "@shell list files in current directory"

# Use template alias
zop -p "@sh list files in current directory"

# List files shorthand
zop -p "@sh list files"

# Pipe from stdin
echo "Explain recursion" | zop

# Use a specific agent
zop --agent claude "Summarise this text"

# Multi-turn chat session
zop --chat my-chat "Start a conversation"
zop --chat my-chat "Follow up question"

# Interactive chat session
zop --interactive --chat my-chat

# Interactive mode with automatic session resume
zop --interactive

# Disable streaming (responses stream by default)
zop --no-stream "Write a haiku about Go"

# Disable tool calling support (enabled by default if allow_list is populated)
zop --no-tools "How are you?"

# Voice input (whisper-enabled build)
zop --voice

# Voice input with VAD debug diagnostics
zop --voice --debug

# Voice input with manual send (disable silence auto-stop)
zop --voice --voice-manual

# Voice output (tts-enabled build)
zop --tts "Hello world"

# Interactive mode with both voice input and output
zop -iVt

# Customize TTS speed and turn safety delay
zop -iVt --tts-speed 1.2 --tts-delay 2000

# Wake Word mode (starts in "sleeping" state)
zop -iVt --wake-word "hey zop" --stop-word "goodbye"
```

Whisper's native initialization logs are suppressed by default and are shown
when `--debug` is enabled.

### Prompts, terminals and exit codes

With no `-p`, no positional prompt and no `--interactive`, `zop` reads the
prompt from stdin, which is the pipe case:

```sh
zop < prompt.txt
echo "Explain recursion" | zop
```

If stdin is a terminal there is nothing to read, so bare `zop` prints the help
and exits 0 instead of waiting silently for Ctrl-D. An empty pipe is an error
(the CLI was called without a prompt).

The exit status distinguishes the cases a script has to tell apart:

| Status | Meaning |
|--------|---------|
| `0` | the command did what it was asked (including `zop chat delete` answered with anything but `y`, which aborts) |
| `1` | the run failed: provider error, missing session, invalid config, refused write |
| `2` | the command was called wrong: unknown flag, wrong number of arguments, contradictory flags, no prompt given |

Interactive mode ends on Ctrl-D (or at the end of a piped stdin) with status 0,
and the session metadata is saved, so the printed `zop --resume <session>` line
works for the session you just left.

In interactive mode, `zop` now manages sessions automatically when `--chat` is
not provided: it creates a unique auto-session on first run and resumes that
same auto-session on the next interactive run. User-created sessions (via
`--chat`) remain separate and are never auto-resumed.

When an interactive conversation exceeds provider context limits, `zop`
automatically starts a new session and retries the turn.

## Configuration

On first run, zop writes the default config to `~/.config/zop/config.toml`.
You can also copy the built-in default config as a starting point:

```sh
mkdir -p ~/.config/zop
cp internal/config/configs/default.toml ~/.config/zop/config.toml
```

Then set your API key environment variables:

```sh
export OPENAI_API_KEY="sk-..."
export ANTHROPIC_API_KEY="sk-ant-..."
export GOOGLE_API_KEY="..."
export OPENROUTER_API_KEY="..."
```

### Config Structure

```toml
# Define named agents (provider + model pairings)
[agents.default]
provider = "openai"
model    = "gpt4o"
system_prompt = "You are a helpful assistant."
disable_tools = false

[agents.claude]
provider = "anthropic"
model    = "claude-sonnet"

# Provider connection details
# The "engine" field specifies the backend and must be one of:
#   openai, openrouter, ollama, anthropic, google, azure
# If omitted, it defaults to the provider name itself.
# Other OpenAI-compatible servers (llama.cpp, LM Studio, vLLM, ...) use "openai".
[providers.openai]
api_key_env = "OPENAI_API_KEY"
# engine = "openai"  # default if not specified

[providers.ollama]
engine = "ollama"
base_url = "http://localhost:11434/v1"  # no API key required

[providers.azure]
engine = "azure"
base_url = "https://my-resource.openai.azure.com"  # no /openai or /v1
api_key_env = "AZURE_OPENAI_KEY"
api_version = "2024-02-01"

# MCP Servers (optional)
[mcp_servers.sqlite]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-sqlite", "--db", "zop.db"]

# Model hyperparameters
[models.gpt4o]
model_id    = "gpt-4o"
max_tokens  = 4096
temperature = 1.0
top_p       = 1.0
system_prompt = "You are a helpful assistant."

# TTS settings
[tts]
speed = 1.0
safety_delay_ms = 1000
```

### Multiple Providers

You can configure unlimited providers with different backends, URLs, and API keys:

```toml
# Custom OpenAI-compatible endpoint
[providers.my-ollama]
engine = "openai"
base_url = "http://192.168.1.100:11434/v1"

[providers.lm-studio]
engine = "openai"
base_url = "http://localhost:1234/v1"

[providers.azure-openai]
engine = "azure"
base_url = "https://my-resource.openai.azure.com"
api_key_env = "AZURE_OPENAI_KEY"
api_version = "2024-02-01"

[providers.another-openrouter]
engine = "openrouter"
base_url = "https://openrouter.ai/api/v1"
api_key_env = "OPENROUTER_API_KEY"

# Then use them in agents:
[agents.local]
provider = "my-ollama"
model = "llama3"
```

The `engine` field supports:
- `openai` - OpenAI and any OpenAI-compatible API (LM Studio, llama.cpp, vLLM, ...)
- `openrouter` - OpenRouter
- `ollama` - Ollama
- `azure` - Azure OpenAI (deployment paths and `api-key` auth)
- `anthropic` - Anthropic Claude
- `google` - Google Gemini

### Prompt Templates

`zop` supports Go text templates for system and user prompts. Templates can be defined inline, loaded from files, or referenced by name.

**Template Data Available:**
| Variable | Description |
|----------|-------------|
| `.Input` | The user's input text |
| `.Config` | Full config object |
| `.Agent` | Agent configuration |
| `.Model` | Model configuration |
| `.Env` | Map of the environment variables listed in `[prompt_templates] allowed_env` |

**Environment access:**

Templates must not be able to read the process environment: a template can come
from an agent or a prompt file, and anything it renders is sent to the model.
`.Env` therefore holds only the variables named in the config, and any other
name renders as the empty string:

```toml
[prompt_templates]
allowed_env = ["SHELL"]   # {{.Env.SHELL}} now works; every other name renders empty
```

The list is empty by default. A template that needs a value must declare it,
and reading a variable that is not listed logs one warning per variable.

**Template Functions:**
| Function | Description |
|----------|-------------|
| `now` | Current time |
| `date` | Current date (2006-01-02) |
| `time` | Current time (15:04:05) |
| `upper` | Convert to uppercase |
| `lower` | Convert to lowercase |
| `trim` | Trim whitespace |
| `indent(n, s)` | Indent text by n spaces |

**Configuration Examples:**

```toml
# Inline templates
[agents.default]
system_prompt = "You are a helpful assistant. Today is {{date}}."
prompt = "User said: {{.Input}}"

# Load from file
[agents.expert]
system_prompt_file = "prompts/expert.txt"
prompt_file = "prompts/user_wrapper.txt"

# Use named template
[agents.summarizer]
prompt_template = "summarizer"

# Named templates (reusable)
[templates.expert]
system_prompt = "You are an expert in {{.Model.ModelID}}."
prompt = "Please explain: {{.Input}}"

[templates.summarizer]
system_prompt = "Summarize the following text concisely."
prompt = "Summarize:\n\n{{.Input}}"
aliases = ["sum"]

# Template with aliases
[templates.my_template]
system_prompt = "You are a helpful assistant."
prompt = "Help with: {{.Input}}"
aliases = ["mt", "help"]
```

**Using Templates via CLI:**

You can use templates directly from the command line with the `@` prefix:

```sh
zop -p @shell "list files"      # Use the 'shell' template
zop -p @sh "list files"         # Use alias 'sh' for 'shell'
zop -p @sum "this text"         # Use alias 'sum' for 'summarizer'
```

If the template name is not found, the prompt is passed through as-is.

**Template Resolution Order:**
- **System prompt**: CLI `-S` flag → Agent `system_prompt` → Agent `system_prompt_file` → Agent `system_prompt_template` → Model `system_prompt` → Model `system_prompt_file` → Model `system_prompt_template`
- **User prompt**: Agent `prompt` → Agent `prompt_file` → Agent `prompt_template`

See [`internal/config/configs/default.toml`](internal/config/configs/default.toml) for the full set of built-in agents,
providers, and models.

### Config Commands

```sh
zop config show
zop config list
zop config get agents.default
zop config get models.gpt4o.max_tokens
zop config set models.gpt4o.max_tokens 2048
zop config unset models.gpt4o.system_prompt
zop config remove agents.temp
zop config edit
zop config path
zop config providers
zop config models
```

`config set`, `config unset` and `config remove` validate the whole config
before they write: a change that would make the file unloadable is refused with
the validation message and nothing is written. Two rules follow from that:

- **A new entry needs its required field first.** An agent without a model, a
  model without `model_id`, a provider without an `engine` and an MCP server
  with neither `url` nor `command` are all invalid, so create them in two
  steps:

  ```sh
  zop config set models.mymodel.model_id gpt-4o-mini
  zop config set models.mymodel.max_tokens 2048
  ```

  Setting a field of an entry that only exists in the built-in defaults (for
  example `models.gpt4o`) carries the required field over from those defaults,
  so the single command above works on a config file that does not restate the
  entry.

- **Unsetting a required field is refused.** `zop config unset agents.default.model`,
  `zop config unset models.gpt4o.model_id` and `zop config unset
  providers.openai.engine` do not write anything; use `zop config remove
  <section.name>` if the whole entry should go.

`config set` accepts scalars (strings, integers, floats, `true`/`false`), and
lists and inline tables written in TOML syntax:

```sh
zop config set mcp_servers.everything.args '["-y", "@modelcontextprotocol/server-everything"]'
zop config set tool_policy.allow_list '[{tool = "run_command", exact = ["ls", "-la"]}]'
```

Fields of a flat section (`tool_policy`, `tts`, `prompt_templates`) are
addressed as `section.field`, because the section holds fields rather than
named entries.

`config get`/`list` show what the config file itself holds; `config show`
prints the resolved configuration, including the built-in defaults.

### Per-Agent Streaming

Each agent can override the global streaming setting:

```toml
[agents.default]
stream = false  # disable streaming for this agent
```

### Environment Variables for Debugging

| Variable | Description |
|----------|-------------|
| `ZOP_DEBUG_VAD=1` | Enable VAD debug diagnostics (whisper input) |
| `ZOP_DEBUG_TTS=1` | Enable TTS debug diagnostics (voice output) |
| `ZOP_WHISPER_MODEL` | Override whisper model path |
| `ZOP_TTS_MODEL` | Override TTS model directory |

These are set automatically when using `--debug` (`-d`).

## Chat Sessions

```sh
zop chat list              # list all sessions
zop chat show my-chat      # show messages in a session
zop chat search "term"     # search message text across sessions
zop chat export my-chat    # export a session as Markdown (-o file.md)
zop chat delete my-chat    # delete a session
```

## Tool Calling & MCP

`zop` supports tool calling, allowing models to interact with the external world.

### Built-in Tools
- **`run_command`**: Execute a shell command. The model can request to run commands to perform tasks or gather information. *Note: Commands are executed automatically by the CLI.*

### Model Context Protocol (MCP)
`zop` supports the [Model Context Protocol](https://modelcontextprotocol.io/) (MCP) for connecting to external tool servers.

To use MCP, add `mcp_servers` to your `config.toml`:

```toml
[mcp_servers.sqlite]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-sqlite", "--db", "zop.db"]

[mcp_servers.everything]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-everything"]

[mcp_servers.remote]
url = "http://localhost:8080/mcp/sse"
```

Tools provided by these servers will be automatically registered and made available to models that support tool calling (OpenAI, Anthropic, Google Gemini) in both the CLI and Mobile UI.

MCP servers are connected only when tools are enabled for the run: with
`--no-tools`, `disable_tools` or an empty `allow_list` no server is started,
and the connections (and child processes) are closed when the command ends. A
server that cannot be reached is reported on stderr as
`[zop] warning: mcp server "<name>" unavailable: ...`; add `--verbose` to also
see the per-server tool counts and the summary line.

## Tool Call Security Policies

The shipped `config.toml` carries a conservative `allow_list` of read-only shell commands (`ls`, `cat`, `grep`, `git status`, `go test`, ...), so tool calling works out of the box. Models only see tool definitions they are permitted to use.

### Disabling Tool Calling
If you wish to prevent models from using tools entirely:
- **CLI Flag**: Use `--no-tools` (or `-T`) to disable tools for a single command.
- **Configuration**: Set `disable_tools = true` globally or per-agent in your `config.toml`.

`zop` provides a flexible security policy system for tool calls, allowing you to control which commands the `run_command` tool is allowed to execute. Policies can be defined globally or overridden per-agent.

A policy consists of an `allow_list`, a `deny_list`, an `allow_all` switch, and tag-based filtering. Which calls may run depends on three states, highest precedence first:

| State | `allow_list` | `allow_all` | Result |
|-------|--------------|-------------|--------|
| 1 | anything | `true` | Every tool is allowed. `deny_list` still blocks. Tag filters have no effect. |
| 2 | not empty | `false` | Only the calls matched by an allow entry are allowed. |
| 3 | empty or absent | `false` | Nothing is allowed. |

An empty `allow_list` therefore denies every tool call, exactly as before. To allow everything, set `allow_all = true` instead of writing a catch-all regex. `disable_tools = true` (global or per agent) and `--no-tools` turn tools off whatever the policy grants.

MCP tools are never granted by the shipped default list: name each one in the `allow_list` (or set `allow_all = true`).

### Configuration

Policies are lists of tables. Write them in `config.toml` (with
`zop config edit`), or with `config set` using TOML syntax:

```toml
[tool_policy]
allow_list = [
    { tool = "run_command", exact = ["ls", "-la"] },
    { tool = "everything.list_files" },
]
```

```sh
zop config set tool_policy.allow_list '[{tool = "run_command", exact = ["ls", "-la"]}, {tool = "everything.list_files"}]'
```

The full form, with tag filtering and a deny list:

```toml
[tool_policy]
# Allow every tool; leave false to let allow_list decide. deny_list still wins.
allow_all = false

# Global tags filtering
deny_tags = ["dangerous", "network"]
allow_tags = ["safe"]

# Allow specific commands and MCP tools
allow_list = [
    # Shell command (run_command)
    { tool = "run_command", exact = ["ls", "-la"], tags = ["safe", "fs"] },
    
    # MCP Tool by name
    { tool = "sqlite.query", tags = ["safe"] },
    
    # MCP Tool with argument filtering (Regex on the JSON arguments string)
    { tool = "everything.read_file", regex = "notes.txt" }
]

# Deny specific tools
deny_list = [
    { tool = "everything.delete_file" },
    { tool = "run_command", regex = ".*;.*" }
]

# Per-agent overrides: this section replaces the global policy wholesale,
# allow_all included.
[agents.restricted]
provider = "openai"
model = "gpt4o"
[agents.restricted.tool_policy]
allow_list = [{ tool = "run_command", exact = ["ls"] }]
```

### Entry Types
- **`tool`**: The name of the tool (e.g., `run_command`, `everything.list_files`). If omitted, `run_command` is assumed.
- **`exact`**: (For `run_command`) An array of strings representing the program and its arguments.
- **`regex`**: A regular expression that must match the command string (for `run_command`) or the JSON arguments string (for other tools).
- **`regex_array`**: (For `run_command`) An array of regular expressions matching parts of the command.
- **`tags`**: A list of labels associated with the entry.

## Building from Source

### Prerequisites

- **GNU Make**
- **curl** and **tar** / **unzip** (for Go toolchain download)
- **cmake** (for whisper-enabled builds)
- **Docker** (for Android APK builds via `fyne-cross`)

### 1 — Install Go

If Go is not already installed, the Makefile can download and install the
version declared in `go.mod` automatically:

```sh
make setup-go
```

The toolchain is installed to `~/.local/go/<version>/` and is activated
automatically for all subsequent `make` targets — no shell changes required.

To install a specific version or to a custom path:

```sh
make setup-go GO_VERSION=1.23.0
make setup-go GO_INSTALL_DIR=/opt/go/1.24.0
```

### 2 — Build

The default build includes **Voice support** (fetches and compiles
`whisper.cpp` and `sherpa-onnx` automatically):

```sh
make deps    # download Go module dependencies
make build   # build all packages with -tags "whisper tts"

```

Or run both in one shot:

```sh
make deps build
```

To build **without** voice support:

```sh
make build BUILD_TAGS="" CGO_ENABLED=0
```

### 3 — Test & Vet

```sh
make test                                          # with voice (default)
make test TEST_ARGS="-race -coverprofile=out.cov"  # with race detector + coverage
make vet                                           # go vet (with voice by default)

make test BUILD_TAGS="" CGO_ENABLED=0              # without voice
```

`make test` is the **local full-stack** path: it builds the Docker test image
and needs a Docker context (`ZOP_DOCKER_CONTEXT`), a Playwright browser server
(`PLAYWRIGHT_WS_URI`) and usually a live LLM (`ZOP_TEST_LLM_URL`). It cannot run
on a GitHub runner. `TEST_ARGS` and `BUILD_TAGS` are forwarded to the
in-container `go test`; the E2E pass is skipped (not failed) when Playwright is
not running. For the unit suite alone use `make test-unit` (Docker only); see
[TESTING.md](TESTING.md) for the full matrix.

CI runs the plain Go suite plus a no-LLM Playwright pass instead — see
`.github/workflows/test.yml`.

### 4 — Release binary

Build a standalone binary for the current host:

```sh
make build-bin VERSION=v1.2.3
```

Cross-compile (whisper-enabled requires native CGO, so cross-compilation only
works cleanly for the no-whisper variant):

```sh
# Whisper-enabled — must run on the target platform
make build-bin GOOS=linux GOARCH=arm64 VERSION=v1.2.3

# Fully static Linux build (recommended for Linux releases)
make build-static

# No-voice — cross-compilation works anywhere
make build-bin GOOS=linux GOARCH=amd64 BUILD_TAGS="" CGO_ENABLED=0 BINARY_SUFFIX=-novoice VERSION=v1.2.3
```

The output binary is named `zop-<os>-<arch>[<suffix>][.exe]` by default;
override with `BINARY=<name>`.

### 5 — Android APK

Requires Docker (used internally by `fyne-cross`):

```sh
go install github.com/fyne-io/fyne-cross@latest
make android-apk
```

Output: `zop-android-arm64.apk`

### Makefile quick reference

| Target | Description |
|---|---|
| `make setup-go` | Download & install Go from `go.mod` |
| `make deps` | `go mod download` |
| `make build` | Build all packages (voice enabled by default) |
| `make test` | Run the local full-stack test passes (Docker) |
| `make test-unit` | Run the Go unit suite in Docker |
| `make test-cli` | Run the CLI functional tests |
| `make test-js` | Run the web UI JS unit tests (`node --test`) |
| `make vet` | Run `go vet` |
| `make build-bin` | Build release binary for current platform |
| `make build-static` | Build a fully static Linux binary |
| `make whisper-fetch` | Clone & compile `whisper.cpp` |
| `make whisper-clean` | Remove `whisper.cpp` build tree |
| `make tts-fetch` | Clone & compile `sherpa-onnx` |
| `make tts-clean` | Remove `sherpa-onnx` build tree |
| `make android-apk` | Build Android APK via `fyne-cross` |
| `make setup-go-clean` | Remove the installed Go toolchain |

All variables (`GO_VERSION`, `BUILD_TAGS`, `CGO_ENABLED`, `GOOS`, `GOARCH`,
`VERSION`, …) can be overridden on the command line.

## Building with Voice Support

Voice support (input and output) is enabled by default when building with `make`.
To build manually with raw `go`:

```sh
make whisper-fetch                      # clone + compile whisper.cpp
make tts-fetch                          # clone + compile sherpa-onnx
CGO_ENABLED=1 go build -tags "whisper tts" -o zop ./cmd/zop
```

### Voice Models

- **Input (Whisper)**: Set `ZOP_WHISPER_MODEL` to override the model path
  (default: `~/.local/share/zop/whisper/ggml-base.en.bin`).
- **Output (TTS)**: Set `ZOP_TTS_MODEL` to override the base model directory
  (default: `~/.local/share/zop/tts/`).

To build a smaller binary without voice, omit the tags, or grab
release artifacts suffixed with `-novoice`.

## Android App (Fyne)

Download the `zop-android-arm64.apk` asset from the latest GitHub Release, or
build it locally:

```sh
go install github.com/fyne-io/fyne-cross@latest
make android-apk
```

### Install on a physical Android device (e.g., Samsung Galaxy S10e)

1. Enable Developer Options on the device and turn on **USB debugging**.
2. Install the Android Platform Tools (`adb`) on your workstation.
3. Connect the phone over USB and approve the debugging prompt.
4. Verify the device is visible:
   ```sh
   adb devices
   ```
5. Install (or update) the APK:
   ```sh
   adb install -r /path/to/zop-android-arm64.apk
   ```

To uninstall later:
```sh
adb uninstall com.zop.app
```

## Web UI

`zop` includes a built-in ChatGPT-like web interface accessible from any browser.

### Starting the Web UI

```sh
# Default: http://127.0.0.1:8080 (localhost only)
zop web

# Custom address
zop web --addr :3000
zop web --addr 127.0.0.1:8080
```

### Default Login

The Web UI is **single-user**: it serves one account. On first start it creates
a default account and prints a randomly generated password once to the terminal:

| Field | Value |
|-------|-------|
| **Username** | `admin` (the login screen only asks for the password) |
| **Password** | random, printed once by `zop web` |

> **Important:** the generated password is shown only once. If you missed it or
forgot it, stop the server and reset it:
>
> ```sh
> zop web --reset-password                  # random password, printed once
> echo 'new-password' | zop web --reset-password --password-stdin
> ```
>
> The account is forced to set a new password at the next login. The reset
> writes `~/.config/zop/web_users.json` (use `--addr` if your server listens
> somewhere else; the command refuses to run while a server answers there).
> There is no user-management API: the account's password is changed from the
> Web UI (or `/api/password`).

An older `web_users.json` that holds several accounts still works: the `admin`
account is used, the other accounts are ignored (they cannot log in) and their
entries are left in the file untouched.

### Features

- **Responsive chat interface** — Sidebar with session/folder management + main chat area
- **Dark / Light mode** — Toggle between themes (respects `prefers-color-scheme` by default)
- **Single-user authentication** — One password (`admin`), bcrypt hashing, cookie sessions, a forced first-login password change, and a brute-force lockout
- **Token usage** — The status bar shows the session's input/output token totals when the provider reports them
- **Session folders** — Organize chat sessions into named folders via the sidebar
- **Real-time streaming** — Responses stream in via Server-Sent Events (SSE)
- **Agent & model selection** — Switch agents and browse available models from the header
- **Tool toggle** — Enable/disable tool calling from the settings modal or tools dropdown
- **Speech-to-text** — Click the microphone button to record audio; the server transcribes it with Whisper (needs a `whisper`-enabled build and `ffmpeg`)
- **Read aloud** — Each assistant message has a "Read aloud" button that triggers server-side TTS (when built with the `tts` tag)

### Session Management in the Web UI

Web UI sessions are stored under `<config dir>/sessions/admin/`, separate from
the CLI's sessions (which live in the OS cache directory). Create, switch,
rename, move and delete sessions from the sidebar, and organize them into named
folders. Folder assignments are stored in `~/.config/zop/web_folders.json`.

### API Endpoints

The Web UI exposes a JSON/SSE API under `/api/`:

| Endpoint | Description |
|----------|-------------|
| `GET /api/health` | Health check (no auth) |
| `GET /api/auth/check` | Check the session cookie and forced password change |
| `POST /api/login` | Authenticate (returns session cookie) |
| `POST /api/logout` | Clear session |
| `POST /api/password` | Change the account password |
| `GET /api/config` | List agents and active agent |
| `POST /api/agent/switch` | Switch the active agent |
| `POST /api/provider/switch` | Switch the provider |
| `POST /api/model/switch` | Switch the model |
| `GET /api/models` | List available models from the current provider |
| `GET`/`POST /api/providers/{name}/models` | Read or discover a provider's models |
| `GET /api/chat/messages` | Get current session messages |
| `POST /api/chat/send` | Send a prompt (returns SSE stream) |
| `POST /api/chat/clear` | Reset to a fresh session |
| `GET`/`POST /api/sessions` | List sessions grouped by folder, or create one |
| `POST /api/sessions/{name}/switch` | Switch to a session |
| `POST /api/sessions/{name}/rename` | Rename a session |
| `POST /api/sessions/{name}/move` | Move a session to a folder |
| `DELETE /api/sessions/{name}` | Delete a session |
| `GET`/`POST /api/folders` | List or create folders |
| `DELETE /api/folders/{name}` | Delete a folder |
| `GET /api/settings` | Get tools state and active agent |
| `POST /api/tools/toggle` | Enable/disable tool calling |
| `GET /api/tts/status` | Server TTS availability and voice settings |
| `POST /api/tts/stream` | Synthesize text and return OGG/Opus audio |
| `POST /api/transcribe` | Upload audio and return transcribed text |
| `GET /api/config/full` | Full config for the settings editor |
| `POST /api/config/save` | Save the full config |
| `GET /api/logs` | Get captured log output |

## Development

```sh
make deps build test vet
```

See [Building from Source](#building-from-source) for the full workflow.

## License

MIT – see [LICENSE](LICENSE).
