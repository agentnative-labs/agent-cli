# Roadmap

## Now

Slices in order.

1. Core: config, streaming client, tools (read, write, edit, bash), agent-guard integration, agent loop, headless `run`. Done.
2. Agent definitions from `.agents/agents`, subagent tool with per-agent models and optional per-call model, user-level and project-level AGENTS.md, skills catalog from `.agents/skills`. Done.
3. Chat TUI with per-agent status lines and live timers. Done.
4. Resumable chat sessions (`--continue`, `--resume`, `sessions`), context usage meter, live reload of config, agents, AGENTS.md and skills per agent run, enforced file and function size limits. Done.
5. Port the owner's agent prompts and skills to `~/.agents`.
6. Tool output reduction (ANSI and carriage return cleanup, repeat collapsing, line and total caps, full-output spill file), AGENTS.md discovery from the git root down to cwd, the TUI layout with rules, info line and agent list, and tolerant session listing. Done.
7. Claude Code bridge phase 1: a `claude-code` provider type that runs one-shot agent runs (subagents, `agent-cli run`) through the installed Claude Code CLI, with agent-cli's tools served over an in-process MCP server. Done.
8. Claude Code bridge phase 2: the interactive primary agent through Claude Code session resume, with a transcript block for turns Claude Code has not seen and a new session when a resume fails. Done.
9. Queued messages on the Claude Code bridge: stdin stays open for the chat's primary, queued messages are written to the running process, and enter on an empty input interrupts it (D62 to D65). Done.
10. `/agent NAME` switches the chat's primary agent between turns (D67). Done.
11. `/skill:NAME [MESSAGE]` attaches a skill to one chat message, hidden skills included (D69). Done.
12. Subscription sign-in, slice 1: `chatgpt` provider type, browser sign-in with `login` and `logout`, tokens in the keychain or a 0600 file, refreshing token source (D73). Done.
13. Subscription sign-in, slice 2: `chatgpt` model requests through the Responses API with a per-request token source from a per-process cache, `/login` and `/logout` in the chat, sign-in state in `doctor` (D74, D75). Done.
14. Shell completion for zsh and bash, generated from one table, values from a hidden quiet `__complete` subcommand (D77). Done.
15. Model cache: `agent-cli models` stores the lists for full-id completion and a start-up warning about an unknown model id (D79). Done.
16. `/model [REF|default]` shows or changes the primary agent's model for the running chat, with completion and the unknown model warning (D80). Done.

The benchmark slice (cold start, overhead before first request byte, guard overhead per bash call, render cost per streamed token) is no longer in this list: the owner runs the comparison against pi himself.

## Backlog

- Connect OpenAI directly and repeat the prompt token measurement. Through the owner's 9Router gateway a one-word user message, with no system prompt sent by the client, was billed far more prompt tokens than through OpenRouter (309 including agent-cli's own prompt and tools). Raw requests without any system prompt or tools were billed 2,491 prompt tokens non-streaming and 4,491 streaming on an OpenAI-backed model alias, and 2,032 streaming on a DeepSeek-backed alias. The source of the extra tokens is unknown.
- Image input is done: image files read with the `read` tool (D32 to D36) and images attached to the user's own message from the clipboard on macOS (D37 to D43). Open point: vision capability per model.
- Image generation is done: the opt-in `image` tool writes an image from the provider's images endpoint to a file (D66).
- Clipboard images on Linux.
- Session retention. Stored sessions are never deleted today.
- Web fetch is done: the opt-in `webfetch` tool reads a page with a plain request and falls back to lightpanda or a headless Chromium family browser (D70).
- `agent-cli doctor` is done: it reports what the features need outside the binary and never blocks the CLI.
- `agent-cli models` is done: it lists the live models of the providers and flags config entries they no longer offer or whose `context` differs (D76).
- Path checks for the file tools in agent-guard (today only shell commands are guarded; the per-agent tool list is the only control for write and edit).
- Import agent-guard as a library instead of spawning it per bash call, if the measured spawn overhead matters.
- Outline is done: the default `outline` tool lists one file's symbols with line ranges through the optional external Universal Ctags, with nothing indexed or cached (D71).
- Document reading: extend the `read` tool so that binary document files (docx, odt, epub, rtf) are converted to Markdown through the optional external `pandoc` (found like ctags, converted fresh on every call, nothing cached) and paged like text; `doctor` reports whether `pandoc` is installed. Pandoc does not read PDF; PDF would need `pdftotext` (poppler) and is a separate decision. Old `.doc`, `.xlsx` and `.pptx` stay out.
- Background subagents: runs that continue after the agent call returns and report their result through the primary's inbox with their own `Source` (D61).
- Codex CLI bridge: planned in [docs/codex-bridge.md](docs/codex-bridge.md); built when the owner asks (open question: whether the Codex CLI really lasts longer than the `chatgpt` provider on the same plan; the plan limits are shared).

## Not planned

MCP client support, context compaction, plugins, hooks, approval prompts, sandboxing, telemetry or any data collection, a web search tool.
