# Testing

Run everything with `mise run test` (`go test -race ./...`); lint and format with `mise run lint` and `mise run fmt`. Narrow runs: `mise exec -- go test -race ./internal/agent -run TestName`.

## CI and release

CI (`.github/workflows/ci.yml`) runs `build` and `test` on Ubuntu and macOS, and `lint` and `release-check` (`goreleaser check`) on Ubuntu, on every push to `main` and on pull requests. To publish a release, run the `release` workflow by hand with a version (no `v` prefix); it tags, tests and runs goreleaser. `mise run snapshot` builds all targets into `dist/` without publishing.

## Organisation

- Tests sit next to the code, mostly in the same package (white-box), and are split by topic, because lint caps every `.go` file at 400 lines, tests included. The exception is `internal/llm`: `client_test.go` and the `responses_*_test.go` files are in the external package `llm_test` and reach unexported code through `export_test.go` (`SetBaseBackoff`, `EncodeResponses`).
- Shared harnesses live in `_test.go` files of the package that uses them: `internal/agent/harness_test.go` (`newHarness`: fake server, a `probe` tool that records concurrency and order, `assertHistory` for the one-tool-message-per-call rule), `internal/tui/harness_test.go` (drives `Update` on the test goroutine, runs commands in goroutines and feeds their messages back like Bubble Tea, fake clock, a `slow` tool that blocks until cancelled), `internal/tui/attach_test.go` (`fakeClipboard`, which can hold a read behind a `gate`, block until its context ends (`block`) or panic (`panicWith`); `attachHarness`: attach tests never read the real clipboard; `harness.paste` waits for the paste to settle, since a path-shaped paste is checked in a command; `harness.typeText` types key by key), `internal/tui/reducer_test.go` (`script`: feeds events to the reducer and asserts committed and live lines), `cmd/agent-cli/helpers_test.go` (`setupWith`: temp config, fake server, temp cwd).
- `cmd/agent-cli` also builds the real binary with `go build` into a temp directory (`buildBinary`, skipped when `go` is not on PATH) for `TestBinarySmoke`, `TestBinarySIGHUP` (the run and its bash child must die on SIGHUP) and `TestBinaryDelegation`.
- Image fixtures are generated in the tests with the standard library encoders; WebP, which nothing in the module encodes, is a 1x1 byte literal (`tinyWebP` in `internal/tool/image_test.go`). The decode bound is proven with the `decodeWaiting` and `decodeStarted` hooks in `internal/tool/image.go`, not with timing. The `openFile` hook in `internal/tool/imagefile.go` counts the opens of a `read` (one) and swaps the checked file for a FIFO, opened non-blocking, to prove the check on the open descriptor; the attach timeout is shortened through the `attachState.timeout` field.
- Time is injected: the reducer and model take a clock; the TUI tests use `fakeClock`. Concurrency is proven with `llmtest.Barrier` and the `probe` tool's recorded peak, not with timing.
- Shell completion (`cmd/agent-cli/complete*_test.go`): the table is checked against the real flag sets and the dispatch in the sources; `__complete` runs against a temporary config, agents and session directory; the scripts get `bash -n` (`/bin/bash`) and `zsh -n` and are driven in the real shells with a fake `agent-cli` on a temporary PATH (`HOME` and `ZDOTDIR` temporary). The shell tests skip when the shell is not installed.
- Packages with a fake `claude` (`cmd/agent-cli`, `internal/agent`, `internal/claudecode`, `internal/tui`) call `claudecodetest.Main()` first in `TestMain`.

## Fake Chat Completions server (`internal/llmtest`)

`s := llmtest.New(t, handlers...)` starts an `httptest` server (`s.URL` is the provider `base_url`; closed by `t.Cleanup`). Each request consumes the next handler of the script; a request with no handler left fails the test and gets HTTP 500. `s.Enqueue(h...)` appends handlers. `s.Route(match, h...)` gives matching requests their own script (routes are tried in order, before the default script), for deterministic answers to parallel requests; matchers: `ByModel(id)`, `ByLastMessage(substr)`. `s.Requests()` returns recorded bodies (`Model`, `Messages`, `Parts`, `Tools`, `Stream`, `StreamOptions`, `ReasoningEffort`, `Header`). A message sent as a parts array is recorded with its text parts joined by newlines in `Content` and its data URLs decoded into `Images`; `Parts[i]` holds its parts in order and is nil for a plain string content. `Path` is the request path; a Responses API body is recorded through `Keys` (its `input` has no decoded form).

Responses API (`responses.go`): `RespStream(events...)` (no `[DONE]`), `RespTextReply(s)`, event builders `RespEvent(type, fields)`, `RespTextDelta`, `RespSummaryDelta`, `RespItemDone(item)`, `RespCompleted(input, output)`, item builders `RespMessageItem`, `RespCallItem`, `RespReasoningItem`. The encoder's exact JSON is tested through `llm.EncodeResponses` (`export_test.go`); parser fixtures in `internal/llm/responses_stream_test.go` are cut from a live capture with every id and encrypted value replaced by fake ones.

Handlers: `TextReply(s)`, `ToolReply(calls...)` with `Call(id, name, argsJSON)`, `SSE(chunks...)` (chunks then `[DONE]`), `Raw(body)` (verbatim, so a stream can lack `[DONE]` or be truncated), `Status(code, headers, body)` (errors, `Retry-After`), `WithHeaders(headers, h)` (response headers before another handler answers, such as the `x-codex-*` plan usage headers). Chunk builders: `Text`, `Reasoning(field, s)`, `Finish(reason)`, `Usage(prompt, completion)`, `ToolCall(index, id, name, args)` (index below 0 omits the index; empty id or name is omitted). `NewBarrier(t, n).Hold(h)` holds n handlers until all n requests have arrived, proving they were in flight together (10 s timeout fails the test).

Typical use: config from inline YAML written to a temp file and read with `config.Load` (`parseConfig` in the `agent` and `tui` tests), with `providers.fake.base_url: <s.URL>`, then `agent.Run` or the TUI harness, then assertions on `s.Requests()` and on the events.

## Fake `claude` (`internal/claudecodetest`)

The test binary doubles as the executable. `Install(t)` returns a path to a symlink named `claude` pointing at the test binary; use it as the provider's `command`. `Main()` (in `TestMain`) detects the name `claude` and runs the fake instead of the tests.

The fake performs the real handshake against the in-process MCP server (reads `--mcp-config`, then `initialize`, `notifications/initialized`, `tools/list`), prints a `system` init line, waits up to 5 s for the bridge to remove the config file (recorded as `ConfigGone`), runs the scripted turns and prints `stream_event` lines, `assistant` lines with a deliberately stale usage snapshot, `user` tool results and a `result` line.

Scripting: the script is JSON in the last line of the user prompt (so a transcript block may precede it); `Prompt(Script{...})` builds it, and a plain-text last line becomes a one-turn reply.
- `Script`: `MCPStatus` (init status override, for the not-connected case), `Version`, `RateLimit` (a `rate_limit_event` with that status), `RateLimitInfo` (printed verbatim as the event's `rate_limit_info` instead, for plan usage windows), `LongLine` (one huge text delta), `Turns`, `Result` (replace the success result, for error subtypes), `NoResult` (ends the process without a result, like a crash), `Stderr`, `ExitCode`; for the whole process, from the first line only: `LateCompletion` (completed lifecycle lines 50 ms after the result), `IgnoreLines` (later lines are acknowledged as queued and never taken up), `LateInterrupt` (an interrupt request is acted on only at the start of the next turn, which waits up to 5 s for one) and `LateTakeUp` (later lines start a turn only once stdin is closed).
- `Turn`: `Text`, `Thinking`, `Calls` (`{Name, Args, NoCancel}`, run through `tools/call`), `Parallel` (calls concurrently), `ResultsFirst` (tool results before `message_stop`), `AwaitLines` (hold the message, after its text or once its calls returned, until that many later user lines arrived, at most 5 s; an interrupt request ends the wait).

Stdin is read like Claude Code with stdin open (interactive runs): after the first line the fake keeps reading until EOF. A user line that arrives during a message with calls is taken up after its tool results in the same turn (replayed, and the turn continues with the script of the last such line); any other starts a new turn after the result (a new init line, the replay, its own script and result). With `--replay-user-messages` it prints `command_lifecycle` lines (queued on arrival, started, completed before the result unless `LateCompletion`) and replays lines that carry a `uuid`. An interrupt `control_request` during calls abandons them (sending `notifications/cancelled` unless the call has `NoCancel`) and during an `AwaitLines` wait ends the streamed message; either way it prints the `control_response` with `still_queued`, the synthetic interruption lines (texts exported as `InterruptedForToolUse` and `InterruptedWhileStreamed`), an `error_during_execution` result and `cancelled` lifecycle lines for the turn's lines, then starts a turn for the held lines, replaying the first of them before its `started` and init lines as Claude Code does. An interrupt with no turn running gets a bare `control_response`. Before exiting, the fake waits up to 5 s for abandoned calls so their results are recorded.
- Usage constants (`Input`, `CacheCreation`, `CacheRead`, `Output`, `AssistantInput`, `AssistantOutput`) are what the fake reports, so tests can assert that usage comes from `message_start` and `message_delta`.

Inspection: each fake writes `fake-claude-<pid>.json` into its working directory; `Records(t, dir)` returns `Record`s (`Args`, `Prompt`, `Env`, `Config`, `ConfigGone`, `Token`, `Tools`, `Results`, `RawResults` (each `tools/call` result as received, for content blocks beyond the first text), `Input` (the type of each stdin line in order), `Lines` (texts of the user lines after the first), `Interrupts`, `StdinClosed`, `Done`; the file is replaced atomically, so a test may poll it while the fake runs) and `Record.Flag(name)` reads a flag value. Sessions: a `--session-id` creates an empty file under `$HOME/fake-claude-sessions/`; `--resume` of an id without that file prints Claude Code's `resume_target_not_found` result and exits 1. `SessionPath(home, id)` lets a test delete it to force the fallback.

## Isolation rule

Tests never touch the real home, user config, state directory, `~/.agents` or `~/.claude`, and never run the real `claude` binary. Every location is injectable:
- `t.Setenv("HOME", t.TempDir())` and `t.Setenv("XDG_STATE_HOME", t.TempDir())` where code resolves the home or state directory; `XDG_CONFIG_HOME` points at a temp config (`cmd/agent-cli`), or the config is inline YAML in a temp file (`config.Load`; the `config` tests also have a test-only `Parse`). Tests that select a profile unset `AGENT_CLI_PROFILE`.
- `agent.Loader{ConfigPath, Home, Cwd}` and `session.Store{Dir}` take explicit paths.
- Bridge tests also set `TMPDIR` to a temp directory (the MCP config file and spill files land there) and use `claudecodetest.Install` for `command`. The bridge forwards `HOME`, so the fake's session files stay in the temp home.
- The guard is a stub: `/usr/bin/true`, `/usr/bin/false` or a throwaway script in a temp directory; never a real `agent-guard`.

## Opt-in live test

`TestLiveClaude` (`internal/claudecode/live_test.go`) runs the real `claude` binary with the owner's login (real HOME) against model `haiku` and expects the word `pong` and one `waiting` and one `usage` event. It is skipped unless `AGENT_CLI_LIVE_CLAUDE=1`:

`AGENT_CLI_LIVE_CLAUDE=1 mise exec -- go test ./internal/claudecode -run TestLiveClaude -count=1`

It is the only test allowed to leave the isolation rule. Never set the variable in the gate.

## Manual checks during development

Not automated and not part of the gate:
- Live runs of the built `bin/agent-cli` used a clean environment (no inherited variables beyond what the check needs), temporary `XDG_CONFIG_HOME` and `XDG_STATE_HOME` directories with a throwaway config, and a temporary working directory.
- The real `HOME` was used only for bridge checks, because Claude Code finds its login there.
- The TUI was driven under a pseudo-terminal with `expect`: spawn the binary, send keys, match the output. The chat needs a character device on both stdin and stdout, so piped input shows usage and exits 2.

## Lint limits

`.golangci.yml` enables `funlen` (80 lines, statement limit off, not applied to `_test.go`) and revive `file-length-limit` (400 lines, applies to tests too), plus gofmt. The file limit counts every line, comments and blank lines included. The function limit counts the lines between the braces, blank lines included but not lines that hold only a comment (funlen's `ignore-comments` defaults to true in golangci-lint 2.16 and `.golangci.yml` does not change it; checked with a throwaway function whose body had more than 80 lines, 10 of them comment-only, which passed, while one with 84 code lines failed). When a file or function grows past the limit, split by topic; do not raise the numbers and do not add exclusions.
