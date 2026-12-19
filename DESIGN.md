# Zop Design Document

**Zop** is a multi-provider AI CLI tool that provides a unified interface for interacting with various AI backends. It features voice input/output, persistent chat sessions, tool calling, MCP integration, and both CLI and mobile interfaces.

---

## Table of Contents

1. [Project Overview](#1-project-overview)
2. [Project Structure](#2-project-structure)
3. [CLI Architecture](#3-cli-architecture)
4. [Configuration System](#4-configuration-system)
5. [Session Management](#5-session-management)
6. [Provider System](#6-provider-system)
7. [Tool System](#7-tool-system)
8. [Tool Policy System](#8-tool-policy-system)
9. [MCP Integration](#9-mcp-integration)
10. [Audio Features](#10-audio-features)
11. [Mobile UI](#11-mobile-ui)
12. [Web UI](#12-web-ui)
13. [Build System](#13-build-system)
14. [Models API](#14-models-api)

---

## 1. Project Overview

Zop enables users to interact with AI models from multiple providers through a unified command-line interface. It supports:

- **Multi-provider support**: OpenAI, Anthropic Claude, Google Gemini, OpenRouter, Ollama
- **Interactive mode**: Persistent chat sessions with history navigation
- **Voice I/O**: Speech-to-text input and text-to-speech output
- **Tool calling**: Execute shell commands and MCP tools
- **Session persistence**: Save and resume conversations across invocations
- **Mobile interface**: Android/Fyne app for voice interaction

---

## 2. Project Structure

```
cmd/
├── zop/main.go           # CLI entry point
└── zop-mobile/main.go    # Mobile app entry point

internal/
├── app/
│   ├── controller.go     # Core controller (CLI, mobile, web UI)
│   ├── runtime.go        # Provider/tool runtime wiring
│   ├── prompt.go         # Prompt template system
│   ├── transcript.go     # Transcript persistence helpers
│   └── session_namer.go  # Auto-session naming
├── chat/
│   └── session.go        # Session management + storage
├── cli/
│   ├── root.go           # Main CLI logic
│   ├── chat.go           # Chat subcommands
│   ├── config.go         # Config subcommands
│   ├── mcp.go            # MCP server helpers
│   ├── models_cache.go   # Cached provider model lists
│   ├── errors.go         # Usage/runtime error handling
│   ├── tty.go            # Terminal detection
│   ├── version.go        # Version command
│   └── web.go            # `zop web` subcommand
├── config/
│   ├── config.go         # TOML config loading/saving/validation
│   └── configs/
│       └── default.toml  # Default config template
├── mcp/
│   └── mcp.go            # MCP client implementation
├── provider/
│   ├── provider.go       # Provider interface + engine dispatch
│   ├── openai.go         # OpenAI-compatible engines (openai, openrouter, ollama)
│   ├── anthropic.go      # Anthropic Claude
│   ├── google.go         # Google Gemini
│   └── http.go           # Shared HTTP/SSE client plumbing
├── tool/
│   ├── tool.go           # Tool registry + run_command
│   └── policy.go         # Security policies
├── whisper/
│   ├── whisper_cgo.go    # Whisper.cpp C binding
│   ├── whisper_stub.go   # Stub when disabled
│   └── audio_helpers.go  # Audio capture
├── tts/
│   ├── tts.go            # TTS interface
│   ├── tts_cgo.go        # Sherpa-ONNX C binding
│   ├── tts_stub.go       # Stub when disabled
│   ├── audio.go          # Audio playback
│   └── text_utils.go     # Text sanitization
├── mobileui/
│   ├── ui.go             # Fyne mobile UI
│   ├── entry.go          # Input/transcript widgets
│   └── settings.go       # Mobile settings UI
└── webui/                # Web UI HTTP server and API
    ├── server.go         # HTTP server, lifecycle
    ├── routes.go         # Route table + health/auth/log endpoints
    ├── middleware.go     # Logging + panic recovery
    ├── auth.go           # Single-user store + bcrypt + cookie sessions
    ├── controllers.go    # Per-login-session controller registry
    ├── chat.go           # Chat API (messages, send, agent/provider/model switch)
    ├── config_api.go     # Full config editor GET/SAVE
    ├── sessions.go       # Session/folder management API
    ├── settings.go       # Settings, tools toggle endpoints
    ├── tts.go            # Server-side TTS status/stream endpoints
    ├── logger.go         # Circular log buffer + stderr capture
    ├── provider_models.go # Persistent provider model store
    ├── transcribe.go     # MediaRecorder audio -> whisper STT
    └── static/
        ├── index.html    # SPA markup
        ├── app.css       # Dark/light theme, responsive layout
        ├── app-lib.js    # Pure frontend helpers (unit tested by node --test)
        ├── app-core.js   # Status bar, theme, chat state, SSE loop
        ├── app-sessions.js # Sidebar, folders, session actions
        ├── app-settings.js # Settings dialog and config editors
        ├── app-tts.js    # Speech playback and controls
        ├── app-auth.js   # Login, password change, app bootstrap
        └── app.js        # DOM wiring and module init
```

Tests live next to the code as `*_test.go`; frontend unit tests live in
`internal/webui/jstests/` and run with `make test-js` (see [TESTING.md](TESTING.md)).

---

## 3. CLI Architecture

### 3.1 Global Flags

| Flag | Short | Description |
|------|-------|-------------|
| `--config` | `-C` | Config file path (default: `~/.config/zop/config.toml`) |
| `--agent` | `-a` | Agent name to use (default: "default") |
| `--verbose` | `-v` | Enable verbose output |
| `--debug` | `-d` | Enable debug diagnostics |
| `--no-tools` | `-T` | Disable tool calling |

### 3.2 Completion Flags

| Flag | Short | Description |
|------|-------|-------------|
| `--chat` | `-c` | Named chat session |
| `--resume` | `-r` | Resume previous session |
| `--prompt` | `-p` | Prompt to send |
| `--system` | `-S` | System prompt override |
| `--interactive` | `-i` | Interactive chat mode |
| `--no-stream` | | Disable streaming output (streaming enabled by default) |
| `--voice` | `-V` | Voice input (requires whisper) |
| `--voice-manual` | | Disable silence auto-stop |
| `--tts` | `-t` | Voice output (requires tts) |
| `--tts-speed` | | Speech speed multiplier |
| `--tts-delay` | | Safety delay in ms |
| `--tts-model` | | TTS model name |
| `--wake-word` | | Wake word for hands-free |
| `--stop-word` | | Stop word to exit wake mode |

### 3.3 Subcommands

**`zop config`** - Configuration management:
- `show` - Print resolved configuration
- `list [section]` - List config entries
- `get <key>` - Get specific value
- `set <key> <value>` - Set value
- `unset <key>` - Remove value
- `remove <section>` - Remove entire section
- `edit` - Open in `$EDITOR`
- `path` - Print config path

**`zop chat`** - Session management:
- `list` - List all sessions
- `show <session>` - Show session messages
- `delete <session>` - Delete session

**`zop version`** - Print version info

### 3.4 Command Flow

```
Execute(os.Args)
  └── newRootCmd()
        └── runCompletion()
              ├── Load config (TOML)
              ├── Resolve agent/provider/model
              ├── Build provider
              ├── Initialize tools (run_command + MCP)
              ├── Initialize voice I/O if enabled
              ├── Build messages (system prompts, ZOP.md)
              ├── Load/create session
              └── sendPrompt() loop
                    ├── Call provider.Complete()
                    ├── Execute tool calls
                    ├── Save session
                    ├── Speak response if TTS
                    └── Handle context overflow
```

---

## 4. Configuration System

### 4.1 Config File

**Location**: `~/.config/zop/config.toml` (default)

**Format**: TOML

### 4.2 Config Structure

```toml
[agents.<name>]
provider = "openai"        # Provider name
model = "gpt4o"           # Model name (entry under [models])
system_prompt = "..."      # System prompt override
disable_tools = false     # Disable tool calling
stream = true             # Enable streaming (default: true, use false to disable)

[providers.<name>]
# engine is the backend: "openai", "openrouter", "ollama", "anthropic",
# "google", "azure". If omitted, defaults to the provider name itself.
engine = "openai"
api_key_env = "OPENAI_API_KEY"  # Environment variable for API key
base_url = ""                   # Override API endpoint (e.g. for Ollama, LM Studio, Azure)
api_version = ""               # API version (e.g. for Azure OpenAI)

[models.<name>]
model_id = "gpt-4o"        # Provider-specific model ID (glob or regex pattern)
max_tokens = 4096           # Max response tokens
temperature = 1.0           # Sampling temperature
top_p = 1.0                 # Nucleus sampling
system_prompt = "..."        # Model-specific system prompt

[mcp_servers.<name>]
url = "http://localhost:8080"  # SSE transport
# OR
command = "npx"                # Stdio transport
args = ["-y", "@modelcontextprotocol/server-filesystem"]

[tool_policy]
allow_all = false            # true = allow every tool (deny_list still wins)
allow_list = []              # Allowed calls; empty without allow_all = nothing allowed
deny_list = []               # Denied commands (checked first, always wins)
allow_tags = []              # Tags to allow
deny_tags = []               # Tags to deny

[prompt_templates]
allowed_env = []             # Environment variables templates may read

[tts]
model_url = "..."            # Model download URL
model_name = "..."            # Local model name
piper_model = "..."          # ONNX model file
provider = "cpu"              # cpu, cuda, coreml
chunk_size = 50              # Approx tokens per chunk
sanitize_markdown = true      # Strip markdown
speed = 1.0                  # Speech speed
safety_delay_ms = 100         # Delay after speaking
```

### 4.3 Configuration Hierarchy

**System prompt priority**:
1. CLI `-S` flag
2. Agent `system_prompt`
3. Agent `system_prompt_file`
4. Agent `system_prompt_template`
5. Model `system_prompt`
6. Model `system_prompt_file`
7. Model `system_prompt_template`

**Agent resolution**:
1. CLI `-a` flag
2. Default agent named "default"

### 4.4 Prompt Templating

`zop` uses Go [`text/template`](https://pkg.go.dev/text/template) for dynamic prompt generation.

#### Template Data

```go
type TemplateData struct {
    Input  string           // User's input text
    Config *config.Config   // Full configuration
    Agent  config.AgentConfig
    Model  config.ModelConfig
    Env    map[string]string // Variables listed in prompt_templates.allowed_env
}
```

#### Template Functions

| Function | Signature | Description |
|----------|-----------|-------------|
| `now` | `func() time.Time` | Current timestamp |
| `date` | `func() string` | Current date (2006-01-02) |
| `time` | `func() string` | Current time (15:04:05) |
| `upper` | `func(string) string` | Uppercase |
| `lower` | `func(string) string` | Lowercase |
| `trim` | `func(string) string` | Trim whitespace |
| `indent` | `func(int, string) string` | Indent lines by n spaces |

#### Configuration Options

Agents and models can specify prompts via:

| Option | Description |
|--------|-------------|
| `system_prompt` | Inline prompt string |
| `system_prompt_file` | Path to file containing prompt |
| `system_prompt_template` | Name of template in `[templates]` section |
| `prompt` | Inline user prompt template |
| `prompt_file` | Path to file containing user prompt |
| `prompt_template` | Name of user template in `[templates]` section |

#### Template Resolution

**System prompt resolution order**:
```
CLI -S flag
→ Agent system_prompt
→ Agent system_prompt_file  
→ Agent system_prompt_template
→ Model system_prompt
→ Model system_prompt_file
→ Model system_prompt_template
```

**User prompt resolution order**:
```
Agent prompt
→ Agent prompt_file
→ Agent prompt_template
```

#### Named Templates

Reusable templates can be defined in `[templates.<name>]`:

```toml
[templates.expert]
system_prompt = "You are an expert in {{.Model.ModelID}}."
prompt = "User asked: {{.Input}}"
```

---

## 5. Session Management

### 5.1 Storage

**CLI location**: OS cache directory
- Linux/macOS: `~/.cache/zop/sessions/`
- Windows: `%LOCALAPPDATA%\zop\sessions\`

The web UI stores its own sessions under `<config dir>/sessions/<account>/`
(see §12.8).

### 5.2 Session Files

Each session has two files:

| File | Format | Contents |
|------|--------|----------|
| `<name>.json` | JSONL | Chat history (one message per line) |
| `<name>.meta.json` | JSON | Session metadata |

### 5.3 Session Metadata Schema

```json
{
  "session_id": "auto-default-20260402-123456-abcd",
  "agent": "default",
  "config_file": "",
  "verbose": true,
  "debug": false,
  "no_tools": false,
  "no_stream": false,
  "voice": false,
  "voice_manual": false,
  "tts": true,
  "tts_speed": 1.0,
  "tts_delay": 100,
  "tts_model": "",
  "wake_word": "hey assistant",
  "stop_word": "",
  "system": "",
  "interactive": true
}
```

### 5.4 Auto-Session Naming

Interactive mode without `--chat` creates auto-sessions:

```
auto-<agent>-<timestamp>-<random>
```

Example: `auto-local-fast-20260402-232742-df48`

### 5.5 Session Lifecycle

1. **Start interactive session**: `zop -i`
   - New session created with unique name
   - All options saved to metadata on exit

2. **Exit session** (Ctrl+C or EOF):
   - Session saved with all messages
   - Metadata saved with all CLI options
   - Resume command printed to stdout

3. **Resume session**: `zop --resume <session-id>`
   - History loaded
   - Options restored from metadata
   - Interactive mode enabled
   - Arrow-up shows previous prompts

### 5.6 Context Overflow Handling

When provider returns context limit error:
1. New session created with `-cont` suffix
2. System prompts reset
3. User notified of context window hit

---

## 6. Provider System

### 6.1 Provider Interface

```go
type Provider interface {
    Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error)
    Name() string
}

type CompletionRequest struct {
    Messages   []Message
    Model      ModelConfig
    Stream     bool
    StreamFunc func(chunk string)
    Tools      []Tool
}

type CompletionResponse struct {
    Content   string
    ToolCalls []ToolCall
}
```

### 6.2 Supported Providers

| Provider | Implementation | API |
|----------|---------------|-----|
| `openai` | `openai.go` | OpenAI Chat Completions |
| `openrouter` | `openai.go` | OpenAI-compatible |
| `ollama` | `openai.go` | OpenAI-compatible |
| `azure` | `provider.go` + `openai.go` | Azure OpenAI deployments |
| `anthropic` | `anthropic.go` | Anthropic Messages API |
| `google` | `google.go` | Google Generative Language |

### 6.3 OpenAI-Compatible Providers

Uses shared HTTP/SSE plumbing (`http.go`) for chat completions and the
`go-openai` client only for model listing:
- Handles OpenAI, OpenRouter, Ollama, and Azure
- Supports streaming and tool calls
- Azure uses deployment-path URLs, `api-key` auth and an `api-version` query

### 6.4 Anthropic

Direct HTTP implementation:
- Uses Messages API (not Completions)
- Tool calls via `tool_use` format
- System prompt via `system` field

### 6.5 Google Gemini

Direct HTTP implementation:
- Uses `generateContent` endpoint
- Tools via `function_declarations`
- Specific content/parts format

---

## 7. Tool System

### 7.1 Registry

```go
type Registry struct {
    tools map[string]Definition
}

func (r *Registry) Register(tool Definition)
func (r *Registry) Get(name string) (Definition, bool)
func (r *Registry) List() []provider.Tool
```

### 7.2 Definition Interface

```go
type Definition interface {
    Name() string
    Description() string
    Parameters() interface{}  // JSON Schema
    Execute(ctx context.Context, args string) (string, error)
}
```

### 7.3 Built-in Tools

**run_command**: Execute shell commands

```json
{
  "name": "run_command",
  "description": "Execute a shell command on the local system",
  "parameters": {
    "type": "object",
    "properties": {
      "command": {"type": "string"}
    }
  }
}
```

### 7.4 Tool Call Flow

```
1. Provider returns ToolCalls in response
2. For each tool call:
   a. Get tool from registry
   b. Execute with JSON arguments
   c. Add tool result as "tool" role message
3. Continue completion until no more tool calls
```

---

## 8. Tool Policy System

### 8.1 Policy Structure

```go
type ToolPolicy struct {
    AllowList []ToolEntry  // Must match at least one (unless AllowAll)
    DenyList  []ToolEntry  // Always rejected (checked first)
    AllowTags []string     // Entry must have matching tag
    DenyTags  []string     // Entry rejected if has tag
    AllowAll  bool         // Allow every tool; DenyList still wins
}

type ToolEntry struct {
    Tool       string    // Tool name (default: run_command)
    Exact      []string  // Exact command match
    Regex      string    // Regex pattern on full command
    RegexArray []string  // Regex per argument
    Tags       []string  // Label tags
}
```

### 8.2 Policy Evaluation

1. **DenyList checked first** - Rejects immediately if matched
2. **AllowAll** - If true, permits everything else
3. **AllowTags filter** - If set, entry must have matching tag
4. **DenyTags filter** - Rejects if entry has denied tag
5. **AllowList** - Passes if matches any entry; an empty list allows nothing

### 8.3 Matching Rules

**run_command** (command argument):
- `Exact`: Array of strings to match exactly
- `Regex`: Pattern on entire command string
- `RegexArray`: One pattern per argument position

**MCP tools** (JSON args):
- `Regex`: Pattern on raw JSON string

---

## 9. MCP Integration

### 9.1 Client Types

| Transport | Configuration | Use Case |
|-----------|---------------|----------|
| Stdio | `command` + `args` | Local MCP servers |
| SSE | `url` | Remote MCP servers |

### 9.2 MCP Tool Flow

```
1. Parse MCP server config
2. Create MCP client (Stdio or SSE)
3. Initialize with protocol version
4. List tools via tools/list
5. Wrap each MCP tool in ToolWrapper
6. Register in tool registry
7. Execute via tools/call
```

### 9.3 Authorization

MCP tools are wrapped with a policy authorizer:
- Checks tool_policy rules
- Supports regex on JSON arguments
- Tag-based filtering

---

## 10. Audio Features

### 10.1 Voice Input (Whisper)

**Implementation**: whisper.cpp via CGO

**Build tag**: `whisper`

#### Audio Capture

- Library: `github.com/gen2brain/malgo`
- Format: 16000 Hz, mono
- Voice Activity Detection (VAD) with adaptive threshold

#### VAD Parameters

| Parameter | Value |
|-----------|-------|
| Noise calibration | 400ms warmup |
| Speech threshold | 5dB SNR |
| Silence threshold | 2dB SNR |
| Hangover | 220ms |
| Max duration | 30 seconds |

#### Recording Modes

- **Automatic**: Stops on silence detection
- **Manual**: `--voice-manual` requires Ctrl-D

#### Model Management

- Default: `ggml-base.en.bin`
- Auto-download from HuggingFace if missing
- Override: `ZOP_WHISPER_MODEL` env var

### 10.2 Voice Output (TTS)

**Implementation**: Sherpa-ONNX via CGO

**Build tag**: `tts`

#### Audio Generation

- Default model: vits-piper-en_US-amy-low
- Configurable speed, chunk size
- Markdown sanitization (strips code blocks, links)

#### Audio Playback

- Library: `gen2brain/malgo`
- Queued playback with completion wait
- 100ms buffer drain to prevent mic pickup

#### Model Management

- Auto-download as tar.bz2 if missing
- Override: `ZOP_TTS_MODEL` env var

---

## 11. Mobile UI

### 11.1 Platform

- Framework: Fyne (fyne.io)
- Entry: `cmd/zop-mobile/main.go`
- Build tags: `fyne`, `android`

### 11.2 Features

- Chat interface with transcript
- Text input with submit
- Voice recording button
- TTS toggle and Tools toggle
- Agent selector and session picker
- Config editor
- Copy/clear transcript

### 11.3 Architecture

Uses shared `Controller` from `internal/app`:
- Async prompt processing
- Callback-based streaming
- Fyne widgets for UI

---

## 12. Web UI

### 12.1 Overview

The Web UI provides a ChatGPT-like browser interface for zop. It is a single-page application (SPA) served by an embedded Go HTTP server. It supports session management, real-time chat via Server-Sent Events (SSE), provider/model discovery, a comprehensive settings editor, speech-to-text via backend transcription, and text-to-speech via the browser.

**The web view is single-user** (ding-e8b888a0): exactly one account logs in. Several browsers or tabs can be logged in at the same time, and each login has its own controller, but they all act as that one account. See §12.3.

**Design goals**:
- Work on Chrome and Firefox, on Linux, Windows, macOS, iOS, and Android.
- Use the oldest, simplest methods to retain backwards compatibility.
- Support mobile and desktop views.
- Support dark mode and light mode (default based on system setting).
- Unify look and functionality with the Android (Fyne) app where possible.

### 12.2 Architecture

```
Browser (SPA)
    │
    ▼
HTTP Server (internal/webui/server.go)
    ├── Static file handler (embedded HTML/CSS/JS via go:embed)
    ├── Middleware stack: recover → logging (status code + duration) → auth
    ├── API handlers (JSON + SSE)
    ├── Per-session Controller map (lazy init, invalidated on config save)
    ├── FolderStore (session → folder mappings)
    ├── ProviderModelsStore (discovered models per provider)
    └── LogManager (circular buffer + optional log file)
```

**Key packages**:

| File | Purpose |
|------|---------|
| `internal/webui/server.go` | HTTP server and lifecycle |
| `internal/webui/routes.go` | Route table, health/auth-check/log endpoints |
| `internal/webui/middleware.go` | Request logging, panic recovery, SSE flushing |
| `internal/webui/auth.go` | UserStore with bcrypt + secure cookie sessions |
| `internal/webui/controllers.go` | Per-login-session controller registry |
| `internal/webui/chat.go` | Chat endpoints, agent/provider/model switching |
| `internal/webui/config_api.go` | Full config editor (GET /api/config/full, POST /api/config/save) |
| `internal/webui/sessions.go` | Session/folder CRUD API |
| `internal/webui/settings.go` | Settings and tools toggle |
| `internal/webui/tts.go` | Server-side TTS status and audio streaming |
| `internal/webui/logger.go` | CircularBuffer + LogManager (stderr capture) |
| `internal/webui/provider_models.go` | JSON-backed persistent model store |
| `internal/webui/transcribe.go` | Audio upload → ffmpeg → whisper STT |
| `internal/cli/web.go` | `zop web` CLI subcommand (`--addr`, `--log-file`) |

### 12.3 Authentication (single-user model)

The web view has ONE account. There is no API, CLI command or UI to create,
list, switch between, or delete accounts.

- **UserStore**: JSON file holding the account's bcrypt-hashed password (`~/.config/zop/web_users.json`)
- **Bootstrap account**: `admin` created automatically when the file holds no account. Its
  random password is printed ONCE to the operator's terminal (`zop web` stderr) and never
  logged, because `GET /api/logs` serves the log to the logged-in account. The account is
  flagged `must_change_password` until a real password is set.
- **Login**: `POST /api/login` with `{username, password}`. Only the active account
  authenticates; any other username fails with 401.
- **Password change**: `POST /api/password` with `{current_password, new_password}`
  (minimum 8 characters). It invalidates every session of the account, including the
  caller's, so a stolen cookie does not survive a rotation. The first-login password change
  uses this same endpoint; until it happens every other `/api/*` route answers 403.
- **Sessions**: 32-byte random tokens stored in `HttpOnly`, `Secure`, `SameSite=Lax` cookies
  with 2-week expiry. A login session is per browser, not per account.
- **Rate limiting**: a wrong password is counted per `username|client IP`; 5 consecutive
  failures lock that key out for 15 minutes and further attempts get 429. The client IP comes
  from the TCP peer unless `ZOP_TRUST_PROXY=1`, because `X-Forwarded-For` is attacker-controlled.
- **Body caps**: every `/api/` request body is capped before the auth check (1 MiB, 4 MiB for
  `/api/config/save`), so an unauthenticated `POST /api/login` cannot stream a huge body into
  memory.
- **Middleware**: Protects all `/api/*` routes except `/api/health`, `/api/login`, `/api/logout`
- **Logout**: POST to `/api/logout` clears the cookie, ends the session and releases the
  session's controller. A GET must not log out (SameSite=Lax sends the cookie on a top-level
  navigation, so any link could).

**Existing multi-account files.** An older `web_users.json` may hold several accounts. It keeps
working: the account named `admin` is the active one (when there is no `admin`, the first account
in the file is used), and the remaining accounts are ignored — they cannot log in, and their
entries are kept unchanged in the file, also when the password is changed. A startup notice
names the ignored accounts. Remove them from the file by hand if they are unwanted.

### 12.4 Frontend

A vanilla JavaScript SPA with no external build step or framework dependencies.

| File | Purpose |
|------|---------|
| `static/index.html` | Single-page markup |
| `static/app.css` | CSS custom properties for dark/light mode, responsive layout |
| `static/app-lib.js` | Pure helpers: HTML escaping, markdown rendering, speech segmentation, SSE line parser, `populateSelect` (unit tested) |
| `static/app-core.js` | Status bar/errors, theme, log modal, chat state and SSE loop |
| `static/app-sessions.js` | Sidebar, folders, rename, new chat |
| `static/app-settings.js` | Settings dialog and config editors |
| `static/app-tts.js` | Server TTS status, streaming synthesis, audio playback |
| `static/app-auth.js` | Login, password change, app bootstrap |
| `static/app.js` | DOM element collection, module init (wiring only) |

**Layout**:
- **Login screen**: Centered form, auto-redirects if session cookie is valid
- **Sidebar** (260px, collapsible on mobile): Chat sessions nested in folders, new chat button, new folder button, settings/theme/logout buttons
- **Chat area**: Status bar, chat header (editable title + provider/agent/model selectors), message list, input area
- **Settings modal**: 8-tab config editor with save action
- **Log viewer modal**: Terminal-style output polling `/api/logs` every 2 seconds

**Theme system**:
- CSS custom properties (`:root` variables for colors)
- `data-theme="dark"` / `data-theme="light"` on `<html>`
- `prefers-color-scheme: dark` media query as default fallback
- Theme preference persisted in `localStorage`

**Responsive behavior**:
- Desktop: Fixed sidebar + flexible chat area
- Mobile (`max-width: 768px`): Sidebar fixed off-screen, hamburger menu toggles it

### 12.5 API Endpoints

| Method | Endpoint | Auth | Description |
|--------|----------|------|-------------|
| GET | `/api/health` | No | Health check |
| POST | `/api/login` | No | Authenticate, set session cookie |
| POST | `/api/logout` | No | Clear session cookie |
| GET | `/api/auth/check` | Yes | Report whether the cookie is valid and if a password change is required |
| POST | `/api/password` | Yes | Change the account password (invalidates all sessions) |
| GET | `/api/config` | Yes | List agents, active agent, providers, current provider/model |
| POST | `/api/agent/switch` | Yes | Switch active agent (reloads controller) |
| POST | `/api/provider/switch` | Yes | Switch provider (persists to config) |
| POST | `/api/model/switch` | Yes | Switch model (persists to config) |
| GET | `/api/models` | Yes | List models from current provider |
| GET | `/api/providers/{name}/models` | Yes | Get cached models for a provider |
| POST | `/api/providers/{name}/models` | Yes | Discover models from provider API + persist |
| GET | `/api/chat/messages` | Yes | Get current session messages |
| POST | `/api/chat/clear` | Yes | Reset to fresh default session (no delete) |
| POST | `/api/chat/send` | Yes | Send prompt, returns SSE stream |
| GET | `/api/sessions` | Yes | List sessions grouped by folder |
| POST | `/api/sessions` | Yes | Create/switch to a session |
| POST | `/api/sessions/{name}/switch` | Yes | Switch to existing session |
| POST | `/api/sessions/{name}/rename` | Yes | Rename a session file |
| POST | `/api/sessions/{name}/move` | Yes | Move session to a folder |
| DELETE | `/api/sessions/{name}` | Yes | Delete a session |
| GET | `/api/folders` | Yes | List folders |
| POST | `/api/folders` | Yes | Create a folder |
| DELETE | `/api/folders/{name}` | Yes | Delete a folder |
| GET | `/api/settings` | Yes | Get tools state and active agent |
| POST | `/api/tools/toggle` | Yes | Enable/disable tool calling (persists to config) |
| GET | `/api/tts/status` | Yes | Server TTS availability and voice settings |
| POST | `/api/tts/stream` | Yes | Synthesize text, return OGG/Opus audio |
| GET | `/api/config/full` | Yes | Full serialized config for editor |
| POST | `/api/config/save` | Yes | Save config (invalidates cached controller) |
| GET | `/api/logs` | Yes | Get captured log output |
| POST | `/api/transcribe` | Yes | Upload audio, return transcribed text |

### 12.6 Chat Streaming

**Protocol**: Server-Sent Events (SSE)

**Request**:
```http
POST /api/chat/send
Content-Type: application/json

{"prompt": "Hello!"}
```

**Response** (streaming):
```
event: chunk
data: Hello

event: chunk
data: there

event: done
data:
```

Events:
- `chunk` — Partial response text
- `error` — Error message
- `done` — Stream complete (empty payload)

**Implementation notes**:
- `newSSEWriter` requires the `http.ResponseWriter` to implement `http.Flusher`.
- The logging middleware wraps responses in `responseRecorder`, which now implements `http.Flusher` by delegating `Flush()` to the underlying writer.
- The frontend uses `fetch()` with `AbortController` to allow cancellation (stop button + Escape key).

### 12.7 Per-Session Controller Management

Each authenticated login session gets its own `app.Controller` instance:

```
controllers map[string]*userController  // keyed by session cookie value
```

- **Lazy initialization**: Created on first API request for a valid session cookie.
- **Scope**: The map is keyed by the session cookie, not by the account name. Two tabs of the
  same account get two controllers that share the account's session directory and config file.
  A build in progress is single-flighted per token, so the SPA's parallel boot requests load
  one controller, not five.
- **Invalidation**: When config is saved via `/api/config/save`, every cached controller is
  dropped and closed (tearing down MCP children and TTS engines). The next request creates a
  fresh controller with the updated config.

### 12.8 Session and Folder Management

**Storage locations**:
- Session files: `<config dir>/sessions/<account>/<name>.json` (JSONL, one message per line)
- Folder mappings: `~/.config/zop/web_folders.json`

The session directory and the folder keys carry the account name (`admin/<session>`).
That layout is unchanged from the multi-account days: it costs nothing for one account and
keeps existing session directories and folder files loading (ding-e8b888a0).

**Session naming**:
- Base name provided by user (e.g. `"my-chat"`)
- Full session name: `<base>-<agent>` (e.g. `"my-chat-default"`)
- The `sessionNameLocked()` function checks if the base already ends with the agent suffix to avoid double-appending.

**Key operations**:
- `SwitchSession(name)` — switches to a different session without deleting the current one.
- `ResetSession()` — resets to a fresh default session (used by "New chat"), does NOT delete any files.
- `RenameSession(old, new)` — copies messages from old to new, deletes old, updates current session base if needed.
- `DeleteSession(name)` — deletes a session file, tolerates "does not exist".

**FolderStore** (`internal/webui/sessions.go`):
- JSON-backed `map[string]string` (session → folder)
- Thread-safe with mutex
- Methods: `GetFolder`, `SetFolder`, `ListFolders`, `DeleteFolder`, `RenameFolder`, `ListByFolder`

**Frontend sidebar**:
- Sessions rendered grouped by folder
- Hovering a session reveals Move and Delete buttons
- Clicking a folder name toggles expand/collapse

### 12.9 Agent, Provider, and Model Selection

Three independent dropdowns in the chat header:

1. **Agent select** — Switches the active agent, reloads the controller with the agent's default provider and model.
2. **Provider select** — Switches the active provider for the current agent. Persists to config via `persistAgentField("provider", ...)`. Does NOT auto-load models.
3. **Model select** — Switches the active model. Persists to config via `persistAgentField("model", ...)`.

**Model discovery**:
- `GET /api/providers/{name}/models` returns cached models (5-minute TTL in-memory cache).
- `POST /api/providers/{name}/models` fetches from the provider API, marks each model with its `Provider` field, saves to `ProviderModelsStore`, and updates the cache.
- In the settings editor, each provider section has a "Load models" button that triggers the POST endpoint.

**ProviderModelsStore** (`internal/webui/provider_models.go`):
- JSON-backed store at `~/.config/zop/provider_models.json`
- Maps provider name → `[]provider.ModelInfo`
- Thread-safe with `changed` flag to avoid unnecessary writes

### 12.10 Config Editor (Settings)

A comprehensive in-browser config editor replaces hand-editing `config.toml`.

**GET /api/config/full** returns the full config serialized as nested maps:
- `agents` — provider, model, system_prompt, disable_tools, etc.
- `providers` — engine, api_key_env, base_url, api_version
- `models` — model_id, match_mode, max_tokens, temperature, top_p, top_k, repeat_penalty
- `templates` — system_prompt, prompt, aliases
- `mcp_servers` — url, command, args
- `tts` — model_url, provider, chunk_size, speed, etc.
- `tool_policy` — allow_all, allow_list, deny_list, allow_tags, deny_tags
- `disable_tools` — global boolean

**POST /api/config/save** writes the config back to disk:
- Uses `json.Decoder.UseNumber()` to preserve integer types (prevents `max_tokens` becoming `4096.0`).
- Recursively converts `json.Number` to `int64` or `float64`.
- Writes directly as TOML using `BurntSushi/toml` encoder (avoids round-trip issues with `RawConfig`).
- Drops and closes all cached controllers so every session rebuilds with the new config.

**Frontend**:
- 8 tabs: Tools, Agents, Providers, Models, Templates, TTS, MCP, Tool Policy
- Each tab uses `renderMapEditor()` for map-based sections (collapsible sections, add/delete entries, editable fields)
- Boolean fields rendered as checkboxes, numbers as number inputs, arrays as comma-separated strings
- Save button shows success/error status

### 12.11 Speech-to-Text (STT)

**Design decision**: Browser `SpeechRecognition` is not universally supported (especially Firefox without about:config changes). Instead, the frontend uses `MediaRecorder` to capture audio and sends it to a backend transcription endpoint.

**Frontend flow**:
1. User clicks microphone button → requests `getUserMedia({ audio: true })`
2. Records audio with `MediaRecorder` (preferred MIME type: `audio/webm`, fallback to `audio/mp4` or `audio/ogg`)
3. Click again (or `onstop`) → sends Blob as multipart form to `POST /api/transcribe`
4. Receives transcribed text and appends to input textarea

**Backend flow** (`internal/webui/transcribe.go`):
1. Receives multipart upload (20 MiB request cap), saves to temp file
2. Runs `ffmpeg` to convert to 16kHz mono PCM WAV
3. Parses WAV header to extract 16-bit PCM samples
4. Normalizes to `float32` in `[-1, 1)`
5. Calls `whisper.TranscribePCM()` (requires `whisper` build tag)
6. Returns JSON: `{"text": "..."}`

**Requirements**:
- `ffmpeg` must be available on PATH
- Binary must be built with `-tags whisper` (CGO required)

### 12.12 Text-to-Speech (TTS)

**Design decision**: TTS is synthesized server-side with the same Sherpa-ONNX
engine as the CLI (requires the `tts` build tag, a voice model and `ffmpeg`).
The browser streams the audio and plays it through the Web Audio API.

**Backend endpoints**:
- `GET /api/tts/status` reports `available`, `model_name`, `speed` and
  `prebuffer_ms` (the controller's TTS status).
- `POST /api/tts/stream` with `{"text": "..."}` synthesizes the text, encodes
  raw PCM to OGG/Opus with `ffmpeg`, and returns `audio/ogg` with an
  `X-TTS-Sample-Rate` header. It returns 503 when TTS is not compiled in or
  `ffmpeg` is missing.

**Frontend** (`static/app-tts.js`):
- On boot it calls `/api/tts/status` and hides the TTS controls when
  `available` is false.
- Splits text into sentence-sized segments (via `splitTextForSpeech`) and
  fetches segments sequentially while playing already-decoded audio through an
  `AudioContext`, so long replies start speaking quickly.
- **TTS button** next to the send button: reads the current input text aloud
- **Auto-read toggle**: when enabled, every assistant response is spoken
- **Per-message "Read aloud" button**: appears on every assistant message
- **Stop speech**: clicking the TTS button again, pressing Escape, or clicking
  the stop button aborts the current fetch and stops playback

### 12.13 Status Bar and Log Viewer

**Status bar** (above chat header):
- Shows current activity text (e.g. "Sending message to LLM...", "Recording audio...")
- Color-coded indicator dot: green (idle), amber (busy), red (error/recording)
- Clicking the status bar opens the log viewer modal

**Log capture** (`internal/webui/logger.go`):
- `CircularBuffer`: thread-safe 2MB byte buffer that overwrites old data
- `LogManager`: captures all `os.Stderr` output (including `log` package) via `os.Pipe()`
- Output is tee'd to: original stderr + circular buffer + optional log file
- `log.SetOutput(w)` redirects standard log output to the pipe

**CLI flags**:
- `--log-file <path>`: persist logs to disk

**Log viewer modal**:
- Dark terminal-style monospace output
- Polls `GET /api/logs` every 2 seconds
- Returns either last 1000 lines from file or full in-memory buffer

### 12.14 Middleware

**Request logging**:
- `loggingMiddleware` wraps responses in `responseRecorder` to capture status codes
- Logs: `[webui] <method> <path> <status> <duration>`
- `responseRecorder` implements `http.Flusher` so SSE streaming works through the middleware

**Panic recovery**:
- `recoverMiddleware` catches panics, logs them, and returns 500

**Auth middleware**:
- Reads session cookie, validates against `UserStore`
- Returns 401 for invalid/missing sessions on protected routes
- Public routes: `/api/health`, `/api/login`, `/api/logout`, static files

### 12.15 Running the Web UI

```bash
# Default: listen on 127.0.0.1:8080 (localhost only)
zop web

# Custom address
zop web --addr :3000

# With log file
zop web --log-file /var/log/zop/web.log
```

TTS availability comes from the build (`-tags tts`) and the `[tts]` config; the
web command has no TTS flag.

---

## 13. Build System

### 13.1 Build Tags

| Tag | Purpose | Requirements |
|-----|---------|--------------|
| `whisper` | Voice input | CGO, whisper.cpp |
| `tts` | Voice output | CGO, sherpa-onnx |
| `fyne` | Desktop UI | Fyne framework |
| `android` | Mobile UI | Fyne framework |

### 13.2 Makefile Targets

| Target | Description |
|--------|-------------|
| `make deps` | Download Go modules |
| `make build` | Build with whisper + tts |
| `make test` | Run the local full-stack test passes (Docker) |
| `make test-unit` | Run the Go unit suite in Docker |
| `make test-cli` | Run the CLI functional tests |
| `make test-js` | Run the web UI JS unit tests (`node --test`) |
| `make vet` | Run go vet |
| `make build-bin` | Release binary |
| `make android-apk` | Build Android APK |

### 13.3 Dependencies

| Package | Purpose |
|---------|---------|
| `spf13/cobra` | CLI framework |
| `BurntSushi/toml` | TOML parsing |
| `sashabaranov/go-openai` | OpenAI API |
| `mark3labs/mcp-go` | MCP client |
| `peterh/liner` | Line editing |
| `gen2brain/malgo` | Audio I/O |
| `fyne.io/fyne/v2` | Mobile UI |

---

## 14. Models API

This section documents how to query available models from each provider's API.

### 14.1 Model Listing Endpoints

| Provider | Endpoint | Auth Method | Documentation |
|----------|----------|--------------|----------------|
| OpenAI | `GET /v1/models` | Bearer token | https://platform.openai.com/docs/api-reference/models/list |
| Anthropic | `GET /v1/models` | API key + anthropic-version header | https://docs.anthropic.com/en/api/models-list |
| Google Gemini | `GET /v1beta/models` | API key (x-goog-api-key header or ?key=) | https://ai.google.dev/api/models |
| Ollama | `GET /api/tags` | None (local) | https://docs.ollama.com/api |
| OpenRouter | `GET /v1/models` | Bearer token | https://openrouter.ai/docs/api-reference/list-available-models |

### 14.2 OpenAI Models API

**Endpoint**: `GET https://api.openai.com/v1/models`

**Headers**:
```
Authorization: Bearer $OPENAI_API_KEY
```

**Response**:
```json
{
  "object": "list",
  "data": [
    {
      "id": "gpt-4o",
      "created": 1686935002,
      "object": "model",
      "owned_by": "openai"
    }
  ]
}
```

### 14.3 Anthropic Models API

**Endpoint**: `GET https://api.anthropic.com/v1/models`

**Headers**:
```
x-api-key: $ANTHROPIC_API_KEY
anthropic-version: 2023-06-01
```

**Response**:
```json
{
  "data": [
    {
      "id": "claude-opus-4-6",
      "type": "chat",
      "capabilities": {...},
      "supported": true,
      "created_at": "2025-01-01T00:00:00Z"
    }
  ],
  "first_id": "...",
  "last_id": "...",
  "has_more": false
}
```

### 14.4 Google Gemini Models API

**Endpoint**: `GET https://generativelanguage.googleapis.com/v1beta/models`

**Headers**:
```
x-goog-api-key: $GEMINI_API_KEY
```

Or query parameter: `?key=$GEMINI_API_KEY`

**Response**:
```json
{
  "models": [
    {
      "name": "models/gemini-2.5-flash",
      "version": "001",
      "displayName": "Gemini 2.5 Flash",
      "description": "Best price-performance model...",
      "inputModalities": ["text", "image"],
      "outputModalities": ["text"],
      "maximumTokenLimit": 1000000,
      "supportedGenerationMethods": ["generateContent", "countTokens"]
    }
  ],
  "nextPageToken": "..."
}
```

### 14.5 Ollama Models API

**Endpoint**: `GET http://localhost:11434/api/tags`

**Response**:
```json
{
  "models": [
    {
      "name": "llama3.2",
      "model": "llama3.2:latest",
      "size": 3826793472,
      "digest": "sha256:...",
      "details": {
        "parent_model": "",
        "format": "gguf",
        "family": "llama",
        "families": ["llama"],
        "parameter_size": "7B",
        "quantization_level": "Q4_K_M"
      }
    }
  ]
}
```

### 14.6 Use Cases

- **Model discovery**: List available models to validate model IDs
- **Dynamic model selection**: Match config `model_id` against available models
- **Provider migration**: Find equivalent models across providers

---

## Appendix: Quick Reference

### Start interactive session
```bash
zop -i
```

### Resume session
```bash
zop --resume <session-id>
```

### Use specific agent
```bash
zop -a claude "What is AI?"
```

### Enable voice I/O
```bash
zop -V -t -i
```

### List sessions
```bash
zop chat list
```

### Show session messages
```bash
zop chat show <session>
```

### Edit config
```bash
zop config edit
```
