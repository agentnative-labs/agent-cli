# TUI

`internal/tui`, an inline Bubble Tea v2 program around `agent.Run`. User-visible behaviour is described in [README.md](../README.md) ("Chat TUI"); this file is for changing the code. Rationale: [decisions.md](decisions.md) D16 to D21.

## Layout and what goes where

Inline: no alternate screen. Two kinds of output:
- Scrollback (printed once, never redrawn): `Model.printLines` joins lines and sends them with `tea.Println` in one write (an empty result is `blankLine`, a space). Contents: header (`Init`, or with the resume replay in one write), the resume replay (`replay.go`), the user's message (`userLines`), the primary's committed text and tool lines, subagent finish lines, the turn end lines and the summary.
- Live area (`View`, view.go), top to bottom: the unfinished last line (`TailView`) or, while a turn runs with nothing to show, the reply line (spinner, activity, elapsed); a rule with the session title; the input; a rule; the info line (`agent · model · profile · ctx ...`, the profile from `Meter.Profile` and only when one is active, cut by `fitWidth` like the rest); while a turn runs or the list has focus, a blank line, the key hint line (when there is a subagent row to point at), the agent list and the open detail. `View` reads only the reducer's current state, so its cost does not depend on conversation length.

Scrollback lines are styled strings written raw, so `downsample` (print.go) converts them with `colorprofile` to the terminal profile that `tea.ColorProfileMsg` reported (`TrueColor` or `Unknown` pass through).

## Files

- `model.go`: `Model`, `Run`, `Update`, `finishTurn`, `shutdown`, `eventBuffer`, `runGuard`, constants for keys, commands and the tick. `submit.go`: `submit`, `runCommand`, `startTurn`, `escape`.
- `reducer.go`: `Reducer`, `Apply`, `StartTurn`, `EndTurn`, `finishRun`, `turnSummary`, duration formatting.
- `assistant.go`: committing the primary's text (`commitText`, `commitLine`, `endMessage`), `wrapRows`, `TailView`, `userLines`, spacing state (`blockKind`, `message`).
- `activity.go`: `lineBuffer`, `activityLog` (per-subagent log), `Subagents`, `Detail`.
- `agentlist.go`: `Rows`, `runState.parts` (the content of a row), `PrimaryActivity`, `formatTotal`, truncation helpers. `rowfit.go`: `rowParts` (`fit`, `segments`) and the styled `segment`s a row is made of. `wording.go`: the phase and tool wording of activities (`toolActivity`).
- `listfocus.go`: focus and selection (`enterList`, `listKey`, `reconcileList`). `listview.go`: the hint line, the selection gutter, the list and the detail rule.
- `attach.go`: image attachments (`attachState`, `ctrlV`, `pasteAttach`, `attached`, `take`). `attachjobs.go`: the commands (`attachCmd`, `fromClipboard`, `readClipboard`, `pastedFileJob`, `processFile`, `processData`). `pastepath.go`: `pastedPath`, `unshell`. `paste.go`: collapsed long pastes (`collapse`, `expand`, `pasteText`).
- `progress.go`: the OSC 9;4 constants and `endProgress`.
- `replay.go`: the resume replay (`replay`, `replayLines`, `replayMessage`, `replayWait`).
- `markdown.go`, `styles.go`, `help.go`, `session.go` (`Options`, `Recorder`, `Meter`, `contextMeter`, `compactCount`, `sanitize`, `prefixLines`).

## Reducer and model

`Reducer` is a pure state machine: `Apply(ev, out) []string` takes one agent event, appends the scrollback lines it completes and updates the live state (runs, tails, meter, turn totals). It takes a clock function, never calls Bubble Tea, and is driven directly by most tests. `Model` owns everything else: the textarea, focus, key handling, commands, the running turn's context, saving and printing.

State kept: `runs` (primary and subagents of the current turn; finished subagents stay until the next `StartTurn` or `/clear`), the primary's `tail` (`lineBuffer`), `msg` (fence and blank-line state), `last` (`blockText` or `blockTools`), turn totals, the `Meter`, the width. Run states are found by run id; an event for an unknown run creates it (this also covers a missing `run_started`). The primary's timers start at the turn start.

What `Apply` does per kind: `run_started` records the model and, for a subagent, its task label and remembers its `call_id` (`started`, cleared at `StartTurn`); `waiting` counts a request and ends the primary's message; `text_delta` commits completed lines (primary) or fills the run's log (subagent); `tool_started` ends the primary's current message (committing its unfinished line) and records the running tool, with no tool line; only `tool_finished` prints one: a faint one for the primary (for the `agent` tool only when the call is an error whose call id never appeared on a subagent `run_started`, such as invalid arguments, a refused or cancelled call or the depth limit; otherwise the delegated run prints its own finish line) or a log entry for a subagent; `usage` updates the meter (primary only) and the turn totals (all runs); `run_finished` removes the primary or prints the one finish line of a subagent run; `warning` prints a yellow line. Text, summary, tool, agent, model and label fields are `sanitize`d first (drops C0 controls except newline and tab, DEL, C1, U+202A to U+202E, U+2066 to U+2069, U+2028 and U+2029; joiners stay). Error text, header lines, the title and the replayed conversation are sanitised too. Reasoning deltas only set the phase `thinking`; their text is dropped.

## Tick and event buffer

The agent `Sink` is `eventBuffer.push` (mutex-protected append), called from any goroutine. `Update` handles `tickMsg` every `tickInterval` (80 ms): advance the spinner frame, `drain` the buffer through the reducer, print the lines, schedule the next tick. A tick carries its turn number and is dropped when the turn changed or nothing runs, so ticking stops with the turn and an idle chat redraws nothing. `drain` swaps in a spare slice to avoid allocation. The buffer is drained once more in `finishTurn` and in `shutdown`.

Turn lifecycle: `submit` (trim input; `/help`, `/clear`, `/profile`, `/quit` handled; other text starts a turn) increments `turn`, calls `StartTurn`, and returns a batch of the user lines, the run command and the first tick. The run command registers with `runGuard`, calls `agent.Run` and returns `turnDoneMsg`. `finishTurn` drains, calls `EndTurn` (commits what is left, prints `cancelled` or a red `error: ...`, drops runs without a finish event, returns the summary), saves the session (a failure prints a warning line), clears `running`, and quits if a quit was pending. While a turn runs, `submit` ignores everything except `/help`.

## Progress sequence and initial prompt

`startTurn` returns `tea.Sequence(tea.Raw(progressWorking), tea.Batch(print, run, tick))` and sets `progress`; `finishTurn` returns `tea.Sequence(tea.Raw(progressIdle), commit)` and clears it, also for a failed or cancelled turn. Both are `ansi` constants (`internal/tui/progress.go`): `ESC ] 9 ; 4 ; 3 BEL` and `ESC ] 9 ; 4 ; 0 BEL`, written once per state change and nothing else. `tea.View.ProgressBar` is not used (D46). When a quit is pending, `finishTurn` leaves `progress` set and `Run` writes the idle sequence to the output after `Program.Run` returns (`endProgress`); the same covers SIGTERM and SIGHUP during a turn.

`Options.Prompt` (sanitised, then trimmed; blank is ignored) is started by `Init` (on a resume by `replay`, below) as `tea.Sequence(header, startTurn(prompt))`. `startTurn` runs inside `Init`, so the turn is marked running before any key is handled and typed text cannot start a turn ahead of it; it is never parsed as a slash command and appears in the scrollback like a typed message (D45).

Known limit of the progress signal: the idle sequence of one turn and the working sequence of the next are issued by separate commands, so when a new turn starts within microseconds of the previous one ending their order on the wire is not guaranteed; a host should treat working and idle as the latest state seen, not as strictly paired.

## Resume replay

A model built on a non-empty conversation has `replaying` set. `Init` does not print the header; it only returns `replayWait` (a `tea.Tick` of `replayWidthWait`, 200 ms). Bubble Tea sends the window size and the colour profile from separate goroutines, and separate print commands have no guaranteed order, so the header must not be a print of its own. `replay` runs once, when both `tea.WindowSizeMsg` and `tea.ColorProfileMsg` have been handled (`replayIfReady`) or when the `replayWaitMsg` fires, whichever is first. It prints the header lines (with the load warnings), then `replayLines`, in one `printLines` call and, if `Options.Prompt` is set, then starts that turn (so `startTurn` runs from `Update` here, not `Init`). A size of 0x0, which a non-terminal output reports, does not change the width. When the wait ended first the reducer width is 0 and the text is unwrapped with the default colour profile, and the closing rule uses the default width 80. While `replaying`, `submit` does nothing (the typed text stays in the input), which keeps the initial prompt the first message.

`replayLines` takes the last `replayMaxMessages` (200) stored messages, with a faint `N earlier messages not shown` line and one blank line first when some were cut (a user message adds no second blank line), and runs each through `Reducer.replayMessage` with the live functions: `userLines` after a blank line; `commitText` and `endMessage` for assistant text (the `●` marker, markdown, wrapping and blank line rules are the live ones); one `blockLine` per stored tool call, `toolHead` of the stored name (joined to one line and cut to 40 cells, live and replayed alike) and `tool.Summary` of the arguments, faint and without a duration. Tool results, system, synthetic and empty messages print nothing. A Claude Code bridged turn stores only the user text and the final assistant text, so those are all that is replayed; its tool and subagent lines are not stored. The last line is `rule(width, "resumed")`, printed even when no message was printable, and never for a conversation with no messages. The reducer's spacing state is reset afterwards; nothing else (conversation, meter, title, session file) is touched, and the lines are printed once, so `View` is unaffected.

## Keys and focus

Two focus states: the input (`focusList` false) and the agent list (`focusList` true, input blurred). `selected` and `detail` are run ids, so the selection follows the run, not the row.

- enter: send; in the list, open or close the selected run's detail.
- ctrl+j, shift+enter: newline (`InsertNewline` binding; shift+enter needs the Kitty keyboard protocol).
- ctrl+v: attach an image from the clipboard (see Attachments); with no image the key reaches the textarea afterwards.
- down: on the last visual input row with at least one subagent, move into the list (`enterList`); in the list, next row.
- up: in the list, previous row, or back to the input from the first.
- esc (`escape`, one step per press, in this order): with the list focused, close its open detail, else back to the input; with the detail open and focus in the input, close it; else cancel the pending attachments and the held-back submit (`attachState.abandon`); else cancel the running turn.
- ctrl+c: cancel the running turn, quit when idle. ctrl+d: quit when the input is empty (also from the list).
- A printable key in the list returns focus to the input and is inserted. A paste does too.
- `/help` prints `helpLines` (also while running), `/clear` resets conversation, meter, title, runs and starts a new session (`Recorder.Reset`; a caller-chosen id stays and its file is emptied in place, with a notice that names no new id), `/profile` (profile.go, `profileArg` also accepts `/profile NAME`) prints `Config.ProfileSummary` from `Loader.Config` as faint lines, and with a name calls `config.SwitchProfile` unless the loaded config is `Pinned` (flag or environment; then a faint notice, nothing written) and sets `Meter.Profile` at once; errors print as warnings. The profile name is sanitised where it enters the meter (the reducer's `Apply` and `newModel`). A turn that is running ignores `/profile` like any other message. `/quit` quits.

Quit during a turn: `quit` sets `quitting`, cancels the turn and waits for `turnDoneMsg`; `Run` also handles SIGHUP (`p.Quit`) and afterwards `shutdown` waits on `runGuard.closeAndWait` so no child process outlives the program, then drains and saves.

## Attachments

State is `Model.attach` (`attachState`): the injected `clipboard.Reader` (`Options.Clipboard`, nil disables the clipboard triggers), the directory for saved clipboard images (`Options.ImageDir`, `tool.SpillDir()` in `cmd/agent-cli`), the pending `items` (placeholder and `tool.Image`), `seq` (the last placeholder number), `busy` (commands in flight), `submitWhenReady`, `gen` (bumped by `/clear` through `reset`; a result carrying an older generation is dropped in `attached`), `timeout` (`attachTimeout`, a field so a test can shorten it) and the shared `ctx` and `cancel` that Esc uses to cancel every command in flight (`begin`, `finish`, `cancelPending`).

Triggers (decision D38), all checked in `Update` before the textarea sees the message:
- `ctrl+v` key press (`ctrlV`, before the list-focus handling, which would swallow it): returns a command that reads the clipboard. The key is carried in `attachedMsg.pass`; when nothing was attached, `attached` hands it to the textarea, whose own binding then pastes text.
- `tea.PasteMsg` with empty content (`pasteAttach`): the same command, nothing passed on.
- `tea.PasteMsg` whose text `pastedPath` shapes as one absolute path (a single line, after unescaping; `Update` does no filesystem access). The command `pastedFileJob` asks `tool.IsImageFile` (stat, regular-file check, 512 byte sniff) under `pasteCheckTimeout`; an image goes on to `processFile`, anything else, an error or a timeout hands the original text back in `attachedMsg.pass` as a `tea.PasteMsg`, which `attached` gives to the textarea at the cursor of that moment (and returns focus to the input first, as `Update` does for a paste).

Flow: `attachCmd` (the only place that makes a command, so nothing that can block runs in `Update`) increments `busy` through `begin` and returns the command; the command runs the job in its own goroutine under `timeout` and the shared Esc context and returns `attachedMsg` as soon as the job finishes or that context ends (a job that ignores its context is abandoned), so the pending state is always released; `attached` decrements `busy`, drops a result of an older `gen`, then on success numbers the placeholder (`[Image #N]`, inserted with `InsertString`) and records the item, on failure prints a yellow warning (`ErrUnsupported` is silent; a timeout or Esc reads `timed out` or `cancelled`) and cancels a held-back submit, and finally runs a submit that was held back. The clipboard reader call is wrapped in a recover (`readClipboard`), because the macOS library decodes TIFF data itself. A clipboard image is processed with `tool.ProcessImage(ctx, "", data)` and then written with `tool.SaveImage` (0600 PNG in `ImageDir`); the saved path becomes `Image.Path`. A copied file or pasted path is read once with `tool.ReadImageFile` and processed from its own path.

Submit (`submit.go`): the three slash commands run at once and clear `submitWhenReady`; any other submit while `busy > 0` and no turn is running returns at once with `submitWhenReady` set (the text stays in the input, so nothing is lost) and runs again from `attached` when the last command is done; while a turn runs only `/help` is handled. Otherwise `compose` builds the message (`userTurn`): `take` keeps the items whose placeholder is still in the text, orders them by position, appends one `[Image #N]: <path> (shown during this turn only; ...)` line each to the prompt, and returns the `llm.Image`s (`RunParams.Images`) and the faint scrollback lines. Pending items and texts are dropped only when the message is sent. The title is taken from the expanded text, without the path lines. The initial prompt skips `compose` (`plainTurn`): it is sent as given and leaves the pending images and pasted texts in place.

## Collapsed pastes

`paste.go`: a `tea.PasteMsg` that the image triggers did not take (also a path-shaped paste that turned out not to be an image, which `applyAttached` hands over) goes through `pasteText`. `attachState.collapse` normalises line endings, `sanitize`s the text (it bypasses the textarea) and counts lines (one trailing newline ignored) and characters; above `pasteMaxLines` or `pasteMaxChars` it stores a `pastedText` in `texts`, numbers it with `textSeq` and `InsertString`s the placeholder; otherwise the textarea gets the paste with the same line ending normalisation, so a CRLF paste adds one row per line. `reset` (`/clear`) clears both. `compose` (from `submit` only) calls `take` on the typed text (images), then `expand`, a single pass that replaces the first occurrence of each pending placeholder by its text (a repeated placeholder stays literal after the first), and trims leading and trailing whitespace of the whole message (interior whitespace stays). When nothing is left, nothing is sent and the input and the pending lists stay as they are. After a send, texts whose placeholder is gone are dropped with the rest. The expanded text is what is printed, titled and sent; the image path lines stay last. The initial prompt is never expanded and does not consume the pending images and texts. Slash commands are matched in `submit` on the typed text, before expansion. Decision D48.

## Agent list and detail

`Rows` yields one row per run: the primary (`●`) first, subagents (`○`) in start order, finished ones as `✓` or `✗`, plus one indented row per tool when a run has several tools running. `Rows` takes the width left after the two-column selection gutter, which `listLines` puts in front of every row: `› ` in the accent colour on the selected row while focus is in the list, two spaces otherwise. There is no reverse video.

A row is `marker name · model  label  activity elapsed` with the run's total time and tokens right-aligned (`26s · 51.9k`). The model is the reference as written (alias when one is used), faint; the label is the subagent's task label from `run_started` (the primary has none); the activity and its elapsed time are shown only while the run is active. A finished row is faint all through (name in a faint accent), keeps the label and has no activity. Fitting (`rowParts.fit`), in order: the activity is truncated, the label is truncated, the right-aligned part is dropped; the marker, name and model stay. A truncated activity (measured after trimming) or label that would be narrower than 8 cells (`minActivity`, `minLabel`) is dropped whole instead, and only a width below the head cuts into it (`clip`). A width of 0 disables fitting.

Activity wording (`wording.go`): `waiting for model`, `thinking`, `responding`; for one running tool `Reading`, `Writing` or `Editing` plus the file's base name, `Running <command>`, `Delegating to <summary>` (the `agent` tool's summary, `<agent> (<model>): <label>`), and `<tool>: <summary>` for any other tool; `<N> tools` when several run at once, with one indented line per tool below. The reply line above the input uses the same wording.

The hint line (`hintLine`) sits directly above the list and only when the list is visible: `↓ agents` while focus is in the input and a subagent row exists, `↑/↓ select · enter view · esc back` while focus is in the list. Both are built from the key constants.

`activityLog` keeps at most 200 lines per subagent run (`activityLogMax`): finished tool lines and rendered text lines, plus the live partial line when shown. The detail view starts with a faint rule that embeds `agent · label` near its left end (`detailRule`, the agent name in a faint accent), followed by the last 12 lines (`detailMaxLines`), each fitted to the width and indented by `indent`. The row above already shows model, state and totals, so the detail has no header. Reasoning is never logged.

Scrollback: a subagent run prints one line when it finishes, `✓ agent · label · 9.5s · 75.9k tokens · 8 tools` (`1 tool` in the singular; `✗` and a red ` (error)` on failure; the label is left out when the run has none), faint with the agent name in the accent colour and indented per nesting level (`finishLine`).

## Styles and markdown

Colours come from the 16-colour palette only (`styles.go`): accent `BrightBlue`, code `Cyan`, warning `Yellow`, error `Red`, plus bold, faint and reverse. `literal` keeps tabs in styled text. There is no configuration.

`renderMarkdown(line, fence)` is line based and returns `(text, nextFence, show)`:
- A line that opens a fence (three or more backticks after optional spaces, no backtick in the rest) or closes it (at least as many backticks, only spaces after) is not shown. Lines inside a fence are cyan and verbatim.
- A line with one to six `#` and a space is a bold heading with inline processing.
- Inline: a backtick span is cyan and uninterpreted; `**text**` is bold when a closing `**` exists outside code spans and escapes and the content is not blank-padded. `__` is never a marker (a file name like `__init__.py` stays intact). A backslash keeps the next byte literal. Anything unpaired stays as written. Lists, tables, links, quotes and italics are not touched.

## Wrapping and spacing

The primary's committed lines are wrapped by `wrapRows` with `lipgloss.Wrap` to the terminal width minus the prefix (`● ` on the first row of a message, two spaces after). Width 0 (no size known yet) leaves text unwrapped. Lines inside a fenced block are never wrapped, so they copy cleanly. The live tail is wrapped the same way and cut to its last 6 rows (`tailMaxRows`), so outside fenced code blocks text does not move when committed. Inside a fenced block the tail is wrapped but the committed line is not, so such a line can change shape when it commits. Rules and lines follow the width (`fitWidth`); the input wraps itself.

Spacing (`commitLine`, `blockLine`): one blank line between agent text and tool lines in either order, none inside a run of tool lines. Blank lines in a message are held in `blanks` and printed only when text follows, so a message never starts or ends with one; a run of blanks outside a fence collapses to one, inside a fence they are kept.

## Context meter and turn summary

Meter (`contextMeter`): the primary's latest usage, prompt plus completion tokens, against the context window of its model: `ctx 25% 68.0k/272.0k`, or `ctx 68.0k` without a window, nothing before the first usage. Yellow from 70 percent, red from 90, the percentage shown is capped at 100. `compactCount` truncates to one decimal (`k`, `M`). The meter is restored on resume (`Options.Meter`) and reset by `/clear`; `run_started` updates its model, window and profile.

Summary (`turnSummary`): turn duration (`formatDuration`, truncated tenths under a minute, then `NmSSs`), the request count when above one (counted from `waiting` events), and prompt and completion totals over all runs when any usage arrived. It is faint and follows `cancelled` or the error line.
