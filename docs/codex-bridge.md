# Codex CLI bridge: plan

Status: planned, not implemented. Build it when the owner asks (the trigger is the ChatGPT plan limit: the `chatgpt` provider has its own, lower limit, while the Codex CLI on the same plan lasts longer).

## Why
The `chatgpt` provider (D73 to D75) already uses the ChatGPT plan through the Responses API, but its usage limit is lower than the Codex CLI's. A provider of type `codex` runs an agent through the Codex CLI installed on the machine, the same way `claude-code` runs Claude Code (D22).

## Reference
A working TypeScript bridge for the pi agent: `~/dotfiles/pi/extensions/codex-bridge` (`client.ts`, `bridge.ts`, `protocol.ts`, `transcript.ts`). It uses `codex app-server` with `dynamicTools`. Its measured quirks are listed under Spike.

## Design
1. Config: provider type `codex` (named constant) with optional `command`, default `codex` from PATH. Example for the binary bundled with the ChatGPT desktop app (a shell wrapper that execs `CodexCLI.app/Contents/MacOS/codex`):

   ```yaml
   providers:
     codex:
       type: codex
       command: /Applications/ChatGPT.app/Contents/Resources/codex-cli/bin/codex
   ```

   `base_url`, `api_key_env`, `headers` and `append_system_prompt` are rejected on it. The `Command` field stops being claude-code only (config.go comment and the unknown type error change with it). Two more places change: the OpenAI type error at internal/config/config.go:209 ("command and append_system_prompt need type claude-code") and the test internal/config/config_test.go:110, which uses `type: codex` as its unknown type case.
2. Interface: `codex app-server`, newline-delimited JSON-RPC over stdio without a "jsonrpc" field. `initialize` with `capabilities.experimentalApi: true` (required by `dynamicTools`), then the `initialized` notification.
3. New package `internal/codex`: starts the process with cwd = run cwd, an allowlisted environment (HOME, PATH, CODEX_HOME, proxies, locale, TMPDIR; no OPENAI_* or CODEX_API_KEY; never reads `~/.codex/auth.json`, Codex signs in itself), its own process group (SIGTERM, then SIGKILL), a stderr tail for errors, request ids, init and request timeouts, and a warning below a tested version. Unknown server requests are answered with error -32601.
4. Tool calls, callback style: every `item/tool/call` request (`threadId, turnId, callId, tool, arguments`) is handled in its own goroutine through the same path as the Claude bridge's MCP handler `bridgedCall` (internal/agent/bridge.go), which the Codex handler reuses or mirrors, not `runTool` directly. `bridgedCall` enforces the D29 cap of 4 concurrent `agent` calls and drops calls arriving after cancel, then calls `callTool` (run.go), which emits tool started and runs `runTool` (guard, locks, output reduction, events, tool log). The result is answered with `{contentItems: [{type: "inputText", text} | {type: "inputImage", imageUrl}], success}`. Codex keeps the request open, so answering inline needs no settle window or history sync (the pi bridge needed a 100 ms window because its host keeps the loop). This reverses the placement in D30 (llm client level); the new decision record says so.
5. Thread and turn: `thread/start` with `cwd`, `model`, `baseInstructions` = agent-cli system prompt, `dynamicTools` from the agent's tool definitions, `isolatedDynamicTools: true` if the spike confirms it, and always `sandbox: "read-only"` and `approvalPolicy: "never"`, because `apply_patch` cannot be disabled and a built-in tool would bypass the guard (D23). `turn/start` with text and image inputs, `model` and `effort` (validated against Codex effort values, like `claudecode.Efforts`).
6. Process per turn, like D27: headless `run` and every subagent start one app-server process; the interactive primary starts one per turn and continues its thread with `thread/resume <id>`, stored in the session file, so a chat survives an agent-cli restart. A provider, model, prompt or tool change, or a failed resume, starts a new thread and sends earlier messages as a transcript block.
7. Events: `item/agentMessage/delta` to text delta, `item/reasoning/summaryTextDelta` and `item/reasoning/textDelta` to reasoning delta, `thread/tokenUsage/updated` to usage using only the `last` figures once per model request (the turn summary sums usage events, D21), `turn/completed` (completed, interrupted, failed) to reply, interrupted or error, `error` to warning. Also emit waiting and streaming started like the Claude bridge so the TUI status matches.
8. Limits and cancel: count model steps; at `limits.max_steps` send `turn/interrupt` and return the max steps error. Esc sends `turn/interrupt` once the turn id is known (also when it arrives after the cancel), then stops the process.
9. Glue in `internal/agent`: `dispatch` branches on type `codex` to new sibling files of `bridge.go` (claudecode is not generalised). `endpoint()` in `subscriptions.go` must exempt `codex` like `claude-code`.
10. cmd: `doctor` finds the binary and runs `codex login status`; `models` prints a note for this type (model values are passed through) and its list is not cached; `modelwarn` skips the id check.
11. Tests: a fake `codex` executable in `internal/codextest` (like `internal/claudecodetest`) speaking the app-server protocol with scripted turns, tool calls, deltas, usage, failures and interrupts. Tests never run the real binary; one opt-in live test is allowed.
12. Docs in the same change: docs/guide/configuration.md (provider), docs/providers.md (bridge internals), docs/architecture.md, a new decision record (supersedes the placement in D30, records the spike measurements and the terms check), the "Deferred" entry in decisions.md, the AGENTS.md package list, README provider list, and this file and its ROADMAP entry removed, together with the AGENTS.md Docs line for codex-bridge.md and the link appended to the D30 paragraph in docs/providers.md.

## Spike (first task, against the real binary)
- Codex version; record it as the tested version.
- `isolatedDynamicTools: true`: are all built-in tools absent, including `apply_patch`, web search, `collaboration.*` and the user's MCP servers?
- If isolation does not work, use the pi recipe: `--disable` for shell_tool, sleep_tool, unified_exec, view_image, image_generation, multi_agent, apps, browser_use, computer_use, goals, tool_suggest, plugins; `-c web_search="disabled"`, `project_doc_max_bytes=0`, `include_permissions_instructions=false` (otherwise the model refuses agent-cli's edit and write tools), `include_environment_context=false`, `include_apps_instructions=false`, `include_collaboration_mode_instructions=false`; rewrite every model's `multi_agent_version` to "disabled" in the output of `codex debug models` and pass it as `-c model_catalog_json=<file>`; disable each MCP server found with `config/read` through `thread/start` `config.mcp_servers.<name>.enabled=false` (an empty table does not clear them, Codex merges tables).
- A dynamic tool call round trip, with text and with an image result.
- How often `thread/tokenUsage/updated` fires per model request.
- `turn/interrupt`: is the thread usable afterwards?
- Start-up plus `thread/resume` latency; does app-server exit when stdin closes?
- Current OpenAI terms for driving the Codex CLI from a personal tool on a ChatGPT plan; record the source in the decision (the general Terms of Use forbid programmatic extraction of Output; no Codex-specific rule was found on 2026-12-21).

## Known limits of v1
- Double Enter "send now" (D59) does nothing on Codex: a queued message waits until the turn ends (D60). Mapping it to `turn/interrupt` is possible later.
- `models` does not list Codex models (`codex debug models` could later).
