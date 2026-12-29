# Configuration

How to configure agent-cli: the config file, providers (including the Claude Code provider), profiles, the machine-local overlay, live reload and the guard contract.

- [Config file](#config-file)
- [Claude Code provider](#claude-code-provider)
- [ChatGPT plan](#chatgpt-plan)
- [Profiles](#profiles)
- [Machine-local configuration](#machine-local-configuration)
- [Live reload](#live-reload)
- [Guard contract](#guard-contract)

## Config file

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
  sonnet: openrouter/anthropic/claude-sonnet-5.6
guard:
  command: agent-guard           # default
  timeout: 10s                   # default
limits:
  max_steps: 100                 # model round trips per run
  max_reviews: 3                 # reviewer runs per user message in the chat
  stream_idle_timeout: 180s
  bash_timeout: 120s
  bash_max_timeout: 30m
context:                         # optional; context window in tokens, for the chat's ctx meter
  sonnet: 1000000                # by alias
  openrouter/openai/gpt-5: 272000   # or by provider/model-id
image_model: openrouter/google/gemini-3.1-flash-image   # optional; model for the image tool
tui:                             # optional; chat display
  tables: true                   # default; false prints markdown tables as written
profile: claude                  # optional; the default profile (see Profiles)
profiles:                        # optional; profile name to aliases
  claude:
    primary: claude/fable
```

A model reference is looked up as an alias of the active profile, then of `models`; one that is neither is split at the first slash: `openrouter/google/gemini-pro` is provider `openrouter`, model `google/gemini-pro`. The `context` window of an agent's model is looked up by the reference as written, then by its resolved `provider/model-id`, then by a `models` alias of that reference (the first in name order that has an entry). So `sonnet: 1000000` also applies when a profile role or the full reference leads to the same model.

A provider's `type` is `openai` (the default, any Chat Completions endpoint; `base_url` is required), `claude-code` or `chatgpt` (both below).

A redirect to another host or scheme (including http to https on the same host) is refused with `redirect to another host refused`, so `base_url` must be the final address. Error texts never include the request URL.

The chat aligns markdown tables in model text ([Chat](chat.md#chat-tui)). Aligned columns depend on the terminal's width rules, so `tui.tables: false` turns this off and prints the lines as written.

The `image_model` key selects the model the opt-in `image` tool uses; see [Image generation](tools.md#image-generation).

### Listing models

`agent-cli models [PROVIDER] [FILTER]` asks the providers what they offer right now, so you can update `models` and `context` when models come and go. Without arguments it lists every provider in name order; `PROVIDER` limits it to one (an unknown name is a usage error that lists the names); `FILTER` keeps the models whose id or display name contains it, ignoring case.

- An `openai` provider is asked `GET {base_url}/models` with the key and headers a request uses. The window comes from `context_length` or `context_window` when the server sends one (OpenRouter does), and the name from `name`.
- A sign-in provider (`chatgpt`) is asked with its stored sign-in, refreshed when needed; without one it shows the `agent-cli login` hint. The window shows when the response carries a `context_window`.
- A `claude-code` provider has no list; one line says its `--model` values (sonnet, opus, haiku) are passed through.

Each line is the reference as written in the config, the window in tokens, the display name when it differs from the id, and the `models` aliases that point at it. After the list, entries of the config for that provider that it does not offer (`models`, `default_model`, `image_model`, `context` keys) are marked `not offered`, and a `context` value that differs from the provider's figure is shown as `configured N, provider says M`. A provider that could not be asked (no key, HTTP error, bad body) is reported and the others still print. Exit code 1 only when every provider failed. Nothing is cached or written to the config.

Every complete list that was fetched is also stored, whatever `FILTER` is, in `$XDG_STATE_HOME/agent-cli/models/<provider>.json` (default `~/.local/state/agent-cli/models/`, directory mode 0700, file mode 0600). `agent-cli login` and `/login` store the list they print after a sign-in. Nothing else refreshes it and it never expires; run `agent-cli models` again when models change. It feeds [shell completion](chat.md#shell-completion) and the [unknown model warning](chat.md#unknown-model-warning). A file holds the provider name and type, the `base_url` without user info, query or fragment, the fetch time and each model's id, name and window, and no key, token or header; it is ignored when the provider is gone or its type or `base_url` changed, and when it is unreadable. A provider name with characters other than letters, digits, `.`, `_` and `-` is not stored. A failed fetch leaves the old file; a write failure prints one warning on stderr.

```
$ agent-cli models openrouter sonnet
openrouter (openai)
  openrouter/anthropic/claude-sonnet-5.6  1000000  Anthropic: Claude Sonnet 5.6  sonnet
  1 of 312 models shown
  not offered: models.old = openrouter/anthropic/claude-2
  context.openrouter/anthropic/claude-sonnet-5.6: configured 100000, provider says 1000000
```

## Claude Code provider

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
- A Claude Code rate limit warning (status other than `allowed`, with the reset time) is shown when its text (status and reset time) differs from the last one shown, shared by the main agent and all subagents of a process. Repeats of the current text stay silent, however many turns and subagents report it; a status that flips back (warning, rejected, warning) is shown each time.
- Within one bridged run at most 4 `agent` calls run at the same time; further ones wait. A subagent may use any provider, including this one.
- The chat's primary agent works on this provider. Claude Code keeps the transcript: the first bridged turn of a chat starts a Claude Code session with `--session-id <uuid>`, later turns pass `--resume <uuid>`. These are ordinary Claude Code session files under `~/.claude/projects/<project path>/`, so they also show up in Claude Code's own resume list for that directory; agent-cli never deletes them. The agent-cli session stores the Claude Code session id and provider name, plus only the user message and the final assistant text of each bridged turn (no tool calls or results), which feed the resume replay, title, `sessions` and any later turn on another provider. A cancelled or failed turn is stored with `cancelled` or the error as its reply, and the next turn resumes the same Claude Code session. `/clear` starts without one.
- For the chat's primary agent, Claude Code's stdin stays open during the turn, so messages you queue are written to the running process; each one appears in the scrollback when Claude Code hands it to the model, and one turn of agent-cli can span several Claude Code turns. The agent-cli session stores them in that order with the final text of each Claude Code turn; an interrupted Claude Code turn stores no answer. Subagents and `agent-cli run` still send one message and close stdin.
- Conversation Claude Code has not seen (turns on another provider before a switch through live reload or `--model`, or since the last bridged turn) is sent once, at the start of the next bridged turn, as a `<conversation>` block of earlier user and assistant texts before the new message.
- If Claude Code cannot resume the stored session (`No conversation found with session ID`: its file was deleted, the chat moved to another directory, or similar), the same turn runs again in a new Claude Code session that gets the whole conversation as such a block, and one warning line says so. Other failures, such as not being logged in or a rate limit, are not retried.
- The system prompt is passed on every turn with `--system-prompt-snapshot off`, so agent file, AGENTS.md and skill edits apply on the next turn of a resumed session as with other providers. Measured on Claude Code 2.1.341: with the default (`on`), a resumed session keeps the prompt of its first request even when a later launch passes another one.
- The system prompt is a command line argument, so it is visible in the process list like any other argument.

Terms: the official binary runs unmodified with the user's own login. agent-cli does not read or forward credentials and does not intercept Claude Code's API traffic. Anthropic's documentation allows a user to sign in to the unmodified binary with their own subscription, and forbids third parties from routing requests through plan credentials on behalf of users. It does not explicitly address a personal tool driving `claude -p`, so using this provider is the user's own decision.

## ChatGPT plan

Preview: a provider of type `chatgpt` signs in with OpenAI's "Sign in with ChatGPT" flow, and its models are requested through OpenAI's Responses API with the ChatGPT plan's allowance instead of an API key. Usage counts against the plan's limits; see them at https://chatgpt.com/settings/usage.

```yaml
providers:
  chatgpt:
    type: chatgpt                  # no other keys: base_url, api_key_env, headers, command and append_system_prompt are a load error
models:
  luna: chatgpt/gpt-5.6-luna       # chatgpt/<slug>, with a slug from the list login prints
```

Sign in once with `agent-cli login`, or with `/login` in the chat, then use `luna` (or `chatgpt/<slug>`) like any other model. An agent's `effort` is passed to the provider as written (`low`, `medium`, `high` and so on, whatever the model accepts), and `limits.stream_idle_timeout` applies as for other providers. A plan usage limit answers HTTP 429; it is retried only when the provider says when.

- `agent-cli login [PROVIDER]` prints `Continue with ChatGPT` and the authorization URL, opens it in the browser (`open` on macOS, `xdg-open` elsewhere; when that fails, open the printed URL yourself) and waits up to 5 minutes for the browser to come back to `http://127.0.0.1:<port>/auth/callback`. Ctrl-C ends it and stores nothing. On success it prints the account's email, a note that requests through this provider use the plan's allowance, `Manage usage: https://chatgpt.com/settings/usage`, and the models the plan offers, each written as `<provider>/<slug>` for use in the config. PROVIDER is the provider's name in the config; it may be left out when exactly one provider has a sign-in type.
- `/login [PROVIDER]` in the chat does the same, printing the same lines into the transcript; Esc cancels the wait and stores nothing. See [Chat](chat.md#slash-commands).
- `agent-cli logout [PROVIDER]` (or `/logout` in the chat) revokes the refresh token at OpenAI (a failure is a warning; the local tokens are removed anyway) and removes the access and refresh tokens. Not being signed in is not an error.
- What is stored, per provider name: the client id OpenAI issued at the first sign-in, a random id for this installation, the account's subject and email, the ID token, the access and refresh tokens, their expiry and the granted scopes. On macOS this is the default keychain, normally the login keychain (generic password items of service `agent-cli-signin`, written through `/usr/bin/security` with the values on its standard input, never on its command line); elsewhere `$XDG_STATE_HOME/agent-cli/credentials/<provider>` (else `~/.local/state/...`), directory 0700, file 0600. The tokens are written nowhere else: not in the config, sessions, events or logs.
- A locked keychain, or one that may not ask for access ("User interaction is not allowed", typical over SSH), is an error that says so; there is no fallback to a file.
- An agent with the `bash` tool can run `security find-generic-password -s agent-cli-signin -w` like any other program and read the tokens, unless agent-guard denies `security`. Keep such a rule in the guard.
- An access token is refreshed shortly before it expires, once per process even when several agents run at once, and a sign-in, sign-out or refresh in another agent-cli process is never overwritten. When the sign-in is missing, or OpenAI reports it as ended (revoked, expired or reused refresh token; the tokens are then removed) or refuses a fresh token, the turn ends with `sign in with /login <provider> in chat or agent-cli login <provider>`.
- `agent-cli doctor` shows per provider `signed in as <email>, token valid until <time>`, or `not signed in`.

## Profiles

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
    strong: gw-opus              # a models alias
models:                          # aliases that do not depend on the profile
  commit-model: llm-gateway/glm-5.3-flash
  gw-opus: llm-gateway/claude-opus-5-5
```

- A value is a full `provider/model-id` reference or a `models` alias, from either config file, replaced by that alias's reference at load (`agent-cli profile` prints the reference). Only one step is taken, so the `models` value must be a full reference. A value that names a profile role and is not a `models` alias is a load error. A profile name or an alias name (in `profiles` and in `models`) must not be empty or contain whitespace, a slash or a control character; the load error names the key and the file.
- Resolution of a reference in an agent file, `default_model`, `--model` or the `agent` tool's per-call `model`: the active profile's aliases, then `models`, then `provider/model-id`. An alias in both uses the profile's value. With no profile active everything resolves as without profiles.
- The active profile is the first of: `--profile NAME` (chat and `run`, this process only); the environment variable `AGENT_CLI_PROFILE`; the name stored on this machine for the current project (see below); the name stored for this machine in `$XDG_STATE_HOME/agent-cli/profile` (else `~/.local/state/agent-cli/profile`, never in the config file); the config's `profile`; none. An unknown name from the flag, the variable or `profile` is an error listing the profiles; an unknown stored name is a warning and the next source is used, so a stale state file cannot stop the tool.
- A profile that lacks an alias another profile defines gives a load warning naming the missing aliases, since switching to it would leave agents unresolvable. An agent whose alias does not resolve under the active profile is reported like any unresolvable model reference.
- The `agent` tool's per-call `model` offers the aliases of the active profile plus those of `models`.
- A profile role's model changes with the profile, so key its `context` window by the full `provider/model-id` or a `models` alias of it, not by the role.
- `agent-cli profile` prints the active profile, where it came from (`flag`, `environment`, `project state`, `state file`, `config default`, `none`), and every profile with its aliases, the active one marked `*`; with `project state` it adds `project: ROOT`. `agent-cli profile NAME` checks the name and stores it for this machine (directory created, file mode 0600, atomic write); `agent-cli profile --clear` removes it. With `AGENT_CLI_PROFILE` set they say that it still overrides the stored name; when the current project has its own choice they say that it still wins there. `agent-cli profile --project NAME` stores the name for the current project only, and `agent-cli profile --clear --project` removes that choice (the flags come before NAME). In the chat, `/profile` prints the same summary, `/profile NAME` stores a name like the command and `/profile --project NAME` stores it for the chat's project.
- The project is the nearest directory upward from the working directory (symlinks resolved) that holds a `.git` entry, else the working directory itself. So a monorepo subdirectory shares the repository's choice, while a git worktree or submodule has its own. The choice lives on this machine in `$XDG_STATE_HOME/agent-cli/projects/`, one file per project named by a hash of its root (the name on line 1, the root on line 2), never in the repository; the profiles themselves stay in the config. An unknown or unreadable project choice is a warning and the machine-wide name is used.
- Live: the stored names (the project's and the machine's) are read with the configuration at the start of every agent run, so a switch applies from the next chat turn and the next subagent call, in this and every other running agent-cli that is not pinned by `--profile` or `AGENT_CLI_PROFILE`. In a pinned chat `/profile NAME` says so and changes nothing. A running subagent keeps the model it started with. Sessions are not tied to a profile; a resumed one uses the active profile. When the switch moves the chat's primary between a `claude-code` provider and another type, the earlier turns reach the new provider as described under Claude Code provider.
- A machine-wide switch does not move a project that has its own choice; `agent-cli profile NAME` and `/profile NAME` say so in such a project.

## Machine-local configuration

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
- `default_model`, `default_agent`, `profile`, `image_model` and each field of `guard`, `limits` and `tui` are overridden where the local file sets them. A value left out or set to its zero value in the local file does not override (`tui.tables: false` is a set value and does); to stop using a shared default profile on one machine, select another profile there.
- A local file with no YAML document (empty, whitespace or only comments) is no overlay: no error, no warning.
- Checks that need the whole picture (`default_model`, profile values and completeness, the default profile) run on the merged result, so `config.yaml` may refer to a provider only the local file defines: on a machine without it, an agent using it reports `unknown provider` with its name.
- The local file is read again with the main file at every agent run; an invalid one keeps the last good configuration with one warning, like an invalid main file. Errors and warnings name the file they come from. `agent-cli profile` prints a final `local config: <path>` line when it was loaded.

## Live reload

The config file (with its local overlay and the stored profile), agent files, AGENTS.md files and skills are read again at the start of every agent run: each chat turn, each `run`, and each subagent call. An edit applies from the next run, also within a turn; runs already going keep what they started with. The chat reads `tui.tables` at start-up and at the start of each turn, so a change applies from the next turn. If the config cannot be loaded (for example a half-saved file), the last good configuration stays in use and a warning is shown once; new load warnings for agent and skill files are shown once as well. `--agent` and `--model` stay in force across reloads. If the primary agent's file disappears or breaks, the next turn fails with an error and the chat recovers once the file is fixed.

## Guard contract

agent-guard is a separate program: install it from [github.com/agentnative-labs/agent-guard](https://github.com/agentnative-labs/agent-guard). Before each `bash` call, agent-cli runs `agent-guard hook generic` with `{"command", "cwd", "agent"}` as JSON on stdin; exit 0 allows the command and exit 2 blocks it with stderr shown to the model. Anything else (missing binary, timeout, other exit codes, a command that is not valid UTF-8) blocks the command. `agent-cli doctor` shows whether the guard command is found.

---

See also: [Chat and sessions](chat.md), [Agents and skills](agents.md), [Tools](tools.md).
