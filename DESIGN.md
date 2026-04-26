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
│   ├── controller.go      # Core controller for mobile UI
│   └── prompt.go         # Prompt template system
├── chat/
│   ├── session.go        # Session management
│   └── session_test.go   # Session tests
├── cli/
│   ├── root.go          # Main CLI logic
│   ├── chat.go          # Chat subcommands
│   ├── config.go        # Config subcommands
│   ├── version.go       # Version command
│   └── cli_test.go      # CLI tests
├── config/
│   └── config.go        # TOML config loading
├── mcp/
│   └── mcp.go           # MCP client implementation
├── provider/
│   ├── provider.go       # Provider interface
│   ├── openai.go        # OpenAI/OpenRouter/Ollama
│   ├── anthropic.go      # Anthropic Claude
│   └── google.go        # Google Gemini
├── tool/
│   ├── tool.go          # Tool registry
│   └── policy.go        # Security policies
├── whisper/
│   ├── whisper_cgo.go   # Whisper.cpp C binding
│   ├── whisper_stub.go  # Stub when disabled
│   └── audio_helpers.go # Audio capture
├── tts/
│   ├── tts.go           # TTS interface
│   ├── tts_cgo.go       # Sherpa-ONNX C binding
│   ├── tts_stub.go      # Stub when disabled
│   ├── audio.go         # Audio playback
│   └── text_utils.go    # Text sanitization
└── mobileui/
    └── ui.go            # Fyne mobile UI

internal/config/
├── configs/
│   └── default.toml     # Default config template
```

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
model = "gpt-4o"          # Model name
system_prompt = "..."      # System prompt override
disable_tools = false     # Disable tool calling
stream = true             # Enable streaming (default: true, use false to disable)

[providers.<name>]
# engine is the backend: "openai", "anthropic", "google"
# If omitted, defaults to the provider name itself.
# OpenAI-compatible backends use "openai".
engine = "openai"
api_key_env = "OPENAI_API_KEY"  # Environment variable for API key
base_url = ""                   # Override API endpoint (e.g. for Ollama, LM Studio, Azure)
api_version = ""               # API version (e.g. for Azure OpenAI)

[models.<name>]
id = "gpt-4o"              # Provider-specific model ID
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
allow_list = []              # Allowed commands
deny_list = []               # Denied commands
allow_tags = []              # Tags to allow
deny_tags = []               # Tags to deny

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
    Env    map[string]string // All environment variables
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

**Location**: OS cache directory
- Linux/macOS: `~/.cache/zop/sessions/`
- Windows: `%LOCALAPPDATA%\zop\sessions\`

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
| `anthropic` | `anthropic.go` | Anthropic Messages API |
| `google` | `google.go` | Google Generative Language |

### 6.3 OpenAI-Compatible Providers

Uses `github.com/sashabaranov/go-openai` library:
- Handles OpenAI, OpenRouter, Ollama
- Supports streaming
- Tool calls via `functions` parameter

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
    AllowList []ToolEntry  // Must match at least one
    DenyList  []ToolEntry  // Always rejected (checked first)
    AllowTags []string     // Entry must have matching tag
    DenyTags  []string     // Entry rejected if has tag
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
2. **AllowTags filter** - If set, entry must have matching tag
3. **DenyTags filter** - Rejects if entry has denied tag
4. **AllowList** - Passes if matches any entry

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
- TTS toggle
- Agent selector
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

The Web UI provides a ChatGPT-like browser interface for zop. It is a single-page application (SPA) served by an embedded Go HTTP server. The UI supports multiple concurrent users with per-user controller isolation, session management, real-time chat via Server-Sent Events (SSE), and optional text-to-speech.

### 12.2 Architecture

```
Browser (SPA)
    │
    ▼
HTTP Server (internal/webui/server.go)
    ├── Static file handler (embedded HTML/CSS/JS)
    ├── Auth middleware (cookie sessions)
    ├── API handlers (JSON + SSE)
    └── Per-user Controller map
```

**Key packages**:

| File | Purpose |
|------|---------|
| `internal/webui/server.go` | HTTP server, middleware, SSE writer |
| `internal/webui/auth.go` | UserStore with bcrypt + cookie sessions |
| `internal/webui/chat.go` | Chat endpoints (messages, send, clear) |
| `internal/webui/sessions.go` | Session/folder management |
| `internal/webui/settings.go` | Settings, tools toggle, TTS endpoints |
| `internal/cli/web.go` | `zop web` CLI subcommand |

### 12.3 Authentication

- **UserStore**: JSON file storing bcrypt-hashed passwords (`~/.config/zop/web_users.json`)
- **Default user**: `admin` / `admin` created automatically if no users exist
- **Sessions**: 32-byte random tokens stored in `HttpOnly` cookies with 2-week expiry
- **Middleware**: Protects all `/api/*` routes except `/api/health`, `/api/login`, `/api/logout`

### 12.4 Frontend

A vanilla JavaScript SPA with no external build step:

| File | Purpose |
|------|---------|
| `static/index.html` | Single-page markup |
| `static/app.css` | CSS custom properties for dark/light mode |
| `static/app.js` | Application logic |

**Features**:
- **Responsive layout**: Sidebar (260px) + chat area; sidebar slides on mobile
- **Dark/light mode**: CSS `data-theme` attribute + `prefers-color-scheme` fallback
- **Login screen**: Centered form, auto-redirects if session valid
- **Chat interface**: Scrollable messages, auto-resizing textarea, Enter to send
- **Session sidebar**: Sessions nested in folders, click to switch
- **Settings modal**: Tools toggle, TTS status display
- **Tools dropdown**: Quick tools toggle near input area
- **Speech-to-text**: Web Speech API (`webkitSpeechRecognition`)
- **Read aloud**: "Read aloud" button on each assistant message triggers server TTS

### 12.5 API Endpoints

| Method | Endpoint | Auth | Description |
|--------|----------|------|-------------|
| GET | `/api/health` | No | Health check |
| POST | `/api/login` | No | Authenticate, set session cookie |
| POST | `/api/logout` | No | Clear session cookie |
| GET | `/api/config` | Yes | List agents, active agent |
| POST | `/api/agent/switch` | Yes | Switch active agent |
| GET | `/api/models` | Yes | List available models from provider |
| GET | `/api/chat/messages` | Yes | Get current session messages |
| POST | `/api/chat/clear` | Yes | Clear current session |
| POST | `/api/chat/send` | Yes | Send prompt, returns SSE stream |
| GET | `/api/sessions` | Yes | List sessions with folder grouping |
| POST | `/api/sessions` | Yes | Create/switch to a session |
| POST | `/api/sessions/{name}/switch` | Yes | Switch to existing session |
| POST | `/api/sessions/{name}/rename` | Yes | Rename a session |
| DELETE | `/api/sessions/{name}` | Yes | Delete a session |
| GET | `/api/folders` | Yes | List folders |
| POST | `/api/folders` | Yes | Create folder (placeholder) |
| DELETE | `/api/folders/{name}` | Yes | Delete folder |
| GET | `/api/settings` | Yes | Get settings (tools, TTS config) |
| POST | `/api/tools/toggle` | Yes | Enable/disable tool calling |
| POST | `/api/tts` | Yes | Queue text for text-to-speech |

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
data: Hello

data: there

data: !

data: [done]
```

Events:
- `chunk` — Partial response text
- `error` — Error message
- `done` — Stream complete (empty payload)

### 12.7 Session and Folder Management

- **FolderStore**: JSON-backed mapping of session names to folder names (`~/.config/zop/web_folders.json`)
- **Sessions API** returns sessions grouped by folder:
  ```json
  {
    "sessions": ["sess1", "sess2"],
    "current": "sess1",
    "folders": [
      {"name": "Work", "sessions": ["sess1"]},
      {"name": "", "sessions": ["sess2"]}
    ]
  }
  ```
- **Per-user isolation**: Each user gets their own `app.Controller` instance keyed by session cookie

### 12.8 Text-to-Speech Integration

- Server-side TTS via `app.Controller.Speak()` (Sherpa-ONNX when built with `tts` tag)
- Client triggers TTS asynchronously with `POST /api/tts`
- Each assistant message has a "Read aloud" button
- TTS status shown in settings modal (provider, speed)

### 12.9 Running the Web UI

```bash
# Default: listen on :8080
zop web

# Custom address
zop web --addr :3000
```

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
| `make test` | Run test suite |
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
| OpenRouter | No list endpoint | - | Uses specific model lookup only |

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
