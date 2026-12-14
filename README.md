# agent-cli

A minimal personal coding agent for the terminal. It talks to any OpenAI compatible Chat Completions endpoint, gives the model four tools (`read`, `write`, `edit`, `bash`) plus an `agent` tool for delegating to subagents, and checks every shell command with `agent-guard` before it runs.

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

## Configuration

`$XDG_CONFIG_HOME/agent-cli/config.yaml`, or `~/.config/agent-cli/config.yaml`. Unknown keys are rejected.

```yaml
default_model: sonnet            # alias or provider/model-id; required
default_agent: default           # optional; primary agent for `run`
providers:
  openrouter:
    base_url: https://openrouter.ai/api/v1
    api_key_env: OPENROUTER_API_KEY     # name of the env var holding the key
    headers:                            # optional; values may contain ${ENV_VAR}
      X-Title: agent-cli
models:
  sonnet: openrouter/anthropic/claude-sonnet
guard:
  command: agent-guard           # default
  timeout: 10s                   # default
limits:
  max_steps: 100                 # model round trips per run
  stream_idle_timeout: 180s
  bash_timeout: 120s
  bash_max_timeout: 30m
context:                         # optional; context window in tokens, for the chat's ctx meter
  sonnet: 200000                 # by alias
  openrouter/openai/gpt-5: 272000   # or by provider/model-id
```

A model reference that is not an alias is split at the first slash: `openrouter/google/gemini-pro` is provider `openrouter`, model `google/gemini-pro`. The `context` window of an agent's model is looked up by the reference as written, then by its resolved `provider/model-id`.

### Live reload

The config file, agent files, AGENTS.md files and skills are read again at the start of every agent run: each chat turn, each `run`, and each subagent call. An edit applies from the next run, also within a turn; runs already going keep what they started with. If the config cannot be loaded (for example a half-saved file), the last good configuration stays in use and a warning is shown once; new load warnings for agent and skill files are shown once as well. `--agent` and `--model` stay in force across reloads. If the primary agent's file disappears or breaks, the next turn fails with an error and the chat recovers once the file is fixed.

## Usage

```sh
agent-cli                     # interactive chat; also takes --agent, --model, --cwd
agent-cli --continue          # resume the latest chat in this directory (also -c)
agent-cli --resume 3f2a       # resume a chat by id or unique id prefix
agent-cli sessions [--all]    # stored chats in this directory, or in every directory
agent-cli run "fix the failing test in ./internal/foo"
echo "summarise README.md" | agent-cli run
agent-cli run --model openrouter/openai/gpt-5 --cwd ~/src/project "..."
agent-cli run --json "..."    # NDJSON events on stdout
agent-cli run --agent reviewer "review the last change"
agent-cli agents              # loaded agents, skills and load warnings
agent-cli version
```

Without `--json`, the primary agent's text streams to stdout and each finished tool call prints one line to stderr (prefixed with the agent name for subagents). Load warnings go to stderr at start, and new ones found by a reload when they appear (`warning` events in NDJSON). Ctrl-C cancels the run, every running subagent, and running commands.

## Chat TUI

`agent-cli` with no subcommand starts an inline chat (no alternate screen; output stays in the terminal's scrollback). It needs a terminal on stdin and stdout; otherwise it prints usage and exits with status 2. One conversation with the primary agent is kept until `/clear` or exit, and saved as a session after every turn.

Scrollback, printed once:

- a header with the agent, resolved model, cwd and the first 8 characters of the session id, ending in a dim ` · /help`, then any load warnings
- on resume, the last user message and the last assistant text, dimmed and cut to a few lines each
- a blank line, then each message you send, prefixed with `› `
- the primary agent's text, committed line by line as lines complete
- one line per finished tool call (`[tool] summary duration`, with `(error)` on failure and the agent name in front for subagents), and one line when a subagent finishes
- a dim summary after each turn: turn duration, the request count when above one, and the prompt and completion tokens summed over every request of the turn including subagents, such as `42.0s · 4 requests · 38.4k in · 1.2k out` (token parts are left out when no usage was reported); errors and `cancelled` before it

Live area, redrawn below it, top to bottom:

- the unfinished last line of the reply; while a turn runs and that line is empty, a dim reply line with a braille spinner, the primary agent's activity and its elapsed time
- a dim rule across the full width; once the session has a title (the first message), it sits near the right end, cut to 40 characters
- the input: `› ` and the text, continuation rows indented to the same column, 1 to 8 rows, no border
- a second dim rule
- a dim info line: `agent · model · ctx ...`, the model as written (alias when used) and the context meter in its own colour
- while a turn runs, a blank line and the agent list

The agent list has one line per active run, the primary (`●`) first and then the subagents (`○`) in start order: `● name  activity  elapsed`, where the activity is `waiting for provider`, `thinking`, `streaming`, or `tool: summary`, and the elapsed time is that of the activity. Right-aligned are the run's total time and the tokens it has used so far, such as `12m 6s · 183.9k tokens`. A run with several tools running shows `N tools` and one indented line per tool. On a narrow terminal the activity is truncated first, then the right-aligned part is dropped. Rules and lines follow the terminal width.

The context meter is the primary agent's prompt plus completion tokens of its latest request: `ctx 25% 68.0k/272.0k` with a configured window, `ctx 68.0k` without one, nothing before the first response. It turns yellow from 70% and red from 90%; nothing else happens at any level. `/clear` resets it and a resumed session restores it.

Subagent text and reasoning are never printed.

| Key | Action |
| --- | --- |
| enter | send (ignored while a turn runs, or when the input is empty) |
| ctrl+j, shift+enter | newline (shift+enter needs a terminal that reports it, via the Kitty keyboard protocol; elsewhere it behaves like enter, so use ctrl+j) |
| esc | cancel the running turn |
| ctrl+c | cancel the running turn; quit when idle |
| ctrl+d | quit when the input is empty |

Quitting during a turn cancels it and waits for it to stop, so no command is left running.

Commands, typed as the whole input: `/help` prints the keys and commands to the scrollback (also while a turn runs), `/clear` starts a new conversation in a new session, `/quit` exits. Anything else starting with `/` is sent as a message.

### Sessions

Each chat is a session stored as `$XDG_STATE_HOME/agent-cli/sessions/<id>.json` (default `~/.local/state/agent-cli/sessions/`), with a random UUID as id. The file holds the directory, agent, last model reference, timestamps, a title (the first message), the last usage and the messages; the system prompt is not stored but rebuilt from the current agent definition on resume. It is written atomically after every turn, also a failed or cancelled one, and not at all for an empty conversation; a failed save is a warning line. `--continue` resumes the most recently updated session of the current directory (after `--cwd`, symlinks resolved), `--resume ID` any session by id or unique prefix. A resumed session uses its own agent unless `--agent` is given; `--model` still applies. A session from another directory continues in the current one, with a notice. A session file that is corrupt or has an unknown version is skipped by `sessions` and `--continue` with one warning line per file; `--resume` fails only when the id it resolves is that file. `agent-cli sessions` prints `id  updated  agent  messages  title`, newest first; `--all` adds the directory. Headless `run` never reads or writes sessions.

## Agents

Agent definitions are Markdown files in `~/.agents/agents/` (user) and `<cwd>/.agents/agents/` (project). The frontmatter configures the agent; the body is its system prompt.

```markdown
---
name: reviewer                 # optional; defaults to the file name
description: Reviews diffs for bugs and risky changes.   # needed to be callable as a subagent
model: sonnet                  # optional; alias or provider/model-id, default default_model
effort: high                   # optional; sent as reasoning effort
tools: read, bash, agent(explorer)   # optional; list or comma string, default all tools
skills: [go-style]             # optional; SKILL.md bodies appended to the prompt
---
You review code changes. Report findings ordered by severity.
```

- Tool names are case-insensitive. `agent` lets the agent call any other agent with a description; `agent(a, b)` only those. An unknown tool name skips the file. Other keys (such as `color`) are ignored.
- On a name collision the user definition wins and a warning is recorded. File tools are not guarded, so a cloned repository must not be able to replace the owner's agents. A project file named `default` cannot replace the embedded `default` agent; a user file can.
- A bad model reference is a warning at load; using that agent is an error.
- A file whose frontmatter is not valid YAML (typically an unquoted colon in `description`) is skipped with a warning naming the YAML error; quote such values.

### Subagents

The `agent` tool takes `agent`, `prompt` and an optional `model` (one of the aliases under `models`, for this call only). The subagent runs in process with a fresh conversation, its own prompt, model, effort and tools, and the same working directory. Its final text is the tool result; a failure becomes an error result and the caller continues. Several `agent` calls in one reply run in parallel. Chains are limited to 3 runs deep. Events from subagents carry `parent_run_id`, and the guard receives the subagent's name for its shell commands.

### Instructions

The system prompt is assembled in this order: agent body, preloaded skills, an environment block (cwd, date, platform), `~/.agents/AGENTS.md`, the project `AGENTS.md` files, then the skills catalog.

The project files are every `AGENTS.md` on the path from the git root down to cwd, root first, each labelled with its path. The git root is the nearest ancestor of cwd (cwd included) that contains a `.git` entry, a directory or a file (worktrees). Without a git root only `<cwd>/AGENTS.md` is read, and nothing above the git root ever is. The files are read at the start of every agent run, so edits and new files apply from the next run.

### Tool output

Output is reduced before the model sees it, without hiding what it cannot get back.

`bash` commands inherit the environment except the variables named by any provider's `api_key_env` or referenced in its `headers`.

`bash` output, as a streaming line pipeline in this order:

1. ANSI escape sequences (CSI and OSC) are removed; within a line only the text after the last bare `\r` is kept, so progress bars and spinners show their final state. `\r\n` is a normal line ending.
2. A run of 3 or more identical consecutive lines becomes the line once, then `[previous line repeated N more times]`.
3. Each line is cut to 500 bytes at a rune boundary, with a suffix naming the bytes dropped.
4. The total is capped at 50 KB: the head and the tail stay, with a notice in the middle.

When the total cap or a line cap dropped content, the output after step 1 (nothing else removed) is also written to a random file under `<temp dir>/agent-cli-<uid>/` (mode 0600, directory 0700; a directory that is a symlink, owned by someone else or open to others is not used), streamed to disk and limited to 50 MB (the file's last line and the notice say when it stops). The notice gives the path and the line count; the model reads it with `read` using `offset` and `limit`. Nothing is written when nothing was dropped; collapsing repeats does not count. If the file cannot be created the notice says so and the result is otherwise the same.

`read` cuts each line to 500 bytes with the same suffix. With `limit` 1 the cap is 8,192 bytes, so the model can fetch one long line it needs; the suffix says so. Line numbers are unchanged, and `read` neither collapses repeats nor strips ANSI sequences.

### Skills

Skills follow the agentskills.io layout: `~/.agents/skills/<name>/SKILL.md` and `<cwd>/.agents/skills/<name>/SKILL.md`, with `name` and `description` in the frontmatter. Collisions follow the agent rule. Agents with the `read` tool get a catalog of `name: description (path)` lines and read a skill's SKILL.md before a matching task. Skills with `disable-model-invocation: true` stay out of the catalog but can still be preloaded.

## Guard contract

Before each `bash` call, agent-cli runs `agent-guard hook generic` with `{"command", "cwd", "agent"}` as JSON on stdin; exit 0 allows the command and exit 2 blocks it with stderr shown to the model. Anything else (missing binary, timeout, other exit codes, a command that is not valid UTF-8) blocks the command.

## Not included

- MCP
- Context compaction
- Session retention (stored sessions are never deleted)
- Approval prompts
- Sandboxing
- Web tools
- Telemetry
