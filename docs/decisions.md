# Decisions

Numbered record of what the owner and the designer decided. Rationale is given only where it was recorded. Provider observations are in [providers.md](providers.md), structure in [architecture.md](architecture.md).

## Product and scope

D1. agent-cli is a personal, minimal coding agent CLI. A previous attempt by the owner in Rust grew to about 30,000 lines (12,000 of them a vendored TUI, about 4,000 a permission and sandbox system) before subagents or skills existed, and was abandoned, so minimalism is a requirement and the lint size limits enforce it. Code: `.golangci.yml`, `mise.toml`.

D2. OpenAI-compatible Chat Completions with streaming and tools is the only HTTP protocol. It is the surface every targeted backend implements (the owner's gateways and OpenRouter). The client is hand written instead of using an SDK because real backends deviate from the schema (missing tool call index or id, reasoning text in `reasoning_content` or `reasoning`, usage on different chunks, no `[DONE]`), and tolerating that in owned code is shorter than working around an SDK. Code: `internal/llm/client.go`, `internal/llm/stream.go`.

D3. Not planned (see ROADMAP 'Not planned'): an MCP client, context compaction, approval prompts, sandboxing, telemetry or any data collection, a web search tool. Deferred, not built today: a web fetch tool (agents use curl and a headless browser CLI through bash) and session retention (stored sessions are never deleted).

## Safety model

D4. Which shell commands may run is decided by the external `agent-guard` binary per agent name, called before every bash execution and failing closed on any error. A command that is not valid UTF-8 is blocked before the guard is asked, because JSON encoding would change the bytes the guard sees. Code: `internal/guard/guard.go`, `internal/tool/bash.go`.

D5. File tools (read, write, edit) are deliberately not guarded; the per-agent tool list is the only control, so an agent without `write` cannot write. Code: `internal/tool/read.go`, `internal/tool/write.go` (no guard call), `internal/agent/definition.go` (`baseTools`).

D6. User-level agent and skill definitions win over project-level ones with the same name. File tools are unguarded and a cloned repository must not be able to replace the owner's agents. The same rule lets a user-level `default` agent replace the embedded one, while a project-level `default` cannot. Code: `internal/agent/load.go` (`loadDir`), `internal/skill/skill.go` (`Discover`).

D7. Environment variables that hold provider API keys, and variables referenced in provider headers, are removed from the bash tool's child environment, so content read by an agent cannot make it print the keys. Code: `internal/config/config.go` (`SecretEnv`), `internal/tool/bash.go` (`HiddenEnv`).

D8. Read, write and edit refuse non-regular files. A FIFO or a terminal device would block forever and ignore cancellation. Code: `internal/tool/files.go` (`checkRegular`).

## Agent loop

D9. Tool calls of one assistant message run concurrently (bounded to 8) unless the message contains a write or edit, in which case all run sequentially in call order, because the model may rely on that order. Results are always appended in call order. Write and edit hold a process-wide lock keyed by canonical path and write through a temp file and rename. Code: `internal/agent/run.go` (`execute`), `internal/tool/files.go`.

D10. Every assistant tool call id has exactly one tool message before the next request, including after cancellation, failure and session resume; otherwise the provider rejects the next request. Code: `internal/agent/run.go` (`execute`), `internal/agent/history.go` (`RepairHistory`).

D11. Subagents run in process with a fresh conversation, their own model and tool list, at most three runs deep (the primary counts as one), with callable agents restricted by the caller's tool list and an optional per-call model alias. Code: `internal/agent/subagent.go`.

D12. Configuration, agent definitions and skills are reloaded as one immutable snapshot at the start of every agent run (each primary turn and each subagent call), so edits apply on the next call without a file watcher. Instruction files (`AGENTS.md`) are not part of the snapshot: they are read from disk again whenever a run builds its system prompt. A failed load keeps the last good snapshot and emits one warning. Measured cost of a load with 6 agents and 11 skills: about 0.4 ms. Code: `internal/agent/reload.go`, `internal/agent/definition.go` (`SystemPrompt`).

D13. Instruction files are the user-level `~/.agents/AGENTS.md`, then every `AGENTS.md` from the git root down to the working directory. They go to every agent including subagents, because subagents need the project's conventions and the primary should not have to repeat them. Code: `internal/agent/definition.go` (`SystemPrompt`, `instructionDirs`).

D14. Bash output reduction is generic only: ANSI and carriage return cleanup, collapsing repeated lines, a per-line cap, a total cap with head and tail, and a spill file holding the full cleaned output when content was dropped. Command-specific output parsers were rejected: in the tool that inspired this, they are where hidden compiler errors and dropped test lines came from. Code: `internal/tool/reduce.go`, `internal/tool/spill.go`.

D15. The skills catalog can be switched off per agent (`catalog: false`), lists each skills directory once and omits skills the agent already preloads, because of measured prompt cost. Skills with `disable-model-invocation: true` are hidden from catalogs but can be preloaded, which is how always-on rules are attached to a single agent. Code: `internal/agent/definition.go` (`skillsCatalog`), `internal/skill/skill.go`.

## Sessions and TUI

D16. Sessions are JSON files in the XDG state directory, one per conversation, saved after every turn, with the system prompt not persisted (it is rebuilt from current definitions). Only the TUI uses sessions; headless `run` does not. Code: `internal/session/session.go`, `internal/tui/model.go` (`finishTurn`).

D17. The TUI is inline (no alternate screen). Finished output goes to the terminal's native scrollback so native scrolling and copying work and render cost does not grow with the conversation; nothing in `View` iterates over past messages. Code: `internal/tui/view.go`, `internal/tui/print.go`.

D18. State logic lives in a pure reducer, separate from the Bubble Tea model. Events from all goroutines are appended to a mutex-protected buffer and drained on a tick that runs only during a turn, so correctness does not depend on the UI library's behaviour under concurrent sends. Code: `internal/tui/reducer.go`, `internal/tui/model.go` (`eventBuffer`, `tick`).

D19. The scrollback shows the primary agent's conversation only. Subagent tool lines are kept in a bounded per-run log shown in a detail view on demand, and each subagent run prints one finish line. Delegating turns flooded the conversation. Code: `internal/tui/activity.go`, `internal/tui/reducer.go` (`finishRun`).

D20. Markdown rendering is limited to a line-based subset (bold with `**`, inline code, headings, fenced blocks) and colours come from the terminal's 16-colour palette so they follow the user's theme. Tables, links, italics and syntax highlighting are out. Code: `internal/tui/markdown.go`, `internal/tui/styles.go`.

D21. The turn summary reports the whole turn (all requests of all agents); the context meter reports only the primary agent's most recent request against the configured context window. There is no compaction; the meter only changes colour at 70 and 90 percent. Code: `internal/tui/reducer.go` (`turnSummary`), `internal/tui/session.go` (`contextMeter`).

## Claude Code bridge

D22. A provider of type `claude-code` runs an agent through the Claude Code CLI installed on the machine. Claude Code runs the model loop for one agent run with its built-in tools disabled, and agent-cli serves its own tools to it through an MCP server inside the agent-cli process on 127.0.0.1, so the guard, locks, output reduction, events and subagents are unchanged. Code: `internal/agent/bridge.go`, `internal/claudecode/process.go`, `internal/mcp/server.go`.

D23. Rejected: letting Claude Code run its own built-in tools, because agent-cli's guard, reduction and status would be bypassed; and placing a local relay in front of Claude Code's API traffic to capture tool calls, because the subscription token would pass through agent-cli, which Anthropic's documentation forbids, and the approach is fragile. Code: none.

D24. The bridge never reads, stores, logs or forwards Claude credentials, never sets `ANTHROPIC_BASE_URL`, and builds the child environment from an allowlist. Anthropic's documentation allows a user to sign in to the unmodified binary with their own subscription and forbids third parties from routing requests through plan credentials on behalf of users; it does not explicitly address a personal tool driving `claude -p`, so using this provider is the user's own decision. Code: `internal/claudecode/process.go` (`inheritedEnv`, `environment`).

D25. Measured on Claude Code 2.1.341: a one-word reply takes about 2.1 to 2.6 seconds per process; MCP calls from one assistant message run concurrently only for tools marked `readOnlyHint: true`, so that hint is set on read, bash and agent purely as a concurrency switch; a silent MCP call is abandoned after a timeout unless the tool timeout variables are raised (they are set to two hours); a failed `tools/call` is not retried; when the MCP server is unreachable Claude Code continues without tools, so the run is failed unless the init event reports the server as connected; `assistant` events are emitted per content block with a stale output count, so usage is taken from `message_start` and `message_delta`. Code: `internal/agent/bridge.go` (`concurrentTools`), `internal/claudecode/process.go`, `internal/claudecode/stream.go`.

D26. `append_system_prompt` (default true) chooses between appending the agent prompt to Claude Code's own prompt and replacing it. Replacing saves about 2,400 prompt tokens per request; whether it is billed differently on a subscription is not known, which is why it is an option. Code: `internal/config/config.go` (`AppendsSystemPrompt`), `internal/claudecode/process.go` (`arguments`).

D27. The interactive primary uses Claude Code's own session (`--session-id`, then `--resume`), with the system prompt snapshot turned off so prompt edits apply on resumed turns (measured: with the default snapshot a changed prompt is ignored on resume). agent-cli records only user and final assistant text for bridged turns and tracks how many messages Claude Code has seen, sending the rest as a transcript block when the provider changes or resume fails. Session files live under `~/.claude/projects/` and intentionally appear in Claude Code's own resume list. Code: `internal/agent/bridgechat.go`, `internal/claudecode/process.go`.

D28. The MCP token travels in a 0600 temp file that is removed as soon as Claude Code reports the server connected, because an agent's own read or bash tool could otherwise read it and call the server as its parent. Code: `internal/claudecode/process.go` (`writeMCPConfig`, `Run`).

D29. At most four `agent` tool calls run at once within one bridged run, since each may start another `claude` process. The cap is per run, not global, so nested bridged runs cannot deadlock. Code: `internal/agent/bridge.go` (`maxBridgedSubagents`).

D30. A second bridge (Codex CLI through `codex app-server`, where the host keeps the loop and receives tool calls one at a time) should plug in at the `llm` client level, not by generalising the Claude Code bridge. Only the per-call tool function is shared. Code: not implemented; see ROADMAP backlog and [providers.md](providers.md).

## Images

D32. The `read` tool recognises PNG, JPEG, GIF and WebP by sniffing the file's first bytes, not by extension, and returns the image to the model with a one-line text description instead of refusing it as binary. Any other binary file is refused as before; a file with an image extension that does not sniff as an image is handled as whatever it sniffs as. Images over 1,568 pixels on the long edge or 3.5 MiB are scaled and re-encoded; files over 20 MiB and images over 8,000 pixels on a side or 40 megapixels are refused; at most two decodes run at once. EXIF orientation is not applied (known limitation). Code: `internal/tool/read.go`, `internal/tool/image.go`.

D33. Images are shown to the model only during the turn in which they were read; when the turn ends (success, failure or cancellation) their bytes and the message carrying them are dropped from the conversation, and the tool result's text says so, so the model reads the file again when it needs the image later. This is the one deliberate exception to "no compaction" (D3), chosen by the owner because images are re-sent on every request and cost up to tens of thousands of prompt tokens each on some models (providers.md). Session files therefore never contain image data, and a resumed session has none. Code: `internal/agent/run.go` (`loop`), `internal/llm/image.go` (`WithoutImages`), `internal/session/session.go` (`Recorder.Save`).

D34. On OpenAI-compatible providers a `tool` message carries text only, because some backends silently drop images there. After all tool messages of an assistant turn, one user message (never one per tool result) carries that turn's images, each preceded by a short text label. The message is marked synthetic: it is not the user's text, so the title, the resume recap and the bridge transcript skip it. Code: `internal/agent/images.go`, `internal/llm/image.go` (`wireMessages`).

D35. On the Claude Code bridge the image goes into the MCP `tools/call` result as an image content block next to the text block. Claude Code keeps its own transcript, so D33's dropping does not apply inside a bridged conversation. Code: `internal/agent/bridge.go` (`bridgedCall`), `internal/mcp/server.go` (`toolsCall`).

D36. If a provider request fails while the conversation holds images from the current turn, the images are dropped before the error is returned, so a model or backend without image support cannot leave the conversation permanently unusable. Code: `internal/agent/run.go` (`loop`).

## Process

D31. Size figures quoted while building (per-task line budgets, a 5,000 line total) were planning estimates, not rules. The enforced limits are the lint limits only (400 lines per file, 80 per non-test function). Code: `.golangci.yml`.

## Deferred

- Image input phase 2: attaching images to the user's own message. Reading image files with the read tool is done (D32 to D36); phase 2 reuses `tool.ProcessImage`, `llm.Message.Images` and `llm.WithoutImages`. Open point: vision capability per model.
- Outline tool for large files across TypeScript, JavaScript, PHP, Python, Go and Rust (a tree-sitter port versus optional universal-ctags).
- `webfetch` tool.
- Codex CLI bridge (see D30).
- Path checks for file tools in agent-guard.
- Session retention.
