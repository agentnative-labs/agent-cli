# agent-cli

A minimal personal coding agent for the terminal. It talks to any OpenAI compatible Chat Completions endpoint, gives the model five tools (`read`, `write`, `edit`, `bash`, `outline`) plus an `agent` tool for delegating to subagents, an opt-in `image` tool for image generation and an opt-in `webfetch` tool for reading web pages, and checks every shell command with `agent-guard` before it runs.

Run it without a subcommand for an interactive chat in the terminal, or use `run` for headless plain text or NDJSON output.

## Install

The toolchain is pinned in `mise.toml`.

```sh
mise install
mise run build      # bin/agent-cli
mise run test       # go test -race ./...
mise run lint
```

Coding agents read large files poorly, so every `.go` file, tests included, stays at or under 400 lines and every non-test function at or under 80 lines. `mise run lint` enforces both (revive `file-length-limit` and `funlen` in `.golangci.yml`).

## Quick start

The build leaves the binary at `bin/agent-cli`: run it as `./bin/agent-cli`, or copy it to a directory on your `PATH` (the `mise run cp` task does that, but it is hardcoded to the owner's `~/.local/bin`, so edit `mise.toml` before using it).

The `bash` tool needs the external `agent-guard` command: the guard fails closed, so without it every `bash` call is refused (see [Guard contract](docs/guide/configuration.md#guard-contract)).

Put a minimal config in `$XDG_CONFIG_HOME/agent-cli/config.yaml` (or `~/.config/agent-cli/config.yaml`) and export the key variable it names:

```yaml
default_model: sonnet            # alias or provider/model-id; required
providers:
  openrouter:
    base_url: https://openrouter.ai/api/v1
    api_key_env: OPENROUTER_API_KEY     # name of the env var holding the key
models:
  sonnet: openrouter/anthropic/claude-sonnet
```

```sh
agent-cli                                                # interactive chat
agent-cli run "fix the failing test in ./internal/foo"   # headless run
agent-cli doctor                                         # check config, keys and external programs
```

`doctor` shows which external programs are found. All are optional except `agent-guard` for the `bash` tool (and a provider to talk to).

## Features

- [Providers, profiles and machine-local config](docs/guide/configuration.md#config-file): any Chat Completions endpoint, role aliases that switch every agent with one command.
- [Claude Code provider](docs/guide/configuration.md#claude-code-provider): run agents through the installed Claude Code CLI.
- [ChatGPT plan](docs/guide/configuration.md#chatgpt-plan) (preview): sign in with `agent-cli login` or `/login` and use the plan's models instead of an API key.
- [Plan usage](docs/guide/chat.md#chat-tui): the chat footer shows the 5 hour and weekly usage of a Claude Code or ChatGPT plan, from data the provider already sends.
- [Chat keys and slash commands](docs/guide/chat.md#chat-tui): inline chat with an agent list, `/agent`, `/model`, `/profile`, `/reviewed` and `/skill:NAME`.
- [Queued messages](docs/guide/chat.md#chat-tui): type while a turn runs; enter on an empty input sends them now.
- [Agents and subagents](docs/guide/agents.md#agents): Markdown agent files and the `agent` tool for delegation.
- [Review gate](docs/guide/agents.md#review-gate): a chat turn that changed code ends only after a review agent saw it, at most `limits.max_reviews` reviewer runs per message; `/reviewed` accepts the rest.
- [Skills](docs/guide/agents.md#skills): agentskills.io layout with a catalog the model reads.
- [Images](docs/guide/tools.md#images) and [image generation](docs/guide/tools.md#image-generation): read and attach images, opt-in `image` tool.
- [Outline](docs/guide/tools.md#outline): symbol ranges of one source file through Universal Ctags.
- [Web fetch](docs/guide/tools.md#web-fetch): opt-in `webfetch` tool with a headless browser fallback.
- [Sessions](docs/guide/chat.md#sessions): chats stored per directory, resumed with `--continue` or `--resume`.
- [The guard](docs/guide/configuration.md#guard-contract): every `bash` call is checked by `agent-guard` first.

## Subcommands

| Command | Purpose |
| --- | --- |
| `agent-cli` | interactive chat, see [Chat TUI](docs/guide/chat.md#chat-tui) |
| `agent-cli run` | headless run with plain text or `--json` NDJSON output, see [Usage](docs/guide/chat.md#usage) |
| `agent-cli agents` | active profile, loaded agents, skills and load warnings, see [Agents](docs/guide/agents.md#agents) |
| `agent-cli sessions` | stored chats, see [Sessions](docs/guide/chat.md#sessions) |
| `agent-cli profile` | show, store or clear this machine's or this project's profile, see [Profiles](docs/guide/configuration.md#profiles) |
| `agent-cli doctor` | what features need outside the binary, see [Doctor](docs/guide/tools.md#doctor) |
| `agent-cli login` | sign in to a ChatGPT plan provider in the browser (preview), see [ChatGPT plan](docs/guide/configuration.md#chatgpt-plan) |
| `agent-cli models` | list the models the providers offer now, to update `models` and `context`, see [Listing models](docs/guide/configuration.md#listing-models) |
| `agent-cli tool` | run a tool by hand and see what the model gets, or list tools with usage counts, see [Running a tool by hand](docs/guide/tools.md#running-a-tool-by-hand) |
| `agent-cli logout` | sign out of it and remove the stored tokens |
| `agent-cli completion` | print a zsh or bash completion script, see [Shell completion](docs/guide/chat.md#shell-completion) |
| `agent-cli version` | print the version |

Shell completion, in zsh after `compinit`: `if [ -x "$HOME/.local/bin/agent-cli" ]; then source <("$HOME/.local/bin/agent-cli" completion zsh); fi`; in bash: `if [ -x "$HOME/.local/bin/agent-cli" ]; then eval "$("$HOME/.local/bin/agent-cli" completion bash)"; fi`

## Documentation

User guide:

- [Configuration](docs/guide/configuration.md): config file, providers, Claude Code provider, profiles, machine-local configuration, live reload, guard contract
- [Chat and sessions](docs/guide/chat.md): command line usage, chat TUI, attachments, pastes, slash commands, sessions
- [Agents and skills](docs/guide/agents.md): agent files, subagents, instructions, skills
- [Tools](docs/guide/tools.md): tool output, images, image generation, outline, web fetch, doctor

Development:

- [docs/architecture.md](docs/architecture.md)
- [docs/providers.md](docs/providers.md)
- [docs/tui.md](docs/tui.md)
- [docs/testing.md](docs/testing.md)
- [docs/decisions.md](docs/decisions.md)
- [ROADMAP.md](ROADMAP.md)
- [AGENTS.md](AGENTS.md)

## Not included

- MCP client support. The internal MCP server exists only to serve agent-cli's tools to the Claude Code provider.
- Context compaction
- Session retention (stored sessions are never deleted)
- Approval prompts
- Sandboxing
- Web search
- Telemetry
