# Chat and sessions

How to run agent-cli: command line usage for the chat and headless `run`, the chat TUI (keys, slash commands, queued messages, attachments, pastes, the agent list) and stored sessions.

- [Usage](#usage)
- [Chat TUI](#chat-tui)
- [Attaching images](#attaching-images)
- [Long pastes](#long-pastes)
- [Slash commands](#slash-commands)
- [Sessions](#sessions)
- [Shell completion](#shell-completion)
- [Unknown model warning](#unknown-model-warning)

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
agent-cli models [PROVIDER] [FILTER]   # live model lists of the providers
agent-cli completion zsh|bash   # print a shell completion script, see Shell completion
agent-cli version
```

The `agent-cli doctor` line of this listing is in [Tools](tools.md#doctor); `agent-cli login` and `agent-cli logout` are in [ChatGPT plan](configuration.md#chatgpt-plan); `agent-cli models` is in [Listing models](configuration.md#listing-models).

Interactive mode takes an optional prompt, accepted only after an explicit `--` (`agent-cli [flags] -- "prompt"`, flags first, several words joined with a space). A positional argument without the `--` before it is a usage error, and a first word that is not a subcommand is an unknown command, so a mistyped subcommand never costs a model request. The prompt is sent as the next message once the chat has started, which is the first one in a new session, as if typed but with control characters removed (newlines and tabs stay), and it is never a slash command: `-- "/clear"` sends the text `/clear`. It is always the first submission, so text typed meanwhile cannot start a turn ahead of it. A blank prompt is ignored; with `--continue` or `--resume` it becomes the next message after the replay and its `resumed` line. `-- run` sends the word `run`. `--session-id UUID` (any version, case-insensitive, stored lower-cased) starts a new session with that id and writes its file at once, empty, so `--resume UUID` works even if nothing was sent; `--resume` also ignores the case of its argument. It fails when the id is already in use and cannot be combined with `--continue` or `--resume`.

Without `--json`, the primary agent's text streams to stdout and each finished tool call prints one line to stderr (prefixed with the agent name for subagents). Load warnings go to stderr at start, and new ones found by a reload when they appear (`warning` events in NDJSON). Ctrl-C cancels the run, every running subagent, and running commands.

With `--json`, every event is one JSON line on stdout: `kind`, `run_id`, `parent_run_id` (omitted for the primary agent), `agent` and `time`, plus fields that depend on the kind. `run_started` carries `model`, `context_window`, `profile` (the active profile, omitted when none) and, for a subagent run, `label`, the task label (see [Subagents](agents.md#subagents)), `call_id`, the parent's `agent` tool call that started it, and `prompt`, the full task text. The tool summary in `tool_started` and `tool_finished` for an `agent` call is `agent (model): label`. The kinds `user_message` and `interrupted` belong to queued chat messages and never occur in `run`.

## Chat TUI

`agent-cli` with no subcommand starts an inline chat (no alternate screen; output stays in the terminal's scrollback). It needs a terminal on stdin and stdout; otherwise it prints usage and exits with status 2. One conversation with the primary agent is kept until `/clear` or exit, and saved as a session after every turn. The primary agent is chosen at start with `--agent` and can be changed in the chat with `/agent NAME`.

While a turn runs the chat writes the terminal progress sequence `ESC ] 9 ; 4 ; 3 BEL` and removes it with `ESC ] 9 ; 4 ; 0 BEL` when the turn ends or the program exits; terminals that do not know it ignore it, and headless `run` never writes it.

Scrollback, printed once:

- a header with the agent, resolved model, cwd and the first 8 characters of the session id, ending in a dim ` · /help`, then any load warnings and, when the model is not in the provider's list that `agent-cli models` last stored, one warning with up to three similar ids (see [Unknown model warning](#unknown-model-warning))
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

### Attaching images

You can attach images to your own message (macOS only for the clipboard; elsewhere only the pasted-path trigger below works). Which key a terminal sends for Cmd+V when the clipboard holds only an image differs, so three triggers are supported:

- `ctrl+v`: reads the clipboard. With an image it is attached; with none the key is passed on, so the input's own text paste still works.
- An empty paste (what some terminals send for Cmd+V on an image): reads the clipboard the same way; with no image nothing happens.
- A paste whose whole text is the path of an existing image file (plain, with backslash-escaped characters, in single or double quotes, or a `file://` URL; surrounding whitespace is ignored; the path must be absolute): the file is attached and the path text is not inserted. The check runs in the background with a 2 second limit, so a pipe or a stalled network mount cannot freeze the chat. A path to anything else, a missing file, a directory, a check that fails or times out, or a multi-line paste is inserted as ordinary text (at the cursor when the check finishes).

If the clipboard holds a copied image file (copied in Finder), that file is attached; a copied file that is not an image attaches nothing (Finder also puts its icon on the clipboard, which is ignored). With several files copied, only the first is looked at.

Each attachment inserts a placeholder `[Image #N]` at the cursor. N counts up and restarts at 1 after `/clear` and in a new session. On send, only attachments whose placeholder is still in the text are sent, in the order the placeholders appear; delete a placeholder to drop its image. The scrollback shows your message as typed, then one faint line per image (`[Image #1] <file name> <W>x<H>`). Attaching also works while a turn runs: the image goes with your next message. If you press enter while an attachment is still being read or decoded, the send waits for it; if the attachment fails, the send is cancelled and your text stays in the input. `/help`, `/clear`, `/profile` and `/quit` never wait: they run at once, and an attachment still being read when you run `/clear` is discarded. Esc cancels an attachment that is still being read, together with the send waiting for it (before it cancels a running turn). An attachment that takes longer than 15 seconds is given up with a one-line warning.

Files and file paths go through the same checks and scaling as images read by the `read` tool (see [Images](tools.md#images)). An image that is only on the clipboard as TIFF data (a screenshot, for example) is decoded and converted to PNG by the clipboard library before those checks, so the size limits do not apply to that conversion; a failure in it prints a warning. A failure prints a one-line warning and attaches nothing. Like read images, attached images are shown to the model during that turn only. A clipboard image is saved as a PNG file (mode 0600) in the per-user temp directory (`agent-cli-<uid>` under the system temp directory, which also holds spilled bash output; files there are never deleted by agent-cli), and the text sent to the model ends with one line per image, `[Image #1]: <path> (shown during this turn only; read the file to see it again)`, so it can read the file later; an attached file gives its own path. Those lines are part of the stored message, the image data is not.

### Long pastes

A paste of more than 5 lines or more than 500 characters is not inserted as text. The input shows a placeholder at the cursor instead, `[Pasted text #N +L lines]` (L lines) or `[Pasted text #N C chars]` (one long line), and the text is kept in memory only. N counts up separately from image numbers and restarts at 1 after `/clear` and in a new session. On send, each placeholder still in the input is replaced in place by its full text, so the model, the scrollback and the stored session contain the text and never the placeholder; delete a placeholder to drop its text. A placeholder you typed by hand stays literal. If the same placeholder appears more than once (you copied it), only the first occurrence is expanded. The kept text has control characters removed (newlines and tabs stay) and line endings turned into `\n`. A message made only of a placeholder is a valid message; leading and trailing whitespace of the expanded message is removed, and a message that is then empty is not sent and leaves the input as it is. The initial prompt given on the command line does not use or clear the placeholders pending in the input. Pasted text that starts with `/` is sent as text, never run as a command (only what you type is a command). Pasting works while a turn runs. Images and pasted texts can be mixed in one message. A paste that is a path to an image is still attached as an image; any other paste that exceeds the limits is collapsed.

### Slash commands

Commands, typed as the whole input: `/help` prints the keys and commands to the scrollback (also while a turn runs), `/clear` starts a new conversation in a new session (for a session whose id was chosen with `--session-id` it keeps the id and empties that session's file instead, and the notice names no new id), `/agent` lists the usable agents (the primary one marked `*`) and `/agent NAME` makes NAME the primary agent from the next turn on, keeping the conversation (any usable agent can be primary; an unknown or broken one, or a broken config, changes nothing; `--model` still overrides the agent's model, and the notice says so; the info line shows the model the next turn will use at once, keeping the context meter's token count; the stored session resumes with the new agent from the next save; text after the name makes the input a message), `/profile` prints the profiles and `/profile NAME` stores the active one (see [Profiles](configuration.md#profiles)), `/quit` exits. Like `/profile`, `/agent` is ignored while a turn runs. Anything else starting with `/` is sent as a message.

`/login [PROVIDER]` signs in to a provider of a sign-in type (see [ChatGPT plan](configuration.md#chatgpt-plan)) without leaving the chat, and `/logout [PROVIDER]` signs out of it. PROVIDER may be left out when the config has exactly one such provider; otherwise, or for a name that does not sign in, a notice lists them. `/login` prints the same lines as `agent-cli login`, as they arrive: `Continue with ChatGPT`, the authorization URL alone on one unwrapped line (copy it when the browser does not open), then the account, the usage note and the models as `<provider>/<slug>  <name>` (a failed model list is a warning). While it waits for the browser, `esc` cancels it and no tokens are stored (the notice says so; on a first sign-in the issued client id may already be kept), `enter` does not send a message, even one held back for a loading image (a notice says sign-in is waiting), commands other than `/login` and `/logout` still run, and `ctrl+c` quits as usual, ending the wait. In the full-screen view, the agent list and the completion menu, `esc` and `enter` keep their usual meaning. While `/logout` runs, messages, `/login` and `/logout` are refused the same way. Both commands are refused with a notice while a turn runs, a sign-in waits or a sign-out runs. The next turn uses the new sign-in at once.

A completion menu opens under the input while a single-line input starts with `/` and the cursor is at its end: the commands that start with the typed text, with their help descriptions, and after `/agent `, `/profile `, `/login ` or `/logout ` the usable agents (with descriptions), the profiles or the sign-in providers that start with the typed name. It shows at most 8 rows and scrolls with the selection; text with no match, such as a path, opens nothing. `up` and `down` select (wrapping), `tab` puts the selection into the input (a command that takes a name gets a trailing space, so the names follow), `enter` runs the selection once `up` or `down` moved it since the text last changed (`/agent `, `down`, `enter` switches to the selected agent), and otherwise runs the input when it already is a whole command or name and else the selection (`/he` runs `/help`, `/agent` alone lists), with the usual rule that only `/help` runs during a turn (the completed text stays in the input), and `esc` closes the menu until the text changes; a second `esc` does what it did before. The agent and profile names are read once when the name position is reached.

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

## Sessions

Each chat is a session stored as `$XDG_STATE_HOME/agent-cli/sessions/<id>.json` (default `~/.local/state/agent-cli/sessions/`), with a random UUID as id. The file holds the directory, agent, last model reference, timestamps, a title (the first message), the last usage, the messages and, once a turn ran on a `claude-code` provider, the Claude Code session it continues (older files without it load as before); the system prompt is not stored but rebuilt from the current agent definition on resume. It is written atomically after every turn, also a failed or cancelled one, and not at all for an empty conversation (except with an explicit `--session-id`, which writes the empty file at start); a failed save is a warning line. A session created with `--session-id` carries `"caller_id": true`. `--continue` resumes the most recently updated session of the current directory that has messages (after `--cwd`, symlinks resolved; `sessions` still lists empty ones), `--resume ID` any session by id or unique prefix. A resumed session uses its own agent unless `--agent` is given; `--model` still applies. A session from another directory continues in the current one, with a notice. A session file that is corrupt or has an unknown version is skipped by `sessions` and `--continue` with one warning line per file; `--resume` fails only when the id it resolves is that file. `agent-cli sessions` prints `id  updated  agent  messages  title`, newest first; `--all` adds the directory. Headless `run` never reads or writes sessions.

## Shell completion

`agent-cli completion zsh` and `agent-cli completion bash` print a completion script. Load it from the shell's startup file; the guard keeps a missing binary silent.

```sh
# ~/.zshrc, after compinit has run
if [ -x "$HOME/.local/bin/agent-cli" ]; then source <("$HOME/.local/bin/agent-cli" completion zsh); fi

# ~/.bashrc (bash 3.2 and later; the bash-completion package is not needed)
if [ -x "$HOME/.local/bin/agent-cli" ]; then eval "$("$HOME/.local/bin/agent-cli" completion bash)"; fi
```

Bash uses `eval`, not `source <(...)`: bash before 4 (macOS `/bin/bash` is 3.2) reads nothing from a process substitution there and reports no error. With `agent-cli` on the PATH, `source <(agent-cli completion zsh)` and `eval "$(agent-cli completion bash)"` do the same. In zsh `compinit` must run before the source line; without it the script defines its functions and registers nothing, silently. The scripts register the command name `agent-cli` only, and call the binary you typed (a path outside the PATH works) to look up values.

What completes:

- subcommands in the first position, and the flags of the bare chat invocation or of a subcommand when the word starts with a dash (shown as `--name`, one letter as `-c`; a value after `-name` is completed too)
- values: agent names (`--agent`), model aliases and, for `--model`, the full `provider/id` of every model in the list that `agent-cli models` last fetched for that provider (with the display name and window), or only the `provider/` prefix for a provider that was never listed (continue typing the id; Tab never asks a provider), profiles (`--profile`, `agent-cli profile`), session ids of the current directory, at most the 50 newest (`--resume`; zsh lists them newest first, bash sorts them by name), provider names (`agent-cli models`), sign-in providers (`login`, `logout`), directories (`--cwd`) and the shell names of `completion`
- a `--cwd` on the line is passed on, so agents and sessions are those of that directory, and a `--profile` is passed on, so model aliases and agents follow that profile (an unknown profile is ignored); quotes, backslashes and a leading `~` in these values and in the typed command word are resolved first

Values come from the local config, agent files, session files and the model list cache only: no network, no keychain, no guard. A broken or missing config simply completes nothing. The `-flag=value` form is not completed.

Model ids complete from the list stored by the last `agent-cli models` (or `agent-cli login` and `/login`, which list the models after signing in). Run `agent-cli models PROVIDER` once per provider, and again when its models change; nothing refreshes the list in the background. A list is ignored once the provider is removed from the config or its type or `base_url` changes. Ids such as `openrouter/z-ai/glm-5.3:free` and `openrouter/~openai/gpt-x` complete as written; in bash the script handles the colon that bash treats as a word break itself, and in zsh a `~` is inserted backslash-escaped, which the shell reads as the same literal text.

### Unknown model warning

When the chat or `agent-cli run` starts and the model resolves to `provider/id` for a provider whose list was stored by `agent-cli models`, and `id` is not in that list, one warning is shown: the model is not in the list fetched on a date, up to three similar ids (ids that start with what you typed, or that it starts with, then the closest by spelling) and the command `agent-cli models PROVIDER` to refresh. In the chat it is a line under the header; in `run` it goes to stderr and never into the `--json` output. It is only a warning because the stored list can be stale and a model the provider added since must stay usable. Nothing is shown without a stored list, for a `claude-code` provider, or for an alias that resolves into the list. A request the provider rejects keeps the provider's own message. Switching the agent in the chat with `/agent` does not run the check.

---

See also: [Configuration](configuration.md), [Agents and skills](agents.md), [Tools](tools.md).
