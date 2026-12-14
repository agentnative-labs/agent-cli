# Architecture

User-facing behaviour is in [README.md](../README.md); rationale is in [decisions.md](decisions.md).

## Packages

- `cmd/agent-cli`: `main.go` (dispatch, `run`, `agents`, `load`, `newSink`), `chat.go` (TUI start-up, session pick), `sessions.go`. Exit codes: 0, 1 error, 2 usage, 130 interrupted.
- `internal/agent`: `run.go` (`Run`, `loop`, `execute`, `runTool`), `load.go` (`Load`, catalog), `reload.go` (`Loader`, `Snapshot`), `definition.go` (`Definition`, `SystemPrompt`), `subagent.go`, `bridge.go` and `bridgechat.go` (Claude Code), `event.go`, `history.go` (`RepairHistory`), `images.go` (`imageMessage`).
- `internal/tool`: `Registry`, `Read`, `Write`, `Edit`, `Bash`; `reduce.go` and `spill.go` (bash output); `files.go` (path locks, atomic write); `image.go` (`ProcessImage`, `SniffImage`); `imagefile.go` (`SpillDir`, `SaveImage`, `IsImageFile`).
- `internal/clipboard`: `Reader`, `System` (macOS through `golang.design/x/clipboard`; a stub reporting `ErrUnsupported` elsewhere), `source` (copied files first, then image data).
- `internal/llm`: `Client.Stream`, `parseStream`, `image.go` (`Image`, `WithoutImages`, `wireMessages`). `internal/guard`: `Guard.Check`. `internal/config`: `Load`, `ResolveModel`; `overlay.go` (`config.local.yaml` merge), `profile.go` (`SelectProfile`, `SwitchProfile`, `ClearProfile`, `ActiveLine`, `ProfileSummary`, `Aliases`). `cmd/agent-cli/profile.go`: the `profile` command. `internal/session`: `Store`, `Recorder`. `internal/skill`: `Discover`. `internal/frontmatter`: `Split`.
- `internal/claudecode` and `internal/mcp`: the bridge process and its tool server. `internal/tui`: see [tui.md](tui.md). `internal/llmtest`, `internal/claudecodetest`: see [testing.md](testing.md).

Dependencies point downward (clipboard uses tool; tui uses clipboard): tui and cmd use agent; agent uses tool, llm, claudecode, mcp, config, session; tool uses guard. `internal/tool` does not know the `agent` tool's implementation (`tool.AgentName` is only a name; `internal/agent/subagent.go` runs it).

## Where things are read from

- Config: `config.DefaultPath`: `$XDG_CONFIG_HOME/agent-cli/config.yaml` when that variable is an absolute path, else `~/.config/agent-cli/config.yaml`; the overlay `config.local.yaml` in the same directory.
- Stored profile: `config.StateDir()` + `profile`: `$XDG_STATE_HOME/agent-cli/profile` (absolute variable only), else `~/.local/state/agent-cli/profile`.
- Agents: `~/.agents/agents/*.md` and `<cwd>/.agents/agents/*.md` (not recursive); the embedded `default` is `builtinDefault`. Skills: `<root>/.agents/skills/<name>/SKILL.md` for both roots. Without a home directory only the project level loads; when cwd is the home directory the user level is not loaded twice.
- Instructions: `~/.agents/AGENTS.md`, then `AGENTS.md` in every directory from the git root down to cwd (`instructionDirs`; a `.git` file or directory marks the root; no root means cwd only).
- Sessions: `session.DefaultDir`: `$XDG_STATE_HOME/agent-cli/sessions/<id>.json` (absolute variable only), else `~/.local/state/agent-cli/sessions`. Claude Code's own session files are written by Claude Code under `~/.claude/projects/`.

## Life of one run (OpenAI-compatible provider)

1. `agent.Run(ctx, RunParams)` creates a `run` with a random id. `run.refresh` calls `Loader.Load` when `Loader` is set, then looks the definition up by name in the new catalog and replaces `Config`, `Catalog`, `Tools`. It builds the `allowed` tool set (`hasAgentTool` is false at the depth limit).
2. `Run` emits `run_started` (model as written, context window) and any new warnings, then `dispatch`. A refresh error still yields `run_started` and `run_finished` with the error.
3. `dispatch` sends the run to `bridge` when the resolved provider type is `claude-code`, else to `loop`.
4. `loop` calls `request()`: definition error check, `Config.ResolveModel`, `Provider.APIKey` (read from the environment now), tool definitions from the registry plus `agentToolDef`, `Effort`, `IdleTimeout`.
5. The system message is rebuilt every run with `SystemPrompt`: definition body (with preloaded skills), `<env>` block (cwd, date, platform) and a hint to batch independent calls, `~/.agents/AGENTS.md`, project `AGENTS.md` files, skills catalog (only for agents with `read`, unless `catalog: false`; both instruction levels are skipped with `instructions: false`). It replaces `Messages[0]` or is inserted, so edits apply to a continued conversation. The user prompt is appended.
6. Up to `limits.max_steps` rounds: emit `waiting`, `Client.Stream` (`internal/llm/client.go`, `stream.go`; deltas become `streaming_started`, `text_delta`, `reasoning_delta` through `onDelta`), emit `usage`, append the assistant message.
7. `finish_reason` `length` drops tool calls, keeps non-empty text and returns `ErrOutputCutOff`. No tool calls ends the run with the text.
8. Otherwise `execute` runs the calls and one `tool` message per call is appended in call order (error results get the `Error: ` prefix). When any result carries an image, `imageMessage` then appends one user message with all of them (see Images below). Then the context is checked. Exceeding the step limit returns `errMaxSteps`.
9. On every return from `loop` (answer, error, cancellation, step limit) a deferred `llm.WithoutImages` drops image data and the synthetic image message from `Conversation.Messages`.
10. `Run` emits `run_finished` (duration, error) and returns the final text.

`runTool` is the shared executor: not-allowed tool, `runSubagent` for `agent`, else `Registry.Run` (schema validation, panic to error). It emits `tool_finished`; `emitToolStarted` is called by the caller.

## Life of a bridged run

`bridge` (bridge.go) validates `effort` against `claudecode.Efforts`, calls `request()` for the tool list, turns it into `mcp.Tool`s (`ReadOnly` for `concurrentTools`), and builds `claudecode.Params`, with `Call: bridgedCall(...)`. Interactive runs (`RunParams.Interactive`, set by the TUI) go through `converse` (bridgechat.go), others through `claude`.

`claudecode.Run`: `findBinary`, `mcp.Start`, `writeMCPConfig` (token file), `execute` (process, `arguments`, `environment`, stream `parser`). Parser events map to agent events through `bridgeKinds`; the parser emits `waiting` once per API request. Each MCP `tools/call` reaches `bridgedCall`, then `run.callTool` (new call id, `tool_started`, `runTool`, `tool_finished`). Usage is one `usage` event per API message. Details: [providers.md](providers.md).

`converse` records only the user text and the final assistant text in `Conversation.Messages`, also for failed or cancelled turns, and keeps `Conversation.ClaudeCode` (session id, provider, `Seen`) when Claude Code holds the session.

## Images

`Read` sniffs the first bytes with `SniffImage` (`http.DetectContentType`); PNG, JPEG, GIF and WebP go to `ProcessImage(ctx, path, data)` (nil data reads the file): size cap, `image.DecodeConfig` and the dimension limits, a full decode under the process-wide `decodeSlots` semaphore (2), then pass-through or `scaleDown` (`draw.CatmullRom`) and `encodeImage`. A decoder panic is recovered there. The result is `tool.Result.Image` (`tool.Image`: MIME type, bytes, absolute path, size, original type and size); limits and rules are in README.md.

- OpenAI-compatible loop: the tool message holds only the text. `imageMessage` builds one user message per assistant turn with `llm.Message.Images` (each `llm.Image` has a `Label`, `Image from <tool> <base name>:`) and `Synthetic: true`. Neither field has a JSON encoding, so session files cannot contain them. Only `wireMessages` in `client.go` encodes a message with images, as a parts array (content text, then label text and `image_url` data URL per image); a request without images is encoded exactly as before. Removing the synthetic message leaves assistant, tool messages, next message, so `RepairHistory` and the one-tool-message-per-call rule are unchanged.
- `llm.WithoutImages` is the one strip function: deferred in `loop` (so it also covers a failed request, decisions D33 and D36) and called by `session.Recorder.Save`. `session.Title`, the TUI resume replay and the bridge's `withTranscript` skip synthetic messages.
- Bridged path: `bridgedCall` copies the image into `mcp.Result.Image`; `toolsCall` sends an `image` content block after the text block. The conversation is unchanged (user and final assistant text only), and Claude Code keeps the image in its own transcript.
- User attachments (D37 to D42) enter through `RunParams.Images` (`[]llm.Image`), set by the TUI per turn together with the prompt, which already ends with one path line per image. OpenAI-compatible path: `loop` appends the user message with `Images: r.Images`, so `wireMessages` sends the text and the images as parts and the deferred `WithoutImages` drops them at turn end; the stored message keeps its text, path lines included. Bridged path: `bridge` copies them to `claudecode.Params.Images` (`promptImages`) and `userMessage` writes the stream-json user line as a text block and one `{"type":"image","source":{"type":"base64","media_type":...,"data":...}}` block per image, for a first turn and a resumed one alike. `converse` stores the user text only, and `withTranscript` includes text only, so images of earlier messages are never sent again. Subagent runs get no images. Clipboard reading is `internal/clipboard` (macOS only); the TUI side is in [tui.md](tui.md).
- Subagents use the same loop; their conversation is discarded, and the parent gets only the subagent's text.

## Subagents

`runSubagent` validates arguments (`agent`, `prompt`, optional `model` and optional `description`, a short task label offered on the normal and the bridged path alike, both built from `agentToolDef`), checks `Definition.Callable`, the per-call model alias (`Config.Aliases`: the active profile's and `models`) and the depth, then calls `Run` with a fresh `Conversation`, the same `Tools`, `Config`, `Client`, `Sink`, `Loader`, `ParentRunID` set, `Label` (`tool.Label`), `CallID` (the tool call's id, which `runTool` passes on the normal and the bridged path alike) and `depth+1`. `maxDepth` is 3 runs including the primary. A failure becomes an error result.

## Events

`agent.Event` (event.go) is the only output channel. Kinds: `run_started`, `waiting`, `streaming_started`, `text_delta`, `reasoning_delta`, `tool_started`, `tool_finished`, `usage`, `run_finished`, `warning`. Every event carries `run_id`, `parent_run_id` (omitted from JSON for the primary, since the field is `omitempty`), `agent`, `time`. `run_started` also carries `model`, `context_window`, `profile` (omitted when none is active) and, for a subagent run, `label`, its task label (`tool.Label`: the `agent` call's `description`, else the first line of the prompt, cleaned of control characters, bidirectional controls and line or paragraph separators, and cut to 40 display cells by grapheme cluster) and `call_id`, the id of the parent's `agent` tool call that started it. `duration_ms` is a pointer so 0 still encodes. `Sink` is called from many goroutines and must be safe for that.

Consumers:
- TUI: `Model.params.Sink` is `eventBuffer.push`; the `Reducer` applies events on ticks ([tui.md](tui.md)).
- Headless `run` (`newSink`, mutex-serialised): with `--json` each event is one NDJSON line on stdout; otherwise the primary's `text_delta` text goes to stdout, `tool_finished` becomes one line `[tool] summary Nms` on stderr (agent name prefix for subagents, ` (error)` on failure), `warning` becomes `agent-cli: warning: ...` on stderr, and a final newline is added if the text did not end with one. Headless output is not sanitised.

## Concurrency and cancellation

- Tool batch (`execute`): sequential in call order when any call is `write` or `edit`; otherwise all `tool_started` events are emitted first and calls run on goroutines bounded by `maxParallelTools` (8). Calls that never ran get a `cancelled` error result, so every call id has one tool message.
- Path locks: `Write` and `Edit` hold `lockPath` (process-wide `sync.Map` keyed by `canonicalKey`: symlinks resolved on the nearest existing ancestor, lower-cased). `writeAtomic` writes a temp file in the same directory and renames; existing mode is kept and a symlink is written through. `Read` takes no lock. All three refuse non-regular files (`checkRegular`); `Read` also refuses a file with a NUL in its first 8 KiB unless it sniffs as an image, caps a page at 2000 lines and 50 KiB.
- Image decodes: at most `maxImageDecodes` (2) full decodes run at once process-wide (`decodeSlots` in `internal/tool/image.go`), since one can take hundreds of megabytes; waiting for a slot ends on cancellation.
- Subagents run on the caller's goroutine inside `runTool`, so several `agent` calls in one batch run in parallel.
- Bridged path: Claude Code decides concurrency (only for read-only hinted tools). `bridgedCall` limits `agent` calls to `maxBridgedSubagents` (4) per run with a channel created in `bridge`, so nested bridged runs cannot deadlock.
- Bash: guard check, then `/bin/bash -c` in its own session (`Setsid`) with stdin from `/dev/null`, `GIT_TERMINAL_PROMPT=0`, `PWD` reset, `HiddenEnv` variables removed. Cancel or timeout kills the process group with SIGKILL; `WaitDelay` 500 ms bounds waiting on a held pipe.
- Headless cancellation: `signal.NotifyContext` on SIGINT, SIGTERM, SIGHUP; the context reaches the stream, tools, subagents and the bridge; exit 130.
- Bridge cancellation order: context ends, SIGTERM to the `claude` process group, SIGKILL after 1 s, `cmd.Wait`, MCP config file removed, `mcp.Server.Shutdown` cancels in-flight tool calls and waits for their handlers. `claudecode.Run` returns only then.
- TUI shutdown: a quit during a turn sets `quitting`, cancels, and exits after `turnDoneMsg` (`finishTurn` saves). On SIGHUP or a forced stop `Model.shutdown` cancels, waits on `runGuard.closeAndWait` for `agent.Run` to return, drains events and saves.

## Snapshot and live reload

`Snapshot` (Config, Catalog, Tools) is immutable once built. `Loader.Load` (mutex-protected) reads the config through `Loader.Config`, builds the catalog (`Load`: skills, agent files, model checks, preloaded skills, callable agents) and the tool registry (`NewTools`) and keeps the result as `last`. It runs at the start of every `Run`, primary or subagent; runs already going keep their snapshot. If the config fails to load, `last` is returned with one `reload failed` warning; with no `last`, the error is returned. Warnings are reported once: `shown` holds the previous load's set and only new ones are returned. `--agent` stays in force because the definition is re-looked-up by name; `--model` stays in force through `RunParams.Model`. Measured cost is in [decisions.md](decisions.md), D12.

Where the overlay and the active profile enter: `config.Load` decodes `config.yaml` strictly (`decode`: profile and alias names checked, provider entries checked and typed per file), then `overlay` decodes `config.local.yaml` the same way when it exists and has a YAML document (`hasDocument`; an empty or comments-only file is no overlay) and `merge`s it (maps by key, a provider entry replaced whole, scalars and `guard`/`limits` fields where set; a zero value counts as unset), then `finish` runs the whole-picture checks (`default_model`, `checkProfiles`: profile values must be `provider/model-id`, completeness warnings, the `profile` key) and the defaults. Parse errors name the file; whole-picture errors and warnings name `config.yaml with config.local.yaml` when the overlay was merged. `Loader.Config` then calls `SelectProfile(Loader.Profile, Loader.StateDir)`, which sets `Config.Active` and `ActiveSource` from `Loader.Profile` (the `--profile` flag), else `AGENT_CLI_PROFILE` (read there), the state file, or `profile`; the first two are what `Config.Pinned` reports; a stale stored name adds a warning instead. `Config.Warnings` are put in front of the catalog's warnings, so they go through the same once-only reporting. `ResolveModel` looks at `Profiles[Active]` before `Models`, so the callers that resolve a model (catalog checks, `request`, the chat header) follow the active profile without change; `ContextWindow` tries the `context` key as written first, so an entry keyed by a role alias applies as written whatever the profile, and entries for roles belong under the full `provider/model-id` reference; `run_started` carries `Config.Active` as `profile`. `config.SwitchProfile` writes the state file (temp file and rename, 0600) after checking the name against a fresh `Load`; the next `Loader.Load` of every process picks it up.

## Tools and agents, short

- Definition rules (`parseFile`, `definition`, `parseTools`): `tools` accepts a list or comma string, `agent(a, b)` restricts callable agents (the token `project:*` in the list adds every callable project-level agent at load, in `resolve`; an agent defined at the project level can call only project agents, `callableFor`), `tools:` with no value means all tools, an empty list means no tools at all (no `tools` key in the request, no agent tool, no catalog), unknown tool skips the file, `catalog` and `instructions` must be bools (`switchedOff`), user definitions win (`loadDir`). Skills with unparseable YAML fall back to `frontmatter.Lenient`; agent files do not.
- Bash output goes through `reducer` (ANSI, carriage returns, repeats, line cap, total cap with `capBuffer`) and `spill`; limits are constants in `reduce.go` and `spill.go`.
- `guard.Guard.Check` blocks on invalid UTF-8, invalid agent name, timeout, missing binary and any exit code except 0; exit 2 carries the reason.
- Session creation with a caller-chosen id (`--session-id`): `parseChat` checks it early for a usage error naming the flag (`session.ParseID`, canonical UUID, lower-cased), `newChat` builds the session with that id once the agent is resolved, and `Store.Create` validates and lower-cases it again itself (so callers need not be trusted), sets `Meta.CallerID` and writes it before the TUI starts; `--resume` lower-cases its argument. `Recorder.Reset` (`/clear`) keeps a `CallerID` session's id and empties its file in place; `Store.Latest` skips sessions with no messages. `Create` writes the temp file and publishes it with `os.Link`, so an existing id fails with `session.ErrExists` and the file is never touched; the empty conversation is stored as `"messages":[]`. This is the only place an empty conversation is written (`Recorder.Save` still skips one). Resuming it loads an empty conversation: no replay, normal header. D44.
- Sessions: `Recorder.Save` after every turn (`Model.finishTurn`) drops images with `llm.WithoutImages` as a safeguard, `Store.Save` writes a 0600 temp file and renames. `RepairHistory` fixes stored histories on resume.

## Adding a tool

Every place that must change, in order:
1. `internal/tool`: a type implementing `tool.Tool` (`Name`, `Description`, `Schema`, `Run`), its name constant next to `ReadName` and the argument names next to `ArgPath` in `tool.go`. Arguments are validated against `Schema` by `Registry.Run`. A tool that shows the model an image sets `Result.Image`; both paths carry it without further changes (see Images).
2. `newRegistry` in `cmd/agent-cli/main.go`: add the tool to the `tool.NewRegistry(...)` call (the loader builds a registry per snapshot through `Loader.NewTools`).
3. `baseTools` in `internal/agent/definition.go`: the tool names an agent file may list (`parseTools` in `load.go` skips a file with an unknown name) and the default agent's tools.
4. `concurrentTools` in `internal/agent/bridge.go`: add the name when the tool is safe to run concurrently, so the bridge hints it `readOnlyHint` to Claude Code (the hint is only a concurrency switch, see decisions D25).
5. `execute` in `internal/agent/run.go`: the loop runs a batch sequentially when it contains `write` or `edit`; add the name to that check when the tool changes files.
6. `tool.Summary` in `internal/tool/tool.go`: it shows the `command` or `path` argument and falls back to the raw arguments, so a tool with another main argument needs a case. The TUI words running tools in `toolActivity` (`internal/tui/wording.go`); without an entry a tool shows as `name: summary`.
7. README.md (tools, agent `tools` list) and the matching file under `docs/`; tests next to each change.

## Adding an event kind

1. `internal/agent/event.go`: the `EventKind` constant and, when needed, a new `Event` field (optional, with an `omitempty` JSON tag so existing consumers are unaffected).
2. Emit it with `run.emit` in `internal/agent/run.go`; for a kind that comes from Claude Code, map it in `bridgeKinds` in `internal/agent/bridge.go` (a new `claudecode.EventKind` is produced by the parser in `internal/claudecode/stream.go`).
3. `Reducer.Apply` in `internal/tui/reducer.go`: handle the kind (an unhandled kind is ignored, but its run id still creates a run entry), plus the rendering it needs ([tui.md](tui.md)).
4. Headless sinks in `newSink` in `cmd/agent-cli/main.go`: with `--json` every event is encoded as is; without it add a case to the `switch` if the kind should print anything.
5. README.md: the `--json` paragraph under "Usage" and the TUI section when the kind is visible there; update this file's list of kinds.
