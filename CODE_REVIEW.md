# zop — Full Code Review

Scope: all first-party code (`cmd/`, `internal/` excluding vendored `whisper.cpp`, `_lib`, `.fyne-fork`) plus the web frontend. ~13k lines of Go + `internal/webui/static/`. Findings were produced by parallel subsystem reviews and independently spot-verified against the source.

Severity legend: **C** = critical (security / data loss / core feature broken), **H** = high, **M** = medium, **L** = low.

---

## Critical

**C1. Zip Slip path traversal in TTS model extraction — arbitrary file write.**
`tts_cgo.go:369` (`extractTarBz2`): `target := filepath.Join(dest, header.Name)` with no containment check. A tar entry named `../../..//home/user/.bashrc` escapes the model dir. The archive comes from a user-configured URL fetched over plain HTTP (`http.Get`, tts_cgo.go:339) → malicious/MITM'd "model server" = arbitrary file write with the user's permissions.
*Fix:* reject entries where `filepath.Clean(filepath.Join(dest, name))` lacks the `dest` prefix; reject absolute names; prefer HTTPS.

**C2. Default `admin`/`admin` credentials + binds `0.0.0.0:8080`.**
`auth.go:60-70` auto-creates admin/admin on first run; `cli/web.go:23` defaults `--addr ":8080"` (all interfaces). Any fresh deployment is remotely accessible with well-known credentials. Once in, an attacker can read/write all chat history, overwrite config.toml via `POST /api/config/save`, and trigger tool calling → `RunCommandTool` shell execution.
*Fix:* bind 127.0.0.1 by default; generate+print a random password instead of admin/admin; force password change on first login; add login rate limiting (no limit exists today).

**C3. Web UI chat history never renders — JSON field mismatch.**
`provider.go:12-17`: `Message` has **no JSON tags**, so `/api/chat/messages` emits `{"Role":…,"Content":…}` while `app.js:895` reads `m.role`/`m.content` → both `undefined`; every restored message renders empty. History is lost on every reload/session switch.
*Fix:* add `json:"role"` / `json:"content"` tags (and audit other consumers of the endpoint).

---

## High

**H1. Anthropic tool calling broken on replay.** `anthropic.go:96-118`: tool results are sent as messages with `"role":"tool"`; the Messages API only accepts `user`/`assistant`. Every multi-turn request containing a tool result gets a 400. *Fix:* map `tool` → role `user` (and merge consecutive same-role messages).

**H2. Google tool calling broken on replay.** `google.go:88-106`: functionResponse parts sent with `"role":"function"`; Gemini v1beta accepts only `user`/`model`. Also `_ = json.Unmarshal(...)` silently drops malformed tool args/responses. *Fix:* role `user`; propagate unmarshal errors; skip contents with empty Parts.

**H3. OpenAI streaming drops all tool calls — and this is the default path.** `openai.go:186-213`: `streamCompletion` only accumulates `Delta.Content`; streamed `Delta.ToolCalls` fragments are discarded. The CLI streams by default (`root.go:536`) while passing tools in the same request → tool calling is broken by default for OpenAI/OpenRouter/Ollama. Bonus bug: `oaiReq.Stream = req.Stream` is set even when `StreamFunc == nil`, so the sync path sends `stream:true` through a non-streaming call. *Fix:* accumulate index-keyed tool-call deltas; only set Stream when actually streaming.

**H4. All web users share one session store (cross-user exposure).** Session dir derives from config path only (`controller.go:96-99`); username is just an initial session name. Any authenticated user can list/rename/delete/read any other user's transcripts. Same for the global `FolderStore` (`sessions.go`) — no ownership checks on move/delete/list. Usernames failing `chat.ValidateName` silently merge into one shared session. *Fix:* namespace sessions per user; enforce ownership server-side.

**H5. Log ring buffer corrupts after first wrap.** `logger.go:24-35`: once full, `c.size` is clamped to capacity, so `size % len(buf)` is always 0 and every byte overwrites `buf[0]`. After 2 MB of output, `/api/logs` returns garbage. *Fix:* track write pos and total separately.

**H6. Data races around shared controller/config state.**
- `SendPrompt` (`controller.go:526-533`) reads `c.cfg`/`c.agentName`/`c.modelConfig` without `c.mu` while `SetAgent`/`SetProviderByName`/`ReloadConfig` mutate them under lock — concurrent web requests race (run with `-race`).
- `chat.go:304-394`: handlers mutate the live `cfg.Models` map handed out by `Controller.Config()` with no synchronization.
- Two concurrent `SendPrompt`s snapshot/append/commit messages — last writer wins, one exchange silently dropped.
*Fix:* snapshot under lock / deep-copy before mutation; serialize sends per controller (409 if busy).

**H7. Leaked stdin-watcher goroutine breaks voice mode (and kills mobile voice entirely).** `whisper_cgo.go:206-213`: an unconditional goroutine reads `os.Stdin` forever, never stopped when recording ends by silence/max-duration. Consequences: (a) one leaked goroutine per recording, competing for stdin next time; (b) piped stdin EOF stops recording instantly; (c) on Android (stdin=/dev/null) `RecordAndTranscribe` returns "no audio captured" every time — mobile record button never works. *Fix:* scope the watcher to the capture window with cancellation.

**H8. WebUI concurrency/lifecycle problems.** Global `ctrlMu` held across `NewController` (which does provider `ListModels` network I/O and MCP connects) — one slow endpoint stalls every HTTP request (`chat.go:27-44`). Controllers are created per cookie but only destroyed on explicit logout; expired sessions leak controllers/TTS/MCP clients forever. `Server.Shutdown` is a no-op and doesn't own its `http.Server`. `Controller.Close` never closes MCP clients opened in `reloadProviderLocked`. *Fix:* create outside lock; real `http.Server.Shutdown` closing all controllers; close MCP clients; reap expired-session controllers.

**H9. `config.LoadRaw` fails on the shipped default config — mutating commands broken out of the box.** `RawConfig` is `map[string]map[string]map[string]interface{}`, but `configs/default.toml` contains `[tts] speed = 1.5` (a scalar under a section). Decoding fails, so `zop config get/set/unset/remove/list` (`cli/config.go:142-296`) and webui persistence helpers (`persistAgentField`, `persistAutoloadedModels`) error and silently no-op. No test covers LoadRaw against default.toml. *Fix:* decode into `map[string]interface{}` sections; add a regression test.

**H10. `Manager.List()` returns phantom sessions.** `session.go:229-242` matches any `*.json`, including `<name>.meta.json` metadata sidecars → sessions named `foo.meta` appear; consuming them then fails `ValidateName`. *Fix:* skip the `.meta.json` suffix.

---

## Medium

### Security & policy
- **M1. Tool policy deny rules trivially evaded / fail silent.** `policy.go:117,131,141`: `regexp.MatchString` errors ignored → typo'd deny rule silently inert. Deny regexes match the raw command string but execution goes through `sh -c` (`tool.go:107`) → `"true sudo rm -rf /"` defeats `^sudo`. `RunCommandTool.Execute` skips policy when `Policy == nil`, and `controller.go:122` registers exactly such an unpoliced instance (currently dead because `reloadProviderLocked` re-registers — reorder it and everything runs unchecked). *Fix:* precompile patterns loudly; enforce at exec point; deny-by-default on nil policy; delete dead registration.
- **M2. Non-atomic writes everywhere.** Session files (`session.go Save`), config (`WriteRaw`, webui `writeConfigMap`), auto-state — plain `os.WriteFile`. Crash mid-write truncates; since `Get()` aborts on the first bad JSONL line, one torn record makes a whole session unreadable. *Fix:* temp-file + `os.Rename` helper used everywhere.
- **M3. Transcribe upload cap illusory.** `transcribe.go:22`: `ParseMultipartForm(10<<20)` limits memory only; bodies spill to unlimited disk temp files. *Fix:* `http.MaxBytesReader`.
- **M4. Google API key in URL query string** (`google.go:123,216`) — leaks into logs/proxies. Use `x-goog-api-key` header.

### Provider correctness
- **M5. Anthropic:** `temperature`/`top_p` ignored; `max_tokens` serialized as 0 (no omitempty/validation) → API 400 unless configured; multiple system messages last-one-wins; no streaming at all; HTTP status codes never checked (proxy 502 HTML → "unmarshal" error).
- **M6. Google:** aggregates text/tool calls across *all* candidates (duplicates output with candidateCount>1); no streaming; same status-code issue.
- **M7. Ollama detection heuristic** misses `127.0.0.1:11434`, docker hostnames etc. (`openai.go:63-65`).
- **M8. Config has no cross-validation** — agent.provider references, empty model_id, missing templates all surface late as runtime errors. Add a `Validate()` pass.

### CLI / app
- **M9. Resume logic applied twice and out of order.** `meta.ConfigFile` applied after config already loaded (`root.go:126` vs `161-162`); the whole resume-metadata block at `root.go:461-510` duplicates work done at `129-195`. Resumed sessions run against a mix of two configs. Restructure: read metadata → load config → apply flags, once.
- **M10. System prompt grows every resume.** Saved history includes the previously merged system message; resume appends fresh template/ZOP.md/tools and `CombineSystemMessages` concatenates old+new. Each resume adds another full copy until context rollover. *Fix:* strip system-role messages from loaded history.
- **M11. `-p "@template"` drops templated system prompts.** `root.go:910-925` parses templates without the documented FuncMap (`date`, `now`, … live only in `app/prompt.go:76-84`) and swallows errors — `@expert`'s `{{date}}` system prompt silently vanishes. Share one template helper; warn on errors.
- **M12. Voice interactive mode never persists session metadata** — the voice loop has no normal exit path past the metadata save (`root.go:704-815`). Resumed voice sessions lose wake/stop-word/TTS settings.
- **M13. `ReloadConfig` speaker lifecycle**: closes old speaker before building the new one (failure leaves closed speaker installed); unconditionally rebuilds even when `WithTTS(false)`. `SetProviderByName` swaps provider but not agent/model/system prompt → web provider switcher uses old model config against new provider.
- **M14. Wrong error wrapped reading stdin** (`root.go:396`: wraps stale `err` instead of `rerr`).

### TTS / audio
- **M15. Chunking disabled by default, contradicting docs.** No default for `chunk_size` (commented out in default.toml), and `splitIntoChunks` returns the whole text when `chunkSize <= 0` → arbitrarily long single synthesis calls; combined with the hard-coded 100 s cap in `audio.go Wait()`, playback drain gives up mid-sentence (mic-feedback risk). Also `Wait()` can snapshot a replaced player and return early during sample-rate swaps (`tts_cgo.go:287-294` vs `175-181`).
- **M16. Interrupted TTS download permanently breaks install** — extracted in place, then the existence check passes forever (`tts_cgo.go:329,349`). Extract to temp dir + rename. Both downloaders use timeout-less `http.Get`.
- **M17. Byte-based chunk split can sever UTF-8 runes** (`text_utils.go:128`) → invalid UTF-8 into espeak-ng. Snap to rune boundaries. Concurrent `Speak` calls interleave chunks audibly (per-chunk locking); `Speak` after `Close` passes nil into C API.

### Web frontend
- **M18. SSE client mishandles events.** Each `data:` line processed independently with no newline join → newlines lost mid-text; `event:` line ignored → server error events rendered as assistant chat text while status says "Ready".
- **M19. Settings "Save Config" deletes data.** Agent editor omits `tool_policy`/`stream`; collect step rebuilds sections from rendered fields only → those settings erased from config.toml on every save. Tool-policy allow-list inputs are never read back.
- **M20. TTS speak() race** — overlapping unstoppable audio after abort; error paths wipe already-streamed message text (`textContent` overwrite); many fetches ignore `res.ok`; `POST /api/folders` is a persist-nothing echo; TTS stream failure returns empty 200.
- **M21. Missing JSON tags also affect `ToolCall`/`Tool`** — same class as C3; fix together.

---

## Low / cleanup

- Dead code: `m.ModelID = m.ModelID` (config.go:281); `UserStore.save()`; duplicated engine dispatch `New`/`NewProvider` (provider.go); unpoliced `RunCommandTool` registration (controller.go:122); duplicated env-default logic (controller.go:70-87 vs 810-823); duplicated resume block (root.go:461-510); dead audio_helpers functions; `Wrapping` set twice with different values (mobileui entry.go:39 vs ui.go:41); unused `fullText` threading and `GET /api/models` (frontend).
- UTF-8 unsafe truncation in `chat show` (`content[:77]` splits runes).
- Flag override inconsistency: `--tts-speed 0` ignored (truthiness check) while `--tts-delay` uses `Changed()`.
- Stringly-typed error matching `strings.Contains(err.Error(), "does not exist")` → sentinel errors.
- Nondeterministic tool order in prompts (map iteration in `Registry.List`).
- Unbounded `CombinedOutput()` capture in RunCommandTool (memory DoS).
- MCP client leaked when `Initialize` fails (`mcp.go:47-58`) — child process leak per failed start.
- `Delete` leaves orphaned `<name>.meta.json`; auto-state load-modify-save unsynchronized.
- `handleConfigFull` missing method check; empty allow-list marshals as `null`; missing cookies → 500 instead of 401; `Secure` cookie false behind TLS-terminating proxy; no login rate limiting.
- Whisper signal handling: SIGTERM swallowed (kill → minutes of inference), SIGINT unregistered despite comments claiming Ctrl-C support.
- Italic markdown regex mangles snake_case identifiers spoken aloud.
- Ignored `cmd.Flags().Set` errors throughout resume blocks.

---

## Architectural themes (fix these and whole bug classes disappear)

1. **Two parallel prompt pipelines.** `root.go`'s inline sendPrompt (~250 lines) and `app.Controller.SendPrompt` reimplement assembly/tool-loops/persistence with drifting semantics (M9-M11, H6 stem from this). Extract one shared engine.
2. **Fake multi-user web UI.** Per-cookie controllers over single-user global state (shared config file, shared session dir, global folder store) cause H4, M19-class persistence bugs, and races. Give Controller a scoped session root and a config-write lock.
3. **Ad hoc provider translation.** Each engine hand-rolls wire translation — where C3/H1/H2/H3/M5-M6 all live. Add golden-file round-trip tests per provider (request JSON, response parse). None exist today.
4. **Persistence hygiene.** One `atomicfile` helper (temp+rename, 0600, fsync) fixes M2 across sessions/config/auto-state; add locking to Manager.
5. **Policy enforcement too far from exec.** Move enforcement into the exec boundary; deny-by-default.
6. **Test gaps explain "lots of bugs".** Existing tests exercise happy paths only; none cover LoadRaw-vs-default.toml, provider wire formats, SSE payload shape vs JS expectations, or concurrent handler access (`-race`). The C3/H1/H3 bugs would each be caught by one integration test.

## Suggested fix order

1. C1, C2 (security) — small diffs, huge risk reduction.
2. C3 + M21 (JSON tags) — one-line fix restoring the entire web history feature.
3. H1/H2/H3 (provider protocol) + golden-file tests — makes tool calling actually work everywhere.
4. H5, H9, H10 (small logic bugs with outsized impact).
5. H6/H8 (locking + lifecycle) with a `-race` test pass.
6. M-cluster by subsystem; architectural refactors (themes 1-2) last, as they subsume several medium items.
