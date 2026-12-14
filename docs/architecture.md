# Architecture

User-facing behaviour is in [README.md](../README.md); rationale is in [decisions.md](decisions.md).

## Packages

- `cmd/agent-cli`: `main.go` (dispatch, `run`, `agents`, `load`, `newSink`), `chat.go` (TUI start-up, session pick), `sessions.go`. Exit codes: 0, 1 error, 2 usage, 130 interrupted.
- `internal/agent`: `run.go` (`Run`, `loop`, `execute`, `runTool`), `load.go` (`Load`, catalog), `reload.go` (`Loader`, `Snapshot`), `definition.go` (`Definition`, `SystemPrompt`), `subagent.go`, `bridge.go` and `bridgechat.go` (Claude Code), `event.go`, `history.go` (`RepairHistory`).
- `internal/tool`: `Registry`, `Read`, `Write`, `Edit`, `Bash`; `reduce.go` and `spill.go` (bash output); `files.go` (path locks, atomic write).
- `internal/llm`: `Client.Stream`, `parseStream`. `internal/guard`: `Guard.Check`. `internal/config`: `Load`, `ResolveModel`. `internal/session`: `Store`, `Recorder`. `internal/skill`: `Discover`. `internal/frontmatter`: `Split`.
- `internal/claudecode` and `internal/mcp`: the bridge process and its tool server. `internal/tui`: see [tui.md](tui.md). `internal/llmtest`, `internal/claudecodetest`: see [testing.md](testing.md).

Dependencies point downward: tui and cmd use agent; agent uses tool, llm, claudecode, mcp, config, session; tool uses guard. `internal/tool` does not know the `agent` tool's implementation (`tool.AgentName` is only a name; `internal/agent/subagent.go` runs it).

## Where things are read from

- Config: `config.DefaultPath`: `$XDG_CONFIG_HOME/agent-cli/config.yaml` when that variable is an absolute path, else `~/.config/agent-cli/config.yaml`.
- Agents: `~/.agents/agents/*.md` and `<cwd>/.agents/agents/*.md` (not recursive); the embedded `default` is `builtinDefault`. Skills: `<root>/.agents/skills/<name>/SKILL.md` for both roots. Without a home directory only the project level loads; when cwd is the home directory the user level is not loaded twice.
- Instructions: `~/.agents/AGENTS.md`, then `AGENTS.md` in every directory from the git root down to cwd (`instructionDirs`; a `.git` file or directory marks the root; no root means cwd only).
- Sessions: `session.DefaultDir`: `$XDG_STATE_HOME/agent-cli/sessions/<id>.json` (absolute variable only), else `~/.local/state/agent-cli/sessions`. Claude Code's own session files are written by Claude Code under `~/.claude/projects/`.

## Life of one run (OpenAI-compatible provider)

1. `agent.Run(ctx, RunParams)` creates a `run` with a random id. `run.refresh` calls `Loader.Load` when `Loader` is set, then looks the definition up by name in the new catalog and replaces `Config`, `Catalog`, `Tools`. It builds the `allowed` tool set (`hasAgentTool` is false at the depth limit).
2. `Run` emits `run_started` (model as written, context window) and any new warnings, then `dispatch`. A refresh error still yields `run_started` and `run_finished` with the error.
3. `dispatch` sends the run to `bridge` when the resolved provider type is `claude-code`, else to `loop`.
4. `loop` calls `request()`: definition error check, `Config.ResolveModel`, `Provider.APIKey` (read from the environment now), tool definitions from the registry plus `agentToolDef`, `Effort`, `IdleTimeout`.
5. The system message is rebuilt every run with `SystemPrompt`: definition body (with preloaded skills), `<env>` block (cwd, date, platform) and a hint to batch independent calls, `~/.agents/AGENTS.md`, project `AGENTS.md` files, skills catalog (only for agents with `read`, unless `catalog: false`). It replaces `Messages[0]` or is inserted, so edits apply to a continued conversation. The user prompt is appended.
6. Up to `limits.max_steps` rounds: emit `waiting`, `Client.Stream` (`internal/llm/client.go`, `stream.go`; deltas become `streaming_started`, `text_delta`, `reasoning_delta` through `onDelta`), emit `usage`, append the assistant message.
7. `finish_reason` `length` drops tool calls, keeps non-empty text and returns `ErrOutputCutOff`. No tool calls ends the run with the text.
8. Otherwise `execute` runs the calls and one `tool` message per call is appended in call order (error results get the `Error: ` prefix). Then the context is checked. Exceeding the step limit returns `errMaxSteps`.
9. `Run` emits `run_finished` (duration, error) and returns the final text.

`runTool` is the shared executor: not-allowed tool, `runSubagent` for `agent`, else `Registry.Run` (schema validation, panic to error). It emits `tool_finished`; `emitToolStarted` is called by the caller.

## Life of a bridged run

`bridge` (bridge.go) validates `effort` against `claudecode.Efforts`, calls `request()` for the tool list, turns it into `mcp.Tool`s (`ReadOnly` for `concurrentTools`), and builds `claudecode.Params`, with `Call: bridgedCall(...)`. Interactive runs (`RunParams.Interactive`, set by the TUI) go through `converse` (bridgechat.go), others through `claude`.

`claudecode.Run`: `findBinary`, `mcp.Start`, `writeMCPConfig` (token file), `execute` (process, `arguments`, `environment`, stream `parser`). Parser events map to agent events through `bridgeKinds`; the parser emits `waiting` once per API request. Each MCP `tools/call` reaches `bridgedCall`, then `run.callTool` (new call id, `tool_started`, `runTool`, `tool_finished`). Usage is one `usage` event per API message. Details: [providers.md](providers.md).

`converse` records only the user text and the final assistant text in `Conversation.Messages`, also for failed or cancelled turns, and keeps `Conversation.ClaudeCode` (session id, provider, `Seen`) when Claude Code holds the session.

## Subagents

`runSubagent` validates arguments, checks `Definition.Callable`, the per-call model alias and the depth, then calls `Run` with a fresh `Conversation`, the same `Tools`, `Config`, `Client`, `Sink`, `Loader`, `ParentRunID` set and `depth+1`. `maxDepth` is 3 runs including the primary. A failure becomes an error result.

## Events

`agent.Event` (event.go) is the only output channel. Kinds: `run_started`, `waiting`, `streaming_started`, `text_delta`, `reasoning_delta`, `tool_started`, `tool_finished`, `usage`, `run_finished`, `warning`. Every event carries `run_id`, `parent_run_id` (empty for the primary), `agent`, `time`. `duration_ms` is a pointer so 0 still encodes. `Sink` is called from many goroutines and must be safe for that.

Consumers:
- TUI: `Model.params.Sink` is `eventBuffer.push`; the `Reducer` applies events on ticks ([tui.md](tui.md)).
- Headless `run` (`newSink`, mutex-serialised): with `--json` each event is one NDJSON line on stdout; otherwise the primary's `text_delta` text goes to stdout, `tool_finished` becomes one line `[tool] summary Nms` on stderr (agent name prefix for subagents, ` (error)` on failure), `warning` becomes `agent-cli: warning: ...` on stderr, and a final newline is added if the text did not end with one. Headless output is not sanitised.

## Concurrency and cancellation

- Tool batch (`execute`): sequential in call order when any call is `write` or `edit`; otherwise all `tool_started` events are emitted first and calls run on goroutines bounded by `maxParallelTools` (8). Calls that never ran get a `cancelled` error result, so every call id has one tool message.
- Path locks: `Write` and `Edit` hold `lockPath` (process-wide `sync.Map` keyed by `canonicalKey`: symlinks resolved on the nearest existing ancestor, lower-cased). `writeAtomic` writes a temp file in the same directory and renames; existing mode is kept and a symlink is written through. `Read` takes no lock. All three refuse non-regular files (`checkRegular`); `Read` also refuses a file with a NUL in its first 8 KiB, caps a page at 2000 lines and 50 KiB.
- Subagents run on the caller's goroutine inside `runTool`, so several `agent` calls in one batch run in parallel.
- Bridged path: Claude Code decides concurrency (only for read-only hinted tools). `bridgedCall` limits `agent` calls to `maxBridgedSubagents` (4) per run with a channel created in `bridge`, so nested bridged runs cannot deadlock.
- Bash: guard check, then `/bin/bash -c` in its own session (`Setsid`) with stdin from `/dev/null`, `GIT_TERMINAL_PROMPT=0`, `PWD` reset, `HiddenEnv` variables removed. Cancel or timeout kills the process group with SIGKILL; `WaitDelay` 500 ms bounds waiting on a held pipe.
- Headless cancellation: `signal.NotifyContext` on SIGINT, SIGTERM, SIGHUP; the context reaches the stream, tools, subagents and the bridge; exit 130.
- Bridge cancellation order: context ends, SIGTERM to the `claude` process group, SIGKILL after 1 s, `cmd.Wait`, MCP config file removed, `mcp.Server.Shutdown` cancels in-flight tool calls and waits for their handlers. `claudecode.Run` returns only then.
- TUI shutdown: a quit during a turn sets `quitting`, cancels, and exits after `turnDoneMsg` (`finishTurn` saves). On SIGHUP or a forced stop `Model.shutdown` cancels, waits on `runGuard.closeAndWait` for `agent.Run` to return, drains events and saves.

## Snapshot and live reload

`Snapshot` (Config, Catalog, Tools) is immutable once built. `Loader.Load` (mutex-protected) reads the config, builds the catalog (`Load`: skills, agent files, model checks, preloaded skills, callable agents) and the tool registry (`NewTools`) and keeps the result as `last`. It runs at the start of every `Run`, primary or subagent; runs already going keep their snapshot. If the config fails to load, `last` is returned with one `reload failed` warning; with no `last`, the error is returned. Warnings are reported once: `shown` holds the previous load's set and only new ones are returned. `--agent` stays in force because the definition is re-looked-up by name; `--model` stays in force through `RunParams.Model`. Measured cost is in [decisions.md](decisions.md), D12.

## Tools and agents, short

- Definition rules (`parseFile`, `definition`, `parseTools`): `tools` accepts a list or comma string, `agent(a, b)` restricts callable agents, unknown tool skips the file, `catalog` must be a bool, user definitions win (`loadDir`). Skills with unparseable YAML fall back to `frontmatter.Lenient`; agent files do not.
- Bash output goes through `reducer` (ANSI, carriage returns, repeats, line cap, total cap with `capBuffer`) and `spill`; limits are constants in `reduce.go` and `spill.go`.
- `guard.Guard.Check` blocks on invalid UTF-8, invalid agent name, timeout, missing binary and any exit code except 0; exit 2 carries the reason.
- Sessions: `Recorder.Save` after every turn (`Model.finishTurn`), `Store.Save` writes a 0600 temp file and renames. `RepairHistory` fixes stored histories on resume.
