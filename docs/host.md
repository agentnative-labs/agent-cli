# Host contract

For programs that run agent-cli for a user, such as a desktop app that opens one chat per task in a pseudo-terminal, shows whether it is working, reads the session file for a summary and calls a few subcommands for machine-readable answers.

- [What is stable](#what-is-stable)
- [Launching a chat](#launching-a-chat)
- [Working and idle](#working-and-idle)
- [The session file](#the-session-file)
- [agents --json](#agents---json)
- [doctor --json](#doctor---json)
- [run --bare](#run---bare)

## What is stable

Flags, exit codes, JSON field names, the values of `kind`, `status` and `source`, and the meaning of each. New optional fields, new `kind` values and new rows can appear at any time, so ignore what you do not know. The texts in `item`, `detail`, `description` and `error` and everything on stderr are for display: they may change and must not be parsed.

## Launching a chat

The chat needs a terminal on stdin and stdout. Flags come first; the prompt follows an explicit `--`.

| Argument | Effect |
| --- | --- |
| `--session-id UUID` | starts a new session with this id. The file is written before the chat appears, with no messages, so `--resume UUID` works later even if nothing was sent. Any UUID version, in either case; it is stored in lower case. Fails with exit code 1 when the id already exists, and leaves that file untouched (D44). Not allowed with `--resume` or `--continue` |
| `--resume ID` | continues the session with this id, or with this unique id prefix; the case is ignored |
| `--continue`, `-c` | continues the most recently updated session of the working directory that has messages. A host that knows its ids should use `--resume` |
| `--agent NAME` | the primary agent. Without it a new session uses the config's `default_agent`, else `default`; a resumed one uses its stored agent |
| `--model REF` | an alias or `provider/model-id` for this process, over the agent's own model |
| `--profile NAME` | the model profile for this process |
| `--cwd DIR` | the working directory, default the current one. A session resumed elsewhere continues in this directory, with a notice |
| `-- "prompt"` | sent as the next message once the chat has started: the first one of a new session, or after the replay of a resumed one. Several words are joined with a space. It is always a message, never a slash command, and an empty one is ignored (D45) |

A typical host starts a task with `agent-cli --session-id UUID --agent NAME --cwd DIR -- "prompt"` and reopens it with `agent-cli --resume UUID --cwd DIR`.

A launch that fails prints the reason on stderr and exits before the chat appears:

- a `--session-id` that is not a UUID: exit code 2
- a `--session-id` that is in use: exit code 1
- `--resume` with an unknown or ambiguous id: exit code 1
- resuming a session whose stored agent no longer exists: exit code 1; passing `--agent NAME` with an existing agent works around it

Never pass an empty id to `--resume`: `--resume ""` counts as no `--resume` and starts a new session with a generated id.

What a resume restores: the conversation, the agent and the Claude Code session, but not the model. The model comes from `--model`, else from the agent file, else from `default_model`, so a changed profile or config reaches old sessions too (D93). The `model` in the file is a record of the last turn. A host that wants a fixed model passes `--model` on every launch.

Exit codes of every command: 0 success, 1 error (unknown agent, unusable config, id in use, a failed run), 2 usage error (bad flags, a chat without a terminal), 130 interrupted. Which signals count as interrupted differs. The chat exits with 130 only on SIGINT; SIGTERM and SIGHUP are a normal quit with exit code 0, or 1 when saving the running turn fails. `run` exits with 130 on SIGINT, SIGTERM and SIGHUP during the run.

## Working and idle

The chat writes two terminal progress sequences, OSC 9;4, with exactly these bytes (D46):

| Bytes | When |
| --- | --- |
| `ESC ] 9 ; 4 ; 3 BEL` | a turn starts |
| `ESC ] 9 ; 4 ; 0 BEL` | a turn ends (answered, failed or cancelled), or the program exits with a turn still running |

Nothing is written before the first turn, so a chat without a sequence is idle. No other state and no percentage is used, and nothing is repeated during a turn. Treat the latest sequence as the current state: when queued messages start another turn right after one ended, the order of the two sequences is not guaranteed. Headless `run` writes neither.

The session is saved before the idle sequence of a turn that ended inside the chat, so the file can be read when it arrives. When a signal stops the program during a turn, the idle sequence comes first and the save after it: read the file once the process has exited.

## The session file

`$XDG_STATE_HOME/agent-cli/sessions/<id>.json` when that variable is an absolute path, else `~/.local/state/agent-cli/sessions/<id>.json`. The variable is read from the environment of the chat process. The directory has mode 0700 and the file 0600. It is replaced through a temporary file and a rename, so a reader sees the old or the new content and never a part of it; watch the directory, because the file itself is a new one after each save.

It is written:

- at start, only with `--session-id`
- at the end of a turn, also a failed or cancelled one, when the conversation has at least one message
- on `/clear` in a session started with `--session-id`: the id stays, and messages, title, usage and `claude_code` are emptied. Any other session keeps its file, and the chat moves to a new id

A turn can fail before its request is built, for example when the key variable is unset or the agent or its model no longer resolves. Its prompt does not enter the conversation, and a host sees working, then idle, with no new message in the file. With an empty conversation nothing is written: the file from `--session-id` stays as it was, and without that flag there is no file. Otherwise the old messages are written again with a new `updated`; `model` is then the reference that failed, or empty when the agent itself could not be loaded.

Nothing is written during a turn. A resume that ends without a turn leaves the file unchanged, so a new `--agent` is stored only after the first turn. Headless `run` never writes a session.

```json
{
  "version": 1,
  "id": "0a1b2c3d-4e5f-4a6b-8c7d-0123456789ab",
  "cwd": "/Users/me/project",
  "agent": "default",
  "model": "sonnet",
  "created": "2026-12-27T17:03:10.123456+03:00",
  "updated": "2026-12-27T17:03:15.654321+03:00",
  "title": "read a.txt",
  "usage": {"prompt_tokens": 1200, "completion_tokens": 40, "total_tokens": 1240},
  "caller_id": true,
  "messages": [
    {"role": "user", "content": "read a.txt", "time": "2026-12-27T14:03:11Z"},
    {"role": "assistant", "content": "", "tool_calls": [{"id": "c1", "type": "function", "function": {"name": "read", "arguments": "{\"path\":\"a.txt\"}"}}], "time": "2026-12-27T14:03:13Z"},
    {"role": "tool", "content": "hi", "tool_call_id": "c1", "time": "2026-12-27T14:03:13Z"},
    {"role": "assistant", "content": "It says hi.", "time": "2026-12-27T14:03:15Z"}
  ]
}
```

| Field | Meaning |
| --- | --- |
| `version` | format version, see below |
| `id` | the session id, also the file name |
| `cwd` | working directory of the last launch that saved, symlinks resolved |
| `agent` | the primary agent a resume picks |
| `model` | model reference of the last turn as written (alias or `provider/model-id`); empty before the first turn |
| `created`, `updated` | RFC 3339 with the offset of the machine that set the value (`Z` on a UTC machine) and zero to nine fractional digits; parse them with a full RFC 3339 parser |
| `title` | the first message on one line, at most 80 characters; empty before it |
| `usage` | tokens of the primary agent's latest request; omitted when unknown |
| `caller_id` | `true` for a session started with `--session-id`, else omitted |
| `claude_code` | `id`, `provider` and `seen` of the Claude Code session that holds the conversation; omitted until a turn ran on such a provider |
| `messages` | the conversation in order; `[]` when there is none |

| Message field | Meaning |
| --- | --- |
| `role` | `user`, `assistant` or `tool` |
| `content` | the text; empty for an assistant message that only calls tools. A failed tool result starts with `Error: ` |
| `tool_calls` | on an assistant message, its calls: `id`, `type` (`function`) and `function` with `name` and `arguments` (a JSON text); omitted when there are none |
| `tool_call_id` | on a tool message, the call it answers |
| `time` | when the message entered the conversation: RFC 3339, always UTC, to the second; omitted when unknown |

`time` is when a user message was sent, when an assistant message was complete and when a tool returned. A message queued during a turn gets the time it was handed to the model. The results of parallel calls are stored in the order of the calls, so their times can be out of order among themselves. Messages stored by a version without the field have no `time` and never get one. It is never sent to a provider (D96).

Not in the file: the system prompt, images (a message keeps only its text with the image paths), reasoning, and the work of subagents beyond their answer. On a `claude-code` provider only the user's messages and the final text of each Claude Code turn are stored, without tool calls; there a cancelled turn ends with the assistant text `cancelled` and a failed one with `Error: ...`. On the other providers such a turn can end with a user or tool message.

The rule for `version`: adding an optional field does not change it; removing or renaming a field or changing its meaning does. agent-cli refuses to load a version it does not know, and a reader should do the same.

## agents --json

`agent-cli agents --json [--cwd DIR]` prints one JSON array on stdout, sorted by name:

```json
[{"name": "reviewer", "description": "Reviews diffs.", "model": "sonnet", "model_ref": "openrouter/anthropic/claude-sonnet-5.6", "source": "user"}]
```

| Field | Meaning |
| --- | --- |
| `name` | the value for `--agent` |
| `description` | empty when the file has none |
| `model` | as written in the agent file; empty when absent, and then `default_model` applies |
| `model_ref` | the resolved `provider/model-id`; empty when it does not resolve |
| `source` | `user` (`~/.agents`), `project` (`<cwd>/.agents`) or `embedded` (built in) |
| `error` | why the agent cannot be used, such as an unknown model; omitted when it can |

A file that cannot be parsed is not in the array. Load warnings go to stderr. Exit code 0, 1 when the config or the directory is unusable, 2 for bad flags; stdout is empty for 1 and 2.

## doctor --json

`agent-cli doctor --json [--cwd DIR] [--agent NAME]` prints one JSON object on stdout and makes no network request, so it can run often:

```json
{"ready": true, "agent": "architect", "model_ref": "openrouter/x", "checks": [{"kind": "provider", "name": "openrouter", "status": "ok", "item": "provider openrouter", "detail": "api_key_env OPENROUTER_API_KEY is set (needed for requests to this provider)"}]}
```

`ready` answers whether a chat with this agent could start and send its first request. It does not validate the agent's `effort` or other per-request settings, and `ready: true` does not promise that the first request succeeds: a key can be rejected and Claude Code can be logged out. It is true when all of these hold:

- the config loads
- the agent (`--agent`, else the one a new chat would pick) exists and has no load error
- its model resolves
- every row of that model's provider is `ok`: key and header variables set, signed in, or the `claude` command found as an executable file. A provider without a key is ok

Nothing else counts. Without agent-guard a chat starts and only its `bash` calls are refused. No sign-in is tried: for a `claude-code` provider only the command is checked. `ready` does not know about a `--model` or `--profile` you pass to the chat.

`agent` and `model_ref` are what was evaluated, empty when it could not be determined. When the agent or its model is the reason, no row shows it for that agent, so the text is on stderr.

| `kind` | Row |
| --- | --- |
| `version` | the running version; `detail` is the version alone |
| `config` | the config file |
| `provider` | one configured provider, its config name in `name`. A provider can have several rows, one per variable |
| `image_model` | the model of the `image` tool |
| `agent_guard` | the agent-guard command |
| `ctags`, `browser`, `git` | optional programs |
| `agents`, `skills` | how many were found |
| `loader` | one row per load warning |

`status` is `ok`, `missing` or `problem`. `name` is present only on `provider` rows. Rows that depend on the config are absent when it does not load. No row holds the value of a variable.

Exit code: 0 when ready, 1 when not (the JSON is printed in both cases), 2 with an empty stdout for bad flags or a bad `--cwd`. The text form always exits 0 for a finished report.

Key variables, `PATH`, `HOME`, the XDG variables and `AGENT_CLI_PROFILE` are read from the environment of the calling process. An app started from the desktop usually has another environment than a shell, so call `doctor` with the same environment you give the pseudo-terminal, or the answer is about a different setup.

## run --bare

`agent-cli run --bare [--model REF] [--profile NAME] [--cwd DIR] [--json] "prompt"` is one model call for the host itself, such as writing a commit message. It needs a config with a provider and nothing else from the user. The prompt comes from the arguments, or from stdin when there are none.

- Sent: the prompt as the only message. The model is `--model`, else `default_model`.
- Not sent: any system prompt of agent-cli (agent body, `AGENTS.md` files, skills catalog, environment block) and any tool. No agent is loaded, so a broken default agent does not matter.
- Not touched: agent-guard, sessions, review tracking and the tool usage log.
- On a `claude-code` provider Claude Code's own system prompt stays, whatever `append_system_prompt` says.
- `--agent` with `--bare` is a usage error.

Output is as for `run`: the text on stdout, or one event per line with `--json`, where `agent` is empty. Errors and warnings go to stderr. An answer that is empty or only whitespace is an error.

For `run` and `run --bare`, an unusable config, a bad `--cwd` and usage errors happen before the run starts. `--json` then prints no events at all, not even a final one, so a host must handle an empty stdout with a non-zero exit code.

Use stdout only when the exit code is 0. Text is streamed as it arrives, so a call that fails later may already have printed a part of it.
