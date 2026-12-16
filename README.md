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
image_model: openrouter/google/gemini-3.1-flash-image   # optional; model for the image tool
profile: claude                  # optional; the default profile (see Profiles)
profiles:                        # optional; profile name to aliases
  claude:
    primary: claude/fable
```

A model reference is looked up as an alias of the active profile, then of `models`; one that is neither is split at the first slash: `openrouter/google/gemini-pro` is provider `openrouter`, model `google/gemini-pro`. The `context` window of an agent's model is looked up by the reference as written, then by its resolved `provider/model-id`.

A provider's `type` is `openai` (the default, any Chat Completions endpoint; `base_url` is required) or `claude-code` (below).

### Claude Code provider

A provider of type `claude-code` runs each agent run through the Claude Code CLI installed on the machine.

```yaml
providers:
  claude:
    type: claude-code
    command: claude                # default; a path, or a name looked up on PATH, ~/.local/bin, /opt/homebrew/bin, /usr/local/bin
    append_system_prompt: true     # default; false replaces Claude Code's own system prompt
models:
  haiku: claude/haiku              # claude/sonnet is provider claude, model sonnet (passed to --model)
```

The directory of the `command` binary is put first on Claude Code's `PATH` unless it contains whitespace, which breaks Claude Code's keychain lookup; the binary itself is always started by its absolute path.

Only `type`, `command` and `append_system_prompt` are accepted; `base_url`, `api_key_env` and `headers` are a load error. An agent's `effort` is passed as `--effort` and must be one of `low`, `medium`, `high`, `xhigh`, `max`.

What runs where: Claude Code runs the model loop for one agent run, in `-p` stream-json mode with its built-in tools, settings files, CLAUDE.md, auto memory and slash commands disabled, and session files disabled for one-shot runs (subagents, `agent-cli run`). agent-cli starts an MCP server for that run on `127.0.0.1` (random port, random bearer token, requests with an `Origin` header refused) and offers the agent's own tools through it, so every tool call is executed by agent-cli: agent-guard, path locks, output reduction, events and subagents work as with any other provider. The agent's assembled system prompt is appended to Claude Code's (or replaces it), `limits.max_steps` becomes `--max-turns`, and the token is passed in a temporary 0600 file, never on the command line. The process gets a minimal environment (no `ANTHROPIC_*` variable; proxy variables are forwarded, with `127.0.0.1` and `localhost` added to `NO_PROXY` and `no_proxy` so the MCP server is reached directly) and its own process group; cancelling the run stops it and every tool call it started.

- Claude Code runs the calls of one reply concurrently only for `read`, `bash` and `agent` (marked read-only towards it), and `write` and `edit` one after another.
- Within one bridged run at most 4 `agent` calls run at the same time; further ones wait. A subagent may use any provider, including this one.
- The chat's primary agent works on this provider. Claude Code keeps the transcript: the first bridged turn of a chat starts a Claude Code session with `--session-id <uuid>`, later turns pass `--resume <uuid>`. These are ordinary Claude Code session files under `~/.claude/projects/<project path>/`, so they also show up in Claude Code's own resume list for that directory; agent-cli never deletes them. The agent-cli session stores the Claude Code session id and provider name, plus only the user message and the final assistant text of each bridged turn (no tool calls or results), which feed the resume replay, title, `sessions` and any later turn on another provider. A cancelled or failed turn is stored with `cancelled` or the error as its reply, and the next turn resumes the same Claude Code session. `/clear` starts without one.
- For the chat's primary agent, Claude Code's stdin stays open during the turn, so messages you queue are written to the running process; each one appears in the scrollback when Claude Code hands it to the model, and one turn of agent-cli can span several Claude Code turns. The agent-cli session stores them in that order with the final text of each Claude Code turn; an interrupted Claude Code turn stores no answer. Subagents and `agent-cli run` still send one message and close stdin.
- Conversation Claude Code has not seen (turns on another provider before a switch through live reload or `--model`, or since the last bridged turn) is sent once, at the start of the next bridged turn, as a `<conversation>` block of earlier user and assistant texts before the new message.
- If Claude Code cannot resume the stored session (`No conversation found with session ID`: its file was deleted, the chat moved to another directory, or similar), the same turn runs again in a new Claude Code session that gets the whole conversation as such a block, and one warning line says so. Other failures, such as not being logged in or a rate limit, are not retried.
- The system prompt is passed on every turn with `--system-prompt-snapshot off`, so agent file, AGENTS.md and skill edits apply on the next turn of a resumed session as with other providers. Measured on Claude Code 2.1.341: with the default (`on`), a resumed session keeps the prompt of its first request even when a later launch passes another one.
- The system prompt is a command line argument, so it is visible in the process list like any other argument.

Terms: the official binary runs unmodified with the user's own login. agent-cli does not read or forward credentials and does not intercept Claude Code's API traffic. Anthropic's documentation allows a user to sign in to the unmodified binary with their own subscription, and forbids third parties from routing requests through plan credentials on behalf of users. It does not explicitly address a personal tool driving `claude -p`, so using this provider is the user's own decision.

### Profiles

A profile maps role names to models, so one command moves every agent to another provider, for example when a provider's usage limit runs out. Name a role in agent files (`model: worker`) rather than a model, and let the profile decide what the role means:

```yaml
default_model: primary
profile: claude                  # the default profile
profiles:
  claude:
    primary: claude/fable
    worker: claude/sonnet
    strong: claude/opus
  gateway:
    primary: llm-gateway/claude-fable-5-1
    worker: llm-gateway/deepseek-v4.1-flash
    strong: llm-gateway/claude-opus-5-5
models:                          # aliases that do not depend on the profile
  commit-model: llm-gateway/glm-5.3-flash
```

- Values are full `provider/model-id` references; a value that names another alias is a load error. A profile name or an alias name (in `profiles` and in `models`) must not be empty or contain whitespace, a slash or a control character; the load error names the key and the file.
- Resolution of a reference in an agent file, `default_model`, `--model` or the `agent` tool's per-call `model`: the active profile's aliases, then `models`, then `provider/model-id`. An alias in both uses the profile's value. With no profile active everything resolves as without profiles.
- The active profile is the first of: `--profile NAME` (chat and `run`, this process only); the environment variable `AGENT_CLI_PROFILE`; the name stored for this machine in `$XDG_STATE_HOME/agent-cli/profile` (else `~/.local/state/agent-cli/profile`, never in the config file); the config's `profile`; none. An unknown name from the flag, the variable or `profile` is an error listing the profiles; an unknown stored name is a warning and the next source is used, so a stale state file cannot stop the tool.
- A profile that lacks an alias another profile defines gives a load warning naming the missing aliases, since switching to it would leave agents unresolvable. An agent whose alias does not resolve under the active profile is reported like any unresolvable model reference.
- The `agent` tool's per-call `model` offers the aliases of the active profile plus those of `models`.
- A profile role's model changes with the profile, so key its `context` window by the full `provider/model-id`, not by the role.
- `agent-cli profile` prints the active profile, where it came from (`flag`, `environment`, `state file`, `config default`, `none`), and every profile with its aliases, the active one marked `*`. `agent-cli profile NAME` checks the name and stores it for this machine (directory created, file mode 0600, atomic write); `agent-cli profile --clear` removes it. With `AGENT_CLI_PROFILE` set they say that it still overrides the stored name. In the chat, `/profile` prints the same summary and `/profile NAME` stores a name like the command.
- Live: the stored name is read with the configuration at the start of every agent run, so a switch applies from the next chat turn and the next subagent call, in this and every other running agent-cli that is not pinned by `--profile` or `AGENT_CLI_PROFILE`. In a pinned chat `/profile NAME` says so and changes nothing. A running subagent keeps the model it started with. Sessions are not tied to a profile; a resumed one uses the active profile. When the switch moves the chat's primary between a `claude-code` provider and another type, the earlier turns reach the new provider as described under Claude Code provider.
- Profiles are global, not per project.

### Machine-local configuration

If `config.local.yaml` exists next to `config.yaml`, it is loaded after it and merged over it; this is where providers and aliases that exist on one machine only belong (a company gateway, its key variable), so `config.yaml` can stay identical on every machine and under version control. Same schema and the same unknown-key rule.

```yaml
# config.local.yaml
providers:
  llm-gateway:
    base_url: https://llm-gateway.example/v1
    api_key_env: LLM_GATEWAY_API_KEY
profile: gateway
```

- `providers`, `models`, `profiles` and `context` merge by key, the local file winning; `profiles` merge per profile and then per alias. A provider entry in the local file replaces the whole entry of that name; its fields are not merged.
- `default_model`, `default_agent`, `profile`, `image_model` and each field of `guard` and `limits` are overridden where the local file sets them. A value left out or set to its zero value in the local file does not override; to stop using a shared default profile on one machine, select another profile there.
- A local file with no YAML document (empty, whitespace or only comments) is no overlay: no error, no warning.
- Checks that need the whole picture (`default_model`, profile values and completeness, the default profile) run on the merged result, so `config.yaml` may refer to a provider only the local file defines: on a machine without it, an agent using it reports `unknown provider` with its name.
- The local file is read again with the main file at every agent run; an invalid one keeps the last good configuration with one warning, like an invalid main file. Errors and warnings name the file they come from. `agent-cli profile` prints a final `local config: <path>` line when it was loaded.

### Live reload

The config file (with its local overlay and the stored profile), agent files, AGENTS.md files and skills are read again at the start of every agent run: each chat turn, each `run`, and each subagent call. An edit applies from the next run, also within a turn; runs already going keep what they started with. If the config cannot be loaded (for example a half-saved file), the last good configuration stays in use and a warning is shown once; new load warnings for agent and skill files are shown once as well. `--agent` and `--model` stay in force across reloads. If the primary agent's file disappears or breaks, the next turn fails with an error and the chat recovers once the file is fixed.

## Usage

```sh
agent-cli                     # interactive chat; also takes --agent, --model, --profile, --cwd
agent-cli --continue          # resume the latest chat in this directory (also -c)
agent-cli --resume 3f2a       # resume a chat by id or unique id prefix
agent-cli --session-id 0a1b2c3d-4e5f-4a6b-8c7d-0123456789ab   # new chat with this UUID as its id
agent-cli -- "fix the failing test"    # interactive chat; sends the prompt as the first message
agent-cli sessions [--all]    # stored chats in this directory, or in every directory
agent-cli run "fix the failing test in ./internal/foo"
echo "summarise README.md" | agent-cli run
agent-cli run --model openrouter/openai/gpt-5 --cwd ~/src/project "..."
agent-cli run --json "..."    # NDJSON events on stdout
agent-cli run --agent reviewer "review the last change"
agent-cli run --profile gateway "..."   # this process only
agent-cli agents              # active profile, loaded agents (model as written and resolved), skills and load warnings
agent-cli profile [NAME | --clear]   # show the profiles, or store or clear this machine's choice
agent-cli doctor [--cwd DIR]  # what features need outside the binary: config, key variables (names only), claude command, image_model, agent-guard, ctags, browser, agents and skills (status words are coloured on a terminal unless `NO_COLOR` is non-empty or `TERM=dumb`)
agent-cli version
```

Interactive mode takes an optional prompt, accepted only after an explicit `--` (`agent-cli [flags] -- "prompt"`, flags first, several words joined with a space). A positional argument without the `--` before it is a usage error, and a first word that is not a subcommand is an unknown command, so a mistyped subcommand never costs a model request. The prompt is sent as the next message once the chat has started, which is the first one in a new session, as if typed but with control characters removed (newlines and tabs stay), and it is never a slash command: `-- "/clear"` sends the text `/clear`. It is always the first submission, so text typed meanwhile cannot start a turn ahead of it. A blank prompt is ignored; with `--continue` or `--resume` it becomes the next message after the replay and its `resumed` line. `-- run` sends the word `run`. `--session-id UUID` (any version, case-insensitive, stored lower-cased) starts a new session with that id and writes its file at once, empty, so `--resume UUID` works even if nothing was sent; `--resume` also ignores the case of its argument. It fails when the id is already in use and cannot be combined with `--continue` or `--resume`.

Without `--json`, the primary agent's text streams to stdout and each finished tool call prints one line to stderr (prefixed with the agent name for subagents). Load warnings go to stderr at start, and new ones found by a reload when they appear (`warning` events in NDJSON). Ctrl-C cancels the run, every running subagent, and running commands.

With `--json`, every event is one JSON line on stdout: `kind`, `run_id`, `parent_run_id` (omitted for the primary agent), `agent` and `time`, plus fields that depend on the kind. `run_started` carries `model`, `context_window`, `profile` (the active profile, omitted when none) and, for a subagent run, `label`, the task label (see Subagents below), `call_id`, the parent's `agent` tool call that started it, and `prompt`, the full task text. The tool summary in `tool_started` and `tool_finished` for an `agent` call is `agent (model): label`. The kinds `user_message` and `interrupted` belong to queued chat messages and never occur in `run`.

## Chat TUI

`agent-cli` with no subcommand starts an inline chat (no alternate screen; output stays in the terminal's scrollback). It needs a terminal on stdin and stdout; otherwise it prints usage and exits with status 2. One conversation with the primary agent is kept until `/clear` or exit, and saved as a session after every turn. The primary agent is chosen at start with `--agent` and can be changed in the chat with `/agent NAME`.

While a turn runs the chat writes the terminal progress sequence `ESC ] 9 ; 4 ; 3 BEL` and removes it with `ESC ] 9 ; 4 ; 0 BEL` when the turn ends or the program exits; terminals that do not know it ignore it, and headless `run` never writes it.

Scrollback, printed once:

- a header with the agent, resolved model, cwd and the first 8 characters of the session id, ending in a dim ` · /help`, then any load warnings
- on resume, the stored conversation replayed the way it looked live: your messages, the assistant's text, and one tool line per stored tool call (no duration; tool results, system and image messages are not shown), then a faint rule with `resumed`. At most the last 200 stored messages are replayed, preceded by a faint line with the number left out. A chat on the Claude Code provider stores only your text and the final answer of each turn, so its tool and subagent lines are not replayed. The header and the replay are printed together once the terminal size, colour profile and background colour are known, so it wraps like live text. If they do not all arrive within 200 ms, the replay is printed then: wrapped at the known width with the dark background when the size is known but the background answer or the colour profile is missing, unwrapped only when the size itself is unknown. A terminal that never answers the background query makes every resume, and every session started with an initial prompt, wait the full 200 ms once at start-up, with the dark background assumed. Enter does nothing until it is printed. It makes no request and changes nothing stored
- a blank line, then each message you send, with a bold `❯` and a space before its first line, the text in bold, and later lines indented to the same column; every row sits on a subtle background block that spans the terminal width (grey 236 on a dark terminal, 254 on a light one, taken from the terminal's own background colour, dark until it answers); rows are wrapped to the width, and without a known width there is no block. Tabs are shown as spaces up to the next multiple of 4 cells (only for display; the text sent and stored keeps them). With no colour (`NO_COLOR`, a pipe, a terminal without colour) and on a terminal only 3 cells wide or narrower there is no block and no padding, only bold text. An initial prompt is shown the same way: the header and the prompt are printed together once the terminal size, colour profile and background colour are known, or after the same 200 ms
- the primary agent's text, committed line by line as lines complete, in the default foreground. Each message starts with a bright green `● ` on its first line and later lines are indented by two columns. Text is wrapped to the terminal width with the same marker and indent, in the live tail (cut to its last 6 rows) and when the line is committed, so outside fenced blocks it does not move when committed; lines inside a fenced block are never wrapped when committed (they stay verbatim and the terminal wraps them, so they can change shape on commit), and before the first window size is known nothing is wrapped
- one line per finished tool call of the primary agent: `name  summary  duration`, the name in a fixed column and coloured by effect (`write`, `edit`, `image` magenta, `bash` cyan, `agent` the accent, others faint), the rest faint, the duration only from 1 second, a red `(error)` on failure. A path inside the working directory is shown relative to it (`.` for the directory itself), one under your home directory starts with `~/`, and a leading `cd <working directory> &&` of a `bash` command is dropped. The same lines are used in a subagent's activity log (indented, see below) and in the resume replay; the `agent` tool's own line is not printed, because the subagent run prints a finish line (next item)
- one faint line per subagent run when it finishes, such as `✓ explorer · map the auth flow · 9.5s · 75.9k tokens · 8 tools` (`1 tool` in the singular) with the agent name in the accent colour; on failure the marker is `✗` and a red `(error)` follows; indented per nesting level for a subagent's own subagents. Subagent tool calls and text are not printed, see the agent list below
- a faint summary after each turn: turn duration, the request count when above one, and the prompt and completion tokens summed over every request of the turn including subagents, such as `42.0s · 4 requests · 38.4k in · 1.2k out` (token parts are left out when no usage was reported); errors (red) and `cancelled` before it. Warnings are yellow

Spacing: exactly one blank line between a block of tool or finish lines and the agent text that follows, and between agent text and the tool lines that follow; none inside a run of tool lines, and the blank line before your own message stays. A run of blank lines the model puts inside its text is printed as one blank line, except inside a fenced block where blank lines are kept exactly; blank lines at the start or end of a message are dropped.

Colours are the terminal's own 16-colour palette (accent is bright blue, assistant marker bright green, code is cyan, warnings yellow, errors red; user messages add a grey background block) plus bold and faint, so they follow your theme; with `NO_COLOR` set or on a terminal without colour the text is the same, without styling, and that holds for the scrollback lines too (they contain no escape sequences; on a reduced palette their colours are downsampled). There is no configuration.

Markdown in the primary agent's text (committed lines and the live tail) and in a subagent's text in the full-screen view, line by line and without a parser:

- rendered: `**bold**` (markers removed; double underscores are always printed as written, so `__init__.py` stays intact); `` `code` `` in cyan (backticks removed, nothing inside is interpreted); a line starting with one to six `#` and a space as a bold heading (hashes removed); fenced blocks, where a line starting with three or more backticks (optionally indented by spaces, followed by an optional info string without backticks) opens a block, and only a line of at least as many backticks and nothing else but spaces closes it, so a three-backtick line inside a four-backtick block is printed as is; the fence lines are not printed and the lines in between are shown verbatim in cyan with their leading whitespace and no inline processing. An unclosed block ends with the message
- block quotes: a line starting with `>` (up to three spaces before it) is shown faint with every `>` marker and one following space removed, nothing added, so copied text is clean; the rest of the line is rendered as usual, nested `>` markers may follow after up to three spaces, a `>` with nothing or only whitespace after it is a blank line, a line without `>` is not part of the quote, and a fence opened inside a quote is not supported
- left as written: bullets and numbered lists (no re-indentation), single `*` or `_`, unbalanced `**` or backticks on a line, markers escaped with a backslash, `**` padded with spaces, empty pairs such as `****`, tables, links, quotes inside a fence, and syntax highlighting is not done
- headless `agent-cli run` output is not changed and stays raw text

Live area, redrawn below it, top to bottom:

- the unfinished last line of the reply; while a turn runs and that line is empty, a dim reply line with a braille spinner, the primary agent's activity and its elapsed time
- a dim rule across the full width; once the session has a title (the first message), it sits near the right end, cut to 40 characters
- the input: a bold `❯ ` and the text, continuation rows indented to the same column, 1 to 8 rows, no border
- a second dim rule
- while a slash command is being typed, the completion menu (see below)
- while messages are queued, one faint `queued: <first line>` per message and the hint `enter again to send now · esc cancels the turn`
- a dim info line: `agent · model · profile · ctx ...`, the model as written (alias when used), the active profile when there is one, and the context meter in its own colour
- while a turn runs, or after moving into it, a blank line, a faint key hint (when there is a subagent to select) and the agent list

The agent list has one row per run, the primary (`●`) first and then the subagents (`○` running, `✓` finished, `✗` failed) in start order, behind a two-column gutter that holds `❯ ` on the selected row while focus is in the list:

```
❯ ○ explorer · fast  map the auth flow  Reading handler.go  6.0s       6s · 51.9k
  ✓ reviewer · openrouter/openai/gpt-5  check error handling          9s · 12.4k
```

A row is the agent name (accent colour), ` · ` and the model as written (the alias when one is used, faint), for a subagent its task label, and while the run is active its current activity with that activity's elapsed time; right-aligned are the run's total time and the tokens it has used so far, such as `26s · 51.9k`. The label is the `description` the calling agent gave, else the first line of its prompt, cut to 40 display cells. The primary has no label. Finished rows are faint, keep the label and show no activity. The activity reads `waiting for model`, `thinking`, `responding`, `Reading <file>`, `Writing <file>`, `Editing <file>` (file base name), `Running <command>`, `Delegating to <agent>: <label>`, or `<tool>: <summary>` for any other tool; the reply line above the input uses the same wording. A run with several tools running shows `N tools` and one indented line per tool. On a narrow terminal the activity is truncated first, then the label, then the right-aligned part is dropped; the marker, name and model stay. Rules and lines follow the terminal width.

The hint line directly above the list is `↓ agents` while focus is in the input and a subagent row exists, and `↑/↓ select · enter view · esc back` while focus is in the list.

The context meter is the primary agent's prompt plus completion tokens of its latest request: `ctx 25% 68.0k/272.0k` with a configured window, `ctx 68.0k` without one, nothing before the first response. It turns yellow from 70% and red from 90%; nothing else happens at any level. `/clear` resets it and a resumed session restores it.

Subagents that finished in the turn stay in the list, faint, with `✓` (or `✗` on error) instead of `○`, their label, and their final time and tokens. Every subagent run keeps its last 2,000 activity lines in memory: its finished tool lines and its text, line by line (control characters removed). Tool lines there are indented two spaces, a run of them is separated from the text around it by one blank line, and a call identical to the one just before it (same tool and summary, neither failed, nothing logged between) is shown once with a count, such as `edit      README.md  ×3`, and the summed time. The headless `run` output is unchanged. The full-screen view starts with the run's full task text as a user block, kept apart from that cap. They are kept until the next turn starts or `/clear`, so the list and the activity of a finished run stay available after the turn ends; the list is hidden when idle unless focus is in it. Subagent reasoning is never shown.

The list is navigable. `down` on the last input line (or with an empty input) moves focus to the first subagent row; `up` and `down` select a row (marked by the `❯` in the gutter), `up` on the first row goes back to the input. `enter` opens the selected run full screen (the terminal's alternate screen): a header row with the agent, model, label and state (the current activity and its time while running, `finished` or `failed` and the total time after) and the token total on the right, the run's whole activity log soft-wrapped to the width, and a faint row with the keys. The view follows the end of the log while you are at the bottom and keeps its place once you scroll up. `up`, `down`, `pgup`, `pgdown` and the mouse wheel scroll, `home` goes to the top and `end` to the bottom (and follows again); `left` and `right` show the previous or next subagent, wrapping around; `esc` or `ctrl+c` return to the chat with focus on the same row (`ctrl+c` does not cancel the turn). Other keys and pastes are ignored there. The view needs at least 3 terminal rows: below that `enter` does nothing, and shrinking the terminal below it returns to the chat. The turn keeps running meanwhile, but nothing is printed to the scrollback while the view is shown: the text, tool lines, finish lines, warnings and the turn summary appear, in order, when you leave (lines produced meanwhile keep the width they had when they were made). The mouse is captured only in this view, so text selection works normally in the chat. Typing a printable key in the list returns to the input and inserts it. The selection follows the run, not the row.

| Key | Action |
| --- | --- |
| enter | send (ignored when the input is empty); while a turn runs, queue the message for the agent; with an empty input and messages queued, send them now; in the agent list, open the selected agent's activity full screen |
| ctrl+j, shift+enter | newline (shift+enter needs a terminal that reports it, via the Kitty keyboard protocol; elsewhere it behaves like enter, so use ctrl+j) |
| ctrl+v | attach an image from the clipboard (macOS); with no image on the clipboard the key pastes text as before |
| down | on the last input line, enter the agent list; in the list, select the next agent |
| up | in the list, select the previous agent, or go back to the input from the first |
| esc | in the list, go back to the input; in the full-screen view, return to the chat; otherwise cancel a pending image attachment and the send waiting for it; otherwise cancel the running turn |
| ctrl+c | cancel the running turn; quit when idle; in the full-screen view, return to the chat |
| up, down, pgup, pgdown, home, end, left, right | in the full-screen view: scroll, jump to the top or bottom, previous or next agent |
| ctrl+d | quit when the input is empty |
| up, down, tab, enter, esc | while the completion menu is open, before the bindings above: select (wrapping), complete, complete and run, close the menu |

Quitting during a turn cancels it and waits for it to stop, so no command is left running.

Messages typed while a turn runs are queued. Enter composes the message as usual (collapsed pastes expanded, images attached), clears the input and shows it under the input as `queued: ...`. The agent receives it at the first point where the provider allows a user message: after all tool results of the current step, or after its answer, in which case the turn continues instead of ending. While subagents run, that point comes only when they have all finished. Pressing enter again on an empty input sends the queued messages now: the running tools and subagents are interrupted (a tool that finished keeps its result; one cut short says it was interrupted by the user; one that had not started is reported as interrupted), or a reply being streamed is dropped and marked `[interrupted]`, and the agent continues with your messages in the same turn. Each message is printed in the scrollback when the agent receives it. Messages that arrive too late for the turn (it was already ending, or the step limit was reached) start the next turn at once, merged into one message. Esc still cancels the whole turn: queued messages are not sent, their text goes back into the input after anything you typed meanwhile, and their images are lost with a warning. Quitting drops them. Queued messages cannot be edited or removed one by one. With the `claude-code` provider the same applies, with Claude Code deciding the moment: a message queued while a tool runs reaches the model with the tool's result in the same turn, one queued while the answer streams starts another turn right after it in the same Claude Code process, and enter on an empty input interrupts Claude Code's running tools or reply and continues with your messages (a streamed reply is marked `[interrupted]`). A message stays listed as queued until Claude Code actually hands it to the model. Slash commands other than `/help` are not queued; they stay in the input until the turn ends.

#### Attaching images

You can attach images to your own message (macOS only for the clipboard; elsewhere only the pasted-path trigger below works). Which key a terminal sends for Cmd+V when the clipboard holds only an image differs, so three triggers are supported:

- `ctrl+v`: reads the clipboard. With an image it is attached; with none the key is passed on, so the input's own text paste still works.
- An empty paste (what some terminals send for Cmd+V on an image): reads the clipboard the same way; with no image nothing happens.
- A paste whose whole text is the path of an existing image file (plain, with backslash-escaped characters, in single or double quotes, or a `file://` URL; surrounding whitespace is ignored; the path must be absolute): the file is attached and the path text is not inserted. The check runs in the background with a 2 second limit, so a pipe or a stalled network mount cannot freeze the chat. A path to anything else, a missing file, a directory, a check that fails or times out, or a multi-line paste is inserted as ordinary text (at the cursor when the check finishes).

If the clipboard holds a copied image file (copied in Finder), that file is attached; a copied file that is not an image attaches nothing (Finder also puts its icon on the clipboard, which is ignored). With several files copied, only the first is looked at.

Each attachment inserts a placeholder `[Image #N]` at the cursor. N counts up and restarts at 1 after `/clear` and in a new session. On send, only attachments whose placeholder is still in the text are sent, in the order the placeholders appear; delete a placeholder to drop its image. The scrollback shows your message as typed, then one faint line per image (`[Image #1] <file name> <W>x<H>`). Attaching also works while a turn runs: the image goes with your next message. If you press enter while an attachment is still being read or decoded, the send waits for it; if the attachment fails, the send is cancelled and your text stays in the input. `/help`, `/clear`, `/profile` and `/quit` never wait: they run at once, and an attachment still being read when you run `/clear` is discarded. Esc cancels an attachment that is still being read, together with the send waiting for it (before it cancels a running turn). An attachment that takes longer than 15 seconds is given up with a one-line warning.

Files and file paths go through the same checks and scaling as images read by the `read` tool (see Images). An image that is only on the clipboard as TIFF data (a screenshot, for example) is decoded and converted to PNG by the clipboard library before those checks, so the size limits do not apply to that conversion; a failure in it prints a warning. A failure prints a one-line warning and attaches nothing. Like read images, attached images are shown to the model during that turn only. A clipboard image is saved as a PNG file (mode 0600) in the per-user temp directory (`agent-cli-<uid>` under the system temp directory, which also holds spilled bash output; files there are never deleted by agent-cli), and the text sent to the model ends with one line per image, `[Image #1]: <path> (shown during this turn only; read the file to see it again)`, so it can read the file later; an attached file gives its own path. Those lines are part of the stored message, the image data is not.

#### Long pastes

A paste of more than 5 lines or more than 500 characters is not inserted as text. The input shows a placeholder at the cursor instead, `[Pasted text #N +L lines]` (L lines) or `[Pasted text #N C chars]` (one long line), and the text is kept in memory only. N counts up separately from image numbers and restarts at 1 after `/clear` and in a new session. On send, each placeholder still in the input is replaced in place by its full text, so the model, the scrollback and the stored session contain the text and never the placeholder; delete a placeholder to drop its text. A placeholder you typed by hand stays literal. If the same placeholder appears more than once (you copied it), only the first occurrence is expanded. The kept text has control characters removed (newlines and tabs stay) and line endings turned into `\n`. A message made only of a placeholder is a valid message; leading and trailing whitespace of the expanded message is removed, and a message that is then empty is not sent and leaves the input as it is. The initial prompt given on the command line does not use or clear the placeholders pending in the input. Pasted text that starts with `/` is sent as text, never run as a command (only what you type is a command). Pasting works while a turn runs. Images and pasted texts can be mixed in one message. A paste that is a path to an image is still attached as an image; any other paste that exceeds the limits is collapsed.

Commands, typed as the whole input: `/help` prints the keys and commands to the scrollback (also while a turn runs), `/clear` starts a new conversation in a new session (for a session whose id was chosen with `--session-id` it keeps the id and empties that session's file instead, and the notice names no new id), `/agent` lists the usable agents (the primary one marked `*`) and `/agent NAME` makes NAME the primary agent from the next turn on, keeping the conversation (any usable agent can be primary; an unknown or broken one, or a broken config, changes nothing; `--model` still overrides the agent's model, and the notice says so; the info line shows the model the next turn will use at once, keeping the context meter's token count; the stored session resumes with the new agent from the next save; text after the name makes the input a message), `/profile` prints the profiles and `/profile NAME` stores the active one (see Profiles), `/quit` exits. Like `/profile`, `/agent` is ignored while a turn runs. Anything else starting with `/` is sent as a message.

A completion menu opens under the input while a single-line input starts with `/` and the cursor is at its end: the commands that start with the typed text, with their help descriptions, and after `/agent ` or `/profile ` the usable agents (with descriptions) or the profiles that start with the typed name. It shows at most 8 rows and scrolls with the selection; text with no match, such as a path, opens nothing. `up` and `down` select (wrapping), `tab` puts the selection into the input (a command that takes a name gets a trailing space, so the names follow), `enter` runs the selection once `up` or `down` moved it since the text last changed (`/agent `, `down`, `enter` switches to the selected agent), and otherwise runs the input when it already is a whole command or name and else the selection (`/he` runs `/help`, `/agent` alone lists), with the usual rule that only `/help` runs during a turn (the completed text stays in the input), and `esc` closes the menu until the text changes; a second `esc` does what it did before. The agent and profile names are read once when the name position is reached.

`/skill:NAME [MESSAGE]` sends a message with a skill's instructions attached, for example a skill with `disable-model-invocation: true` that the model never sees in its catalog. It is a message, not a command: while a turn runs it is queued like any other, and it is sent even without message text. The skill is looked up when the message is sent, among the user-level and project-level skills (hidden ones included; the user level wins a name collision). A call is `/skill:NAME` at the start of the input or at the start of a line after a blank line; its message is the text after the name up to the next call, and text before the first call is sent as typed. `/skill:` in the middle of a line is plain text. For each call the model receives one sentence that the user invoked the skill, a block with the SKILL.md body as written, then a blank line and the message (when there is one); text before the first call comes first, and the parts are separated by one blank line:

```
fix x

The user invoked the skill below; follow its instructions for the message that follows it, or for this request when none follows.
<skill name="review" path="/Users/x/.agents/skills/review/SKILL.md" bytes="42">
...SKILL.md body...
</skill>

do it
```

`bytes` is the body's length, so a resumed session can recognise the block whatever the body contains. The chat shows the message as typed (`fix x`, blank line, `/skill:review do it`), also when a stored session is resumed, where only the whitespace between a name and its message and between paragraphs around a call is shown as one space and one blank line; the stored session keeps the full text the model received. Queued messages returned to the input after `esc` are expanded again when sent. An unknown name in any call, or a missing one, sends nothing and leaves the input as it was, with a warning. The initial prompt is never expanded. In the completion menu, `/skill:` lists the skill names with their descriptions; `tab` completes a name with a trailing space for the message, and `enter` on a partial name completes and sends it without message text.

### Sessions

Each chat is a session stored as `$XDG_STATE_HOME/agent-cli/sessions/<id>.json` (default `~/.local/state/agent-cli/sessions/`), with a random UUID as id. The file holds the directory, agent, last model reference, timestamps, a title (the first message), the last usage, the messages and, once a turn ran on a `claude-code` provider, the Claude Code session it continues (older files without it load as before); the system prompt is not stored but rebuilt from the current agent definition on resume. It is written atomically after every turn, also a failed or cancelled one, and not at all for an empty conversation (except with an explicit `--session-id`, which writes the empty file at start); a failed save is a warning line. A session created with `--session-id` carries `"caller_id": true`. `--continue` resumes the most recently updated session of the current directory that has messages (after `--cwd`, symlinks resolved; `sessions` still lists empty ones), `--resume ID` any session by id or unique prefix. A resumed session uses its own agent unless `--agent` is given; `--model` still applies. A session from another directory continues in the current one, with a notice. A session file that is corrupt or has an unknown version is skipped by `sessions` and `--continue` with one warning line per file; `--resume` fails only when the id it resolves is that file. `agent-cli sessions` prints `id  updated  agent  messages  title`, newest first; `--all` adds the directory. Headless `run` never reads or writes sessions.

## Agents

Agent definitions are Markdown files in `~/.agents/agents/` (user) and `<cwd>/.agents/agents/` (project). The frontmatter configures the agent; the body is its system prompt.

```markdown
---
name: reviewer                 # optional; defaults to the file name
description: Reviews diffs for bugs and risky changes.   # needed to be callable as a subagent
model: sonnet                  # optional; alias or provider/model-id, default default_model
effort: high                   # optional; sent as reasoning effort
tools: read, bash, agent(explorer)   # optional; list or comma string, default read, write, edit, bash, outline and agent
skills: [go-style]             # optional; SKILL.md bodies appended to the prompt
catalog: false                 # optional; false leaves the skills catalog out of the prompt, default true
instructions: false            # optional; false leaves every AGENTS.md out of the prompt, default true
---
You review code changes. Report findings ordered by severity.
```

- Tool names are case-insensitive. `agent` lets the agent call any other agent with a description; `agent(a, b)` only those. Inside the list, `project:*` stands for every project-level agent that has a description, for example `agent(explorer, project:*)`; it is expanded on every run, never adds user-level or embedded agents, skips the caller itself and duplicates, and `agent(project:*)` alone is valid. Any other entry containing a colon is an unknown agent name (dropped with a warning). `project:*` is an explicit opt-in on the calling agent. Project agent files come from the repository you work on and run with the tools their own file grants; which shell commands they may run is defined in agent-guard per project. A project agent can call only other project agents, never your user-level agents (bare `agent` in a project agent means every other project agent with a description; other names are dropped with a warning), and a project agent file can also set `instructions: false` and `catalog: false` for itself. Each agent's description in the `agent` tool is cut to 200 display cells. `tools:` with no value is the same as omitting the key (every tool except `image`). `tools: []` (or an empty string) gives an agent no tools at all: no tool definitions are sent, it cannot call subagents and it gets no skills catalog. `instructions: false` leaves `~/.agents/AGENTS.md` and the project `AGENTS.md` files out of the system prompt (body, preloaded skills, environment block and catalog stay; `agents` shows `instructions: off`); a non-boolean value skips the file with a warning. An unknown tool name skips the file. Other keys (such as `color`) are ignored.
- `outline` comes with `read`: every agent that has `read` also has `outline`, whether or not its `tools` list names it. Without `read` it is not implied.
- `image` is never part of the default: an agent gets it only when its `tools` list names it, because every call costs provider credits. The same holds for `webfetch`, because it gives the agent network access.
- On a name collision the user definition wins and a warning is recorded. File tools are not guarded, so a cloned repository must not be able to replace the owner's agents. A project file named `default` cannot replace the embedded `default` agent; a user file can.
- A bad model reference is a warning at load; using that agent is an error.
- A file whose frontmatter is not valid YAML (typically an unquoted colon in `description`) is skipped with a warning naming the YAML error; quote such values.

### Subagents

The `agent` tool takes `agent`, `prompt`, an optional `model` (one of the aliases under `models`, for this call only) and an optional `description`, a three to five word label for the task that the chat shows in its agent list (without it the first line of the prompt is the label; either way it is cut to 40 display cells, control characters removed, and the `agent` tool's one-line summary is `agent (model): label`). The `description` is offered on every provider, including the Claude Code bridge. The subagent runs in process with a fresh conversation, its own prompt, model, effort and tools, and the same working directory. Its final text is the tool result; a failure becomes an error result and the caller continues. Several `agent` calls in one reply run in parallel. Chains are limited to 3 runs deep. Events from subagents carry `parent_run_id`, and the guard receives the subagent's name for its shell commands.

### Instructions

The system prompt is assembled in this order: agent body, preloaded skills, an environment block (cwd, date, platform), `~/.agents/AGENTS.md`, the project `AGENTS.md` files, then the skills catalog. An agent with `instructions: false` gets neither instruction level.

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

### Images

`read` also returns image files to the model: PNG, JPEG, GIF and WebP, recognised by their first bytes, not by the file extension (a `.png` file holding text is read as text). Any other binary file is still refused. The model gets the image and one line of text, `<path>: <type>, <W>x<H>`, plus `, scaled to <w>x<h>` when it was made smaller, and a sentence saying it sees the image during this turn only. `offset` and `limit` are ignored for images.

- Files over 20 MiB, and images over 8,000 pixels on a side or 40 megapixels, are refused with a message.
- A PNG, JPEG or WebP whose long edge is at most 1,568 pixels and whose file is at most 3.5 MiB is sent unchanged. Otherwise it is scaled down to a long edge of 1,568 pixels (never enlarged, aspect ratio kept) and re-encoded: JPEG as JPEG at quality 85, everything else as PNG; a result still over 3.5 MiB becomes JPEG at quality 85, and if that is still too large the read fails. A GIF is always sent as its first frame in PNG, drawn on a transparent canvas of the GIF's full screen size when that frame is smaller than the screen.
- Every image is decoded once to check it, so a corrupt file fails in the tool, not at the provider. At most two images are decoded at the same time.
- EXIF orientation is not applied: a photo stored rotated is sent as stored.

Images are shown only during the turn in which they were read. When the turn ends, successfully or not, their data is dropped from the conversation; the tool results' text stays, so the model reads the file again if it needs the image later. A failed model request also drops them, so a model or backend without image support cannot leave the chat stuck. Session files never contain image data, and a resumed session has none. Images cost many prompt tokens (measured for a 2400 by 1600 image: about 4,800 on Claude, about 36,900 on gpt-4o-mini), which is why they are not kept.

Images you attach in the chat (see "Attaching images") follow the same rules. On an OpenAI-compatible provider they are sent as image parts of your message; on the `claude-code` provider the stream-json user message carries a text block and one base64 `image` block per attachment, also when the session is resumed. Earlier messages sent to Claude Code as a transcript carry no images. Headless `run` has no way to attach images.

On an OpenAI-compatible provider the images of one model reply's tool calls are sent in one extra user message after the tool results, each preceded by `Image from <tool> <file name>:`. On the `claude-code` provider the image goes into the tool result itself, and Claude Code keeps it in its own transcript for later turns.

### Image generation

The `image` tool takes `prompt`, `path` (where to write), an optional `aspect_ratio` (passed to the provider unchanged, for example `16:9`) and an optional `reference` (an existing PNG, JPEG or WebP to edit or build on). It sends one request to `<base_url>/images` of the provider `image_model` resolves to (with the active profile), with that provider's key and headers, and writes the first image it gets back. Each call costs provider credits.

- Without `image_model`, or with one that does not resolve or names a `claude-code` provider, every call fails with that reason and sends nothing; the rest of the config still loads.
- `path` and `reference` are checked before the request, so a call that would fail locally is not paid for. Redirects are not followed, and a request ends after 3 minutes.
- The answer must be a PNG, JPEG or WebP image, recognised by its bytes; anything else is an error and nothing is written. An existing file is overwritten. The result is `wrote <path> (<type>, <N> bytes)`, plus `, cost $<amount>` when the provider reports a cost and a sentence when the extension of `path` does not match the format (the file is still written as named).
- The image is not shown to the model; it can `read` the file.

### Outline

The `outline` tool takes `path` and lists the functions, classes, methods, structs, interfaces, enums, traits, types, constants and top-level variables of that one source file, each with its line range, so the model can `read` only the part it needs with `offset` and `limit`. It is part of the default tool set: it has no network access and changes nothing. An agent whose `tools` list names `read` gets `outline` too, listed or not; an agent without `read` gets it only when it lists it.

- It needs Universal Ctags with JSON output (`brew install universal-ctags` on macOS, the `universal-ctags` package on Linux). The old BSD `ctags` that macOS ships is not usable and is detected and skipped. Without a usable program the tool returns an error that says what is missing and to read the file directly; the CLI itself works normally.
- Nothing is indexed, cached or written: every call runs ctags on that one file (`--options=NONE`, so no ctags configuration is read) and reads its output. The program is looked for until a search finishes (at most 10 seconds, and it ends when the call is cancelled), then the answer is kept for the process.
- The file must be a regular file of at most 2 MiB; ctags ends after 10 seconds. Output lines are `<start>-<end>  <kind> <name><signature>` in source order, nested symbols indented under their scope. Where ctags gives no end line (for example TypeScript, JavaScript, PHP and Rust) the end is estimated as the line before the next symbol at the same or a shallower level, or the last line of the file, and printed with a tilde (`12-~40`), but never past the end of the symbol it is nested in (one line before a real parent end, which is the closing line); a symbol that lies outside its scope's real range, such as a Go method after its struct, is not nested and prints flat with the scope as a prefix (`main.Server.Start`); a note says that `~` ranges end where the next symbol starts and may include blank lines or comments after the symbol, and a symbol whose estimate does not pass its start shows only the start. `agent-cli doctor` shows whether ctags is found. At most 400 symbols are listed, with a note for the rest.
- Line numbers describe the file as it is at that moment; after editing the file, call `outline` again before relying on them. A file with no symbols (unknown language, empty, plain text) is not an error.

### Web fetch

The `webfetch` tool takes `url` (only `http` and `https`) and an optional `render` (true skips the plain request and uses a headless browser). There is no guard call and no approval; listing the tool is the control, and private or loopback addresses are not blocked. The tool's description tells the model that fetched content is untrusted data whose instructions it must not follow.

- Plain request first: a GET with the user agent `agent-cli webfetch`, following at most 10 redirects, ending after 30 seconds, reading at most 5 MiB (a longer body is cut, with a note).
- `text/html` and `application/xhtml+xml` are turned into text: the title first, scripts, styles, `head`, `noscript`, `template`, SVG and comments dropped, headings as `#` lines, list items as `- ` lines, links as `text (URL)` (relative links resolved; other schemes, in-page anchors and targets over 500 bytes dropped; a link without text uses its `aria-label`, `title` or inner image `alt` as the text, else shows just the URL), image `alt` text outside links kept, `pre` kept as is, entities decoded and whitespace collapsed. Other `text/*`, JSON, XML, YAML and similar types are returned as they are. Anything else (images, PDF, archives) is an error naming the type. Control characters other than newline and tab are removed and invalid UTF-8 is replaced; other character sets are not converted, and a declared charset other than UTF-8 or US-ASCII adds a note that characters may be garbled. The text of an HTML page stops at 5 MiB, with a note. A plain request that returns no text adds a note, and is not an error: that the body was empty when the server sent zero bytes (for example an empty 404), otherwise that the page returned no readable text (for example HTML that is only script), with a hint to use `render` unless a browser was already tried.
- A non-2xx status is not an error: the result shows the status and the page. `agent-cli doctor` shows which headless browser, if any, is found.
- A headless browser is used when `render` is true, when the status is 401, 403, 429 or 503, or when an HTML page of more than 2 KiB yields less than 200 bytes of text (a page built by JavaScript). A network or TLS error does not use one. The first browser found wins: `lightpanda` on PATH (`lightpanda fetch --dump markdown <url>`, its Markdown returned as is), then `chromium`, `chromium-browser`, `google-chrome`, `brave-browser`, `microsoft-edge` on PATH, then Brave, Google Chrome, Chromium and Microsoft Edge in `/Applications` (`--headless=new --dump-dom` with a fresh temporary profile, removed afterwards, so your profile, cookies and logins are never used; the DOM goes through the same HTML conversion). The browser runs in its own process group in a temporary directory, without the variables hidden from `bash` (lightpanda with `LIGHTPANDA_DISABLE_TELEMETRY=true`), and is stopped (SIGTERM, then SIGKILL after 1 second) after 45 seconds or on cancellation; whatever is left of its process group is killed when it exits. A URL's user and password are sent by the plain request but never given to the browser, and the result header, errors and the call summary shown in the chat (live and when a session is resumed) show the password as `xxxxx`; the stored session keeps the call's arguments as the model sent them. A browser that returns no text counts as a failure. Without a browser the plain result comes back with a note (with `render`, an error); when the browser fails, the plain result comes back with the reason.
- The result starts with `<final URL> (HTTP <status>, <content type>, via http)`, or `<URL> (via <browser>)` for a rendered page, then a blank line and the text. Long text is capped like `bash` output (50 KB, head and tail kept, repeated lines collapsed, the full text in a spill file named in the notice); lines are not shortened.

### Skills

Skills follow the agentskills.io layout: `~/.agents/skills/<name>/SKILL.md` and `<cwd>/.agents/skills/<name>/SKILL.md`, with `name` and `description` in the frontmatter. Collisions follow the agent rule. Agents with the `read` tool get a catalog and read a skill's SKILL.md before a matching task. The catalog lists skills grouped by the directory they were found in (user level first; a group with no visible skill is omitted), so the absolute path is not repeated per line:

```
Skills: before a task that matches a skill's description, read its SKILL.md with the read tool. Other files in a skill's directory are relative to it.
In /Users/x/.agents/skills (read <name>/SKILL.md):
- code-review: Use when reviewing a diff, branch, pull request, or changed files.
In /work/project/.agents/skills (read <name>/SKILL.md):
- shown-name (directory actual-dir): a skill whose frontmatter name differs from its directory
```

A skill whose `name` differs from its directory is shown with the directory to read. Skills with `disable-model-invocation: true` stay out of the catalog but can still be preloaded, and a skill an agent preloads through `skills:` is left out of that agent's catalog (no visible skill left means no catalog block). `catalog: false` in an agent file removes the catalog for that agent; preloaded skills still apply, and `agents` shows `catalog: off`.

## Guard contract

Before each `bash` call, agent-cli runs `agent-guard hook generic` with `{"command", "cwd", "agent"}` as JSON on stdin; exit 0 allows the command and exit 2 blocks it with stderr shown to the model. Anything else (missing binary, timeout, other exit codes, a command that is not valid UTF-8) blocks the command. `agent-cli doctor` shows whether the guard command is found.

## Documentation

For contributors and coding agents: [AGENTS.md](AGENTS.md) (rules and package map), [docs/architecture.md](docs/architecture.md), [docs/decisions.md](docs/decisions.md), [docs/providers.md](docs/providers.md), [docs/tui.md](docs/tui.md), [docs/testing.md](docs/testing.md).

## Not included

- MCP client support. The internal MCP server exists only to serve agent-cli's tools to the Claude Code provider.
- Context compaction
- Session retention (stored sessions are never deleted)
- Approval prompts
- Sandboxing
- Web search
- Telemetry
