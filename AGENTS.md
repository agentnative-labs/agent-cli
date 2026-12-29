# agent-cli

A minimal personal coding agent CLI in Go: an OpenAI-compatible Chat Completions client (or a Claude Code bridge) with read, write, edit, bash and subagent tools, an inline chat TUI and a headless `run`.

## Checks
Only mise runs the toolchain: `mise run fmt`, `mise run lint`, `mise run test` (race detector), `mise run build`, `mise run release-check` (validates `.goreleaser.yaml`), `mise run snapshot` (builds all release targets into dist/ without publishing); anything else through `mise exec -- go ...`. `mise run release` runs only in CI. Never run `mise run cp` (it installs into the owner's `~/.local/bin`).

## Rules
- Lint allows at most 400 lines per `.go` file (tests included) and 80 lines per non-test function. Split files by topic; never raise the limits.
- No new module dependencies without the owner's approval.
- A behaviour change updates the matching file under docs/guide/ (user facing) and under docs/ (internals) in the same change. README.md changes only when a feature, subcommand or install step is added or removed, and stays under about 150 lines.
- No magic values: tool names, event kinds, flag and environment names, statuses and limits are named constants.
- Comments explain why, not what. No to-do markers in comments. No em dash characters anywhere in the repository.
- Tests never touch the real home, user config, state directory, `~/.agents` or `~/.claude`, and never run the real `claude` binary (one opt-in live test excepted). Locations are injectable for that reason.
- In the TUI, text from a model, a tool or a stored session is sanitised of control characters first (`sanitize` in internal/tui).
- API keys are referenced by environment variable name only; they never appear in logs, errors, events, session files or the bash tool's child environment. OAuth tokens of subscription providers live only in the credential store and are never written elsewhere.
- Minimal by intent: no speculative options, plugin points or abstractions without a second user.
- Keep it small: every addition must justify its size; prefer deleting code to adding options.

## Packages
- cmd/agent-cli: entry point, flags, subcommands (`run`, `agents`, `sessions`, `doctor`, `login`, `logout`, `models`, `tool`, `completion`, `version`), chat start-up
- internal/agent: run loop, definitions, snapshot loader, subagents, Claude Code bridge glue
- internal/claudecode: starts the `claude` CLI, its environment and stream-json parser
- internal/claudecodetest: fake `claude` executable for tests
- internal/config: config.yaml, providers, model references, limits
- internal/frontmatter: YAML frontmatter splitting
- internal/guard: agent-guard hook client, fails closed
- internal/llm: streaming Chat Completions client and SSE parser
- internal/llmtest: fake Chat Completions server for tests
- internal/mcp: minimal MCP server over HTTP that serves tools to the bridge
- internal/modelcache: on-disk cache of the provider model lists that `models` fetched, read by completion and the start-up check
- internal/oauth: provider independent browser sign-in: PKCE, loopback callback, token requests, credential stores (macOS keychain, files)
- internal/session: stored chat sessions
- internal/snapshot: content snapshots of a project tree in a private git directory, and the pins that keep a live run's trees
- internal/skill: skill discovery
- internal/subscription: subscription provider descriptions (ChatGPT), login, logout, the refreshing token source and its per-process cache
- internal/tool: read, write, edit, bash, outline, image, webfetch, changes, output reduction, registry
- internal/toollog: append-only usage log of tool calls (names and outcome only) and its reader
- internal/tui: inline Bubble Tea chat, reducer, rendering

## Docs
- docs/architecture.md: before changing the run loop, loader, tools, events or concurrency
- docs/decisions.md: before reversing or extending a design choice, or adding a feature
- docs/providers.md: when touching internal/llm, the claude-code provider or adding a provider
- docs/tui.md: when touching internal/tui
- docs/testing.md: before writing or running tests
- docs/host.md: before changing a launch flag, the session file, `agents --json`, `doctor --json` or `run --bare`
- docs/guide/configuration.md: when changing the config file, providers, profiles, machine-local config, live reload or the guard contract
- docs/guide/chat.md: when changing command line usage, the chat TUI, slash commands, attachments, pastes or sessions
- docs/guide/agents.md: when changing agent files, subagents, instruction loading or skills
- docs/guide/tools.md: when changing a tool, its output reduction or `doctor`
- docs/codex-bridge.md: plan for the Codex CLI bridge; read before building it
- README.md: short overview, install, quick start and the feature and subcommand lists; update only when one is added or removed
