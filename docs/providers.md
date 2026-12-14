# Providers

Two provider types exist (`config.ProviderOpenAI`, `config.ProviderClaudeCode`). User configuration is in [README.md](../README.md); rationale is in [decisions.md](decisions.md) (D2, D22 to D30).

## OpenAI-compatible client (`internal/llm`)

Request (`Client.Stream`, `attempt`): `POST <base_url>/chat/completions` (trailing slash trimmed) with `Content-Type: application/json`, `Accept: text/event-stream`, `Authorization: Bearer <key>` only when the provider has `api_key_env`, then the provider's expanded `headers` (applied last, so they can override). Body: `model`, `messages`, `tools` (omitted when empty), `stream: true`, `stream_options.include_usage: true`, `reasoning_effort` (only when the agent sets `effort`). `parallel_tool_calls` is not sent; the system prompt carries a hint to batch independent calls instead. The API key is read from the environment per request (`Provider.APIKey`).

Tolerated in a stream (`parseStream`, `toolCalls.add`):
- SSE comment lines, CRLF line endings, `data:` with or without a space, multi-line data, data lines of any length.
- A stream that ends without `[DONE]` is complete if a non-empty `finish_reason` was seen; EOF without one is `ErrTruncated`.
- `finish_reason` repeated on consecutive chunks (the last non-empty one wins); usage on any chunk, including a chunk with empty `choices` (the last one wins); only `choices[0]` is read; unknown fields are ignored; `content: null` reads as empty.
- Reasoning text in `reasoning_content` or `reasoning`; it is emitted as `reasoning_delta` and never stored in the history.
- Tool call fragments without `index`, without `id`, with the `id` repeated on every chunk, or with one `index` reused for different ids (a new call starts when the id differs). Missing ids become `call_<random>`, empty arguments become `{}`.
- A chunk with an `error` object fails the request (`provider error: ...`); an unparseable chunk fails it (`malformed stream chunk`).

Retries: up to 3 attempts (`maxAttempts`) for a transport error, HTTP 429 or HTTP 5xx, and for a stream that fails before its first response byte. Never after a byte reached the caller, never on cancellation. Backoff is 500 ms doubled per attempt plus up to 50 percent jitter; `Retry-After` (seconds or HTTP date) replaces it, and a value above 60 s fails the request with a message instead of waiting. Error bodies are cut to 1024 bytes in the error text.

Timeouts: no overall HTTP timeout. `limits.stream_idle_timeout` (default 180 s) is reset on every read from the body and starts when the request starts, so it also covers the wait for the first byte; expiry returns `ErrIdleTimeout`. One shared `http.Transport` (32 idle connections per host) serves all parallel agents.

Truncated output: `finish_reason: length` ends the run with `ErrOutputCutOff` (see architecture.md, step 7).

Images (D32 to D36): a message without images is sent with a plain string `content`, exactly as before. A message with images (`Message.Images`) is sent with a parts array: a `text` part with the content when it is not empty, then per image a `text` part with its label and an `image_url` part whose `url` is `data:<mime>;base64,...`. `tool` messages always carry text only, because a backend may silently drop images in them; the images of one assistant turn's tool results follow all its tool messages in one user message, labelled `Image from <tool> <file name>:` per image. That message and all image data are dropped from the conversation when the turn ends or a request fails. Images the user attaches in the TUI (D37 to D42) are carried by the user message itself: its parts array is the text part (with the path lines) followed by one `image_url` part per image, without labels.

## Observed gateway behaviour

Observations made in December 2026; they describe those services at that time and may have changed.
- The owner's 9Router gateway: one model alias did not issue parallel tool calls, another did. Through the owner's 9Router gateway a one-word user message, with no system prompt sent by the client, was billed far more prompt tokens than through OpenRouter (309 including agent-cli's own prompt and tools). Raw requests without any system prompt or tools were billed 2,491 prompt tokens non-streaming and 4,491 streaming on an OpenAI-backed model alias, and 2,032 streaming on a DeepSeek-backed alias. The source of the extra tokens is unknown. Some backends end the stream without `[DONE]`, omit the role delta, put usage on the finish chunk, or repeat the tool call id on every chunk.
- OpenRouter: sends `finish_reason` on two consecutive chunks with usage on the second, `content: null` on tool call chunks, and extra top-level fields.
- Images: through the owner's gateway, images placed in a `tool` message were silently dropped for a Claude model (the request succeeded, the model did not see the image), which is why tool messages stay text only. Measured prompt cost of one 2400 by 1600 image: about 4,800 tokens on Claude and about 36,900 on gpt-4o-mini.
- agent-cli's own overhead with the embedded default agent and four tools was 309 prompt tokens for a one-word message; process start was about 7.5 ms and one agent-guard check about 5.9 ms.

## Claude Code bridge (`internal/claudecode`, `internal/mcp`, `internal/agent/bridge*.go`)

Command line (`arguments`, flags are constants in process.go). Always: `-p --input-format stream-json --output-format stream-json --verbose --include-partial-messages --tools "" --setting-sources "" --strict-mcp-config --mcp-config <file> --allowedTools mcp__agentcli__* --permission-mode dontAsk --disable-slash-commands --max-turns <limits.max_steps> --model <id>`. Then one of: `--resume <id> --system-prompt-snapshot off`; `--session-id <id> --system-prompt-snapshot off`; `--no-session-persistence` (one-shot runs). Then `--effort <e>` when set (values in `claudecode.Efforts`), then `--append-system-prompt <prompt>` or, with `append_system_prompt: false`, `--system-prompt <prompt>`. The prompt is one stream-json `user` message on stdin: `{"type":"user","message":{"role":"user","content":[...]}}` with a `text` block, then, for images the user attached, one `{"type":"image","source":{"type":"base64","media_type":"<mime>","data":"<base64>"}}` block per image in attachment order. This holds for the first turn of a session (`--session-id`) and for resumed turns (`--resume`); a transcript of earlier messages is part of the text block and has no images. The working directory is the run's cwd. The pattern must name the server: a bare `mcp__*` matches nothing.

Binary lookup (`findBinary`): a command containing a path separator is made absolute; otherwise `exec.LookPath`, then `~/.local/bin`, `/opt/homebrew/bin`, `/usr/local/bin`. The process is started by its absolute path in its own session (`Setsid`). A system prompt too large for the argument list returns `ErrPromptTooLarge`. The last 4 KiB of stderr is kept for error messages.

Environment (`environment`): built from nothing, never from `os.Environ()` wholesale.
- `PATH` is the binary's directory (omitted if it contains whitespace) plus `/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin`.
- Forwarded when set: `HOME`, `USER`, `LOGNAME`, `LANG`, `LC_ALL`, `TMPDIR`, `CLAUDE_CONFIG_DIR`, `HTTPS_PROXY`, `HTTP_PROXY`, `ALL_PROXY` (and lower-case forms), `NODE_EXTRA_CA_CERTS`, `SSL_CERT_FILE`. No `ANTHROPIC_*`; `ANTHROPIC_BASE_URL` is never set.
- `NO_PROXY` and `no_proxy` get `127.0.0.1,localhost` appended.
- Set to `1`: `CLAUDE_CODE_DISABLE_AUTO_MEMORY`, `CLAUDE_CODE_DISABLE_CLAUDE_MDS`, `DISABLE_AUTO_MEMORY`, `DISABLE_CLAUDE_MDS`, `DISABLE_GIT_INSTRUCTIONS`, `CLAUDE_CODE_DISABLE_GIT_INSTRUCTIONS`, `DISABLE_NONESSENTIAL_TRAFFIC`.
- `MCP_TOOL_TIMEOUT` and `CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT` are 7,200,000 ms (`toolTimeout`, two hours).

MCP server contract (`mcp.Start`):
- Listens on `127.0.0.1:0`; the only endpoint is `POST /mcp`; answers plain JSON, never SSE. Other methods get 405, a request with an `Origin` header gets 403, a missing or wrong `Authorization: Bearer <token>` gets 401 (constant-time compare). The token is `rand.Text()`. Bodies are limited to 16 MiB.
- `initialize` returns protocol version `2025-11-25`, capability `tools`, server info `agent-cli`. Also `ping`, `tools/list` (each tool has `inputSchema` and `annotations.readOnlyHint`) and `tools/call` (result is one text block, then `{"type":"image","data":<base64>,"mimeType":...}` when the tool returned an image, plus `isError`). Claude Code keeps such an image in its own transcript, so the turn-only rule (D33) does not apply in a bridged conversation. Notifications (no id) get 202; `notifications/cancelled` cancels the running call with that `requestId`.
- A call's context ends on cancel, client disconnect or `Shutdown`. A panicking handler becomes an error result. After `Shutdown` starts, new calls fail with `-32600`. Errors: `-32700` parse, `-32601` unknown method, `-32602` bad params.
- Claude Code reads the server from a JSON file `agent-cli-mcp-*.json` in the temp directory (0600) holding `mcpServers.agentcli = {type: "http", url, headers: {Authorization}}`. The token is never on the command line. `parser.init` removes the file as soon as the init line shows the server connected.

Stream-json handling (`parser` in stream.go; lines are read with `ReadBytes`, so any length is accepted; non-JSON lines are ignored):
- `system` with subtype `init`: the server `agentcli` must report `connected`, otherwise the run fails (Claude Code would carry on without tools) and the process group is stopped. Then the config file is removed, an older version than `TestedVersion` (2.1.341) adds a warning, and `waiting` is emitted.
- `stream_event`: `message_start` (usage baseline), `content_block_start` (tracks `tool_use` ids), `content_block_delta` (first one emits `streaming_started`; `text_delta` and `thinking_delta` become text and reasoning deltas), `message_delta` (output tokens), `message_stop` (one `usage` event).
- `user` lines with `tool_result` blocks clear pending ids; when a finished message has all its results, `waiting` is emitted for the next request.
- `rate_limit_event` with a status other than `allowed` becomes a warning with the reset time. `assistant` lines are ignored.
- `result` ends the run (`outcome`): subtype `error_max_turns` gives `ErrMaxTurns` (reported as the max-steps error); an error result mentioning "not logged in" gives `NotLoggedInError`; `startup_failure_reason: resume_target_not_found` gives `ErrSessionNotFound`; any other error is `claude code: <message>`. No result line gives an error with the exit status and stderr tail.

Usage accounting: prompt tokens are `input_tokens + cache_creation_input_tokens + cache_read_input_tokens` from `message_start`, completion tokens are `output_tokens` from the last `message_delta`; one `usage` event per API message, total is their sum. Assistant lines carry a stale snapshot and are not used (D25).

Sessions and resume (`converse`): the first interactive turn starts a session with `--session-id <uuid>`; later turns use `--resume <uuid>`. The user message is prefixed with a `<conversation>` transcript of stored user and assistant texts Claude Code has not seen (`Seen` counts stored messages already in its session). A different provider name starts a new session with the whole history. `ErrSessionNotFound` on resume runs the turn again in a new session with the whole history and emits one warning. `claudecode.Run` returns `kept` (Claude Code holds the session); it is false when the run ended before a session could exist, and then `Conversation.ClaudeCode` is left as it was. Those cases: the context was already cancelled; the binary was not found; the MCP server or its config file could not be set up; the process could not start (including a system prompt too large for the argument list); the init line reported the tool server as not connected; the process exited without a result line; the result is a not-logged-in error; the result is `resume_target_not_found`; the turn was cancelled before the init line showed the server connected. Any other result, including other errors and a cancellation after the server connected, keeps the session. The system prompt is passed on every launch with the snapshot off.

Failure handling: binary not found (message names the search directories), prompt too large, MCP not connected, not logged in, turn limit, process exit without result, and cancellation (context error, not wrapped). Provider errors are wrapped as `provider <name>: ...`. Rate limit warnings do not fail the run.

## Adding a second bridge

D30: a second bridge (Codex CLI through `codex app-server`, where the host keeps the loop and receives tool calls one at a time) plugs in at the `llm` client level, not by generalising `claudecode` or `mcp`. The only code shared with the Claude Code bridge is the per-call tool function (`run.callTool` and `runTool` in `internal/agent/run.go`: allowed-tool check, subagents, registry, events). Today `RunParams.Client` is a concrete `*llm.Client` and `dispatch` chooses by `Provider.Type`, so a second bridge needs a seam there first; none exists. ROADMAP.md asks to check the provider's current terms for third-party clients before starting.
