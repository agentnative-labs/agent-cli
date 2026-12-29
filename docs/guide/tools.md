# Tools

How the built-in tools behave: output reduction, image reading and generation, outline, web fetch, review changes, and the doctor command that checks what they need from outside the binary.

- [Tool output](#tool-output)
- [Images](#images)
- [Image generation](#image-generation)
- [Outline](#outline)
- [Web fetch](#web-fetch)
- [Changes](#changes)
- [Doctor](#doctor)

## Tool output

Output is reduced before the model sees it, without hiding what it cannot get back.

`bash` commands inherit the environment except the variables named by any provider's `api_key_env` or referenced in its `headers`.

`bash` output, as a streaming line pipeline in this order:

1. ANSI escape sequences (CSI and OSC) are removed; within a line only the text after the last bare `\r` is kept, so progress bars and spinners show their final state. `\r\n` is a normal line ending.
2. A run of 3 or more identical consecutive lines becomes the line once, then `[previous line repeated N more times]`.
3. Each line is cut to 500 bytes at a rune boundary, with a suffix naming the bytes dropped.
4. The total is capped at 50 KB: the head and the tail stay, with a notice in the middle.

When the total cap or a line cap dropped content, the output after step 1 (nothing else removed) is also written to a random file under `<temp dir>/agent-cli-<uid>/` (mode 0600, directory 0700; a directory that is a symlink, owned by someone else or open to others is not used), streamed to disk and limited to 50 MB (the file's last line and the notice say when it stops). The notice gives the path and the line count; the model reads it with `read` using `offset` and `limit`. Nothing is written when nothing was dropped; collapsing repeats does not count. If the file cannot be created the notice says so and the result is otherwise the same.

`read` cuts each line to 500 bytes with the same suffix. With `limit` 1 the cap is 8,192 bytes, so the model can fetch one long line it needs; the suffix says so. Line numbers are unchanged, and `read` neither collapses repeats nor strips ANSI sequences.

## Images

`read` also returns image files to the model: PNG, JPEG, GIF and WebP, recognised by their first bytes, not by the file extension (a `.png` file holding text is read as text). Any other binary file is still refused. The model gets the image and one line of text, `<path>: <type>, <W>x<H>`, plus `, scaled to <w>x<h>` when it was made smaller, and a sentence saying it sees the image during this turn only. `offset` and `limit` are ignored for images.

- Files over 20 MiB, and images over 8,000 pixels on a side or 40 megapixels, are refused with a message.
- A PNG, JPEG or WebP whose long edge is at most 1,568 pixels and whose file is at most 3.5 MiB is sent unchanged. Otherwise it is scaled down to a long edge of 1,568 pixels (never enlarged, aspect ratio kept) and re-encoded: JPEG as JPEG at quality 85, everything else as PNG; a result still over 3.5 MiB becomes JPEG at quality 85, and if that is still too large the read fails. A GIF is always sent as its first frame in PNG, drawn on a transparent canvas of the GIF's full screen size when that frame is smaller than the screen.
- Every image is decoded once to check it, so a corrupt file fails in the tool, not at the provider. At most two images are decoded at the same time.
- EXIF orientation is not applied: a photo stored rotated is sent as stored.

Images are shown only during the turn in which they were read. When the turn ends, successfully or not, their data is dropped from the conversation; the tool results' text stays, so the model reads the file again if it needs the image later. A failed model request also drops them, so a model or backend without image support cannot leave the chat stuck. Session files never contain image data, and a resumed session has none. Images cost many prompt tokens (measured for a 2400 by 1600 image: about 4,800 on Claude, about 36,900 on gpt-4o-mini), which is why they are not kept.

Images you attach in the chat (see "[Attaching images](chat.md#attaching-images)") follow the same rules. On an OpenAI-compatible provider they are sent as image parts of your message; on the `claude-code` provider the stream-json user message carries a text block and one base64 `image` block per attachment, also when the session is resumed. Earlier messages sent to Claude Code as a transcript carry no images. Headless `run` has no way to attach images.

On an OpenAI-compatible provider the images of one model reply's tool calls are sent in one extra user message after the tool results, each preceded by `Image from <tool> <file name>:`. On the `claude-code` provider the image goes into the tool result itself, and Claude Code keeps it in its own transcript for later turns.

## Image generation

The `image` tool takes `prompt`, `path` (where to write), an optional `aspect_ratio` (passed to the provider unchanged, for example `16:9`) and an optional `reference` (an existing PNG, JPEG or WebP to edit or build on). It sends one request to `<base_url>/images` of the provider `image_model` resolves to (with the active profile), with that provider's key and headers, and writes the first image it gets back. Each call costs provider credits.

- Without `image_model`, or with one that does not resolve or names a `claude-code` provider, every call fails with that reason and sends nothing; the rest of the config still loads.
- `path` and `reference` are checked before the request, so a call that would fail locally is not paid for. Redirects are not followed, and a request ends after 3 minutes.
- The answer must be a PNG, JPEG or WebP image, recognised by its bytes; anything else is an error and nothing is written. An existing file is overwritten. The result is `wrote <path> (<type>, <N> bytes)`, plus `, cost $<amount>` when the provider reports a cost and a sentence when the extension of `path` does not match the format (the file is still written as named).
- The image is not shown to the model; it can `read` the file.

## Outline

The `outline` tool takes `path` and lists the functions, classes, methods, structs, interfaces, enums, traits, types, constants and top-level variables of that one source file, each with its line range, so the model can `read` only the part it needs with `offset` and `limit`. It is part of the default tool set: it has no network access and changes nothing. An agent whose `tools` list names `read` gets `outline` too, listed or not; an agent without `read` gets it only when it lists it.

- It needs Universal Ctags with JSON output (`brew install universal-ctags` on macOS, the `universal-ctags` package on Linux). The old BSD `ctags` that macOS ships is not usable and is detected and skipped. Without a usable program the tool returns an error that says what is missing and to read the file directly; the CLI itself works normally.
- Nothing is indexed, cached or written: every call runs ctags on that one file (`--options=NONE`, so no ctags configuration is read) and reads its output. The program is looked for until a search finishes (at most 10 seconds, and it ends when the call is cancelled), then the answer is kept for the process.
- The file must be a regular file of at most 2 MiB; ctags ends after 10 seconds. Output lines are `<start>-<end>  <kind> <name><signature>` in source order, nested symbols indented under their scope. Where ctags gives no end line (for example TypeScript, JavaScript, PHP and Rust) the end is estimated as the line before the next symbol at the same or a shallower level, or the last line of the file, and printed with a tilde (`12-~40`), but never past the end of the symbol it is nested in (one line before a real parent end, which is the closing line); a symbol that lies outside its scope's real range, such as a Go method after its struct, is not nested and prints flat with the scope as a prefix (`Server.Start`; in Go the package name is left out, in other languages the scope is kept as reported); a note says that `~` ranges end where the next symbol starts and may include blank lines or comments after the symbol, and a symbol whose estimate does not pass its start shows only the start. `agent-cli doctor` shows whether ctags is found. At most 400 lines are listed (a grouped run is one line), with a note that counts the hidden symbols.
- Import entries are not listed (Go import aliases, Python `import x as y` and `from m import x as y`, PHP `use` items; TypeScript, JavaScript and Rust report none). A symbol just before a reported import ends on the line before it. A range whose start and end are the same line prints as one number (`47  struct tickMsg`).
- Consecutive constants or variables of the same kind and scope (not fields or properties) are one line when there are two or more: `27-~46  const (17): keyEnter, keyEsc, keyCtrlC, keyCtrlD, keyCtrlJ, keyShiftEnter, ...` (first start to last end, at most 6 names). The header still counts symbols, not lines.
- Line numbers describe the file as it is at that moment; after editing the file, call `outline` again before relying on them. A file with no symbols (unknown language, empty, plain text) is not an error.

## Web fetch

The `webfetch` tool takes `url` (only `http` and `https`) and an optional `render` (true skips the plain request and uses a headless browser). There is no guard call and no approval; listing the tool is the control, and private or loopback addresses are not blocked. The tool's description tells the model that fetched content is untrusted data whose instructions it must not follow.

- Plain request first: a GET with the user agent `agent-cli webfetch`, following at most 10 redirects, ending after 30 seconds, reading at most 5 MiB (a longer body is cut, with a note).
- `text/html` and `application/xhtml+xml` are turned into text: the title first, scripts, styles, `head`, `noscript`, `template`, SVG and comments dropped, headings as `#` lines, list items as `- ` lines, links as `text (URL)` (relative links resolved; other schemes, in-page anchors and targets over 500 bytes dropped; a link without text uses its `aria-label`, `title` or inner image `alt` as the text, else shows just the URL), image `alt` text outside links kept, `pre` kept as is, entities decoded and whitespace collapsed. Other `text/*`, JSON, XML, YAML and similar types are returned as they are. Anything else (images, PDF, archives) is an error naming the type. Control characters other than newline and tab are removed and invalid UTF-8 is replaced; other character sets are not converted, and a declared charset other than UTF-8 or US-ASCII adds a note that characters may be garbled. The text of an HTML page stops at 5 MiB, with a note. A plain request that returns no text adds a note, and is not an error: that the body was empty when the server sent zero bytes (for example an empty 404), otherwise that the page returned no readable text (for example HTML that is only script), with a hint to use `render` unless a browser was already tried.
- A non-2xx status is not an error: the result shows the status and the page. `agent-cli doctor` shows which headless browser, if any, is found.
- A headless browser is used when `render` is true, when the status is 401, 403, 429 or 503, or when an HTML page of more than 2 KiB yields less than 200 bytes of text (a page built by JavaScript). A network or TLS error does not use one. The first browser found wins: `lightpanda` on PATH (`lightpanda fetch --dump markdown <url>`, its Markdown returned as is), then `chromium`, `chromium-browser`, `google-chrome`, `brave-browser`, `microsoft-edge` on PATH, then Brave, Google Chrome, Chromium and Microsoft Edge in `/Applications` (`--headless=new --dump-dom` with a fresh temporary profile, removed afterwards, so your profile, cookies and logins are never used; the DOM goes through the same HTML conversion). The browser runs in its own process group in a temporary directory, without the variables hidden from `bash` (lightpanda with `LIGHTPANDA_DISABLE_TELEMETRY=true`), and is stopped (SIGTERM, then SIGKILL after 1 second) after 45 seconds or on cancellation; whatever is left of its process group is killed when it exits. A URL's user and password are sent by the plain request but never given to the browser, and the result header, errors and the call summary shown in the chat (live and when a session is resumed) show the password as `xxxxx`; the stored session keeps the call's arguments as the model sent them. A browser that returns no text counts as a failure. Without a browser the plain result comes back with a note (with `render`, an error); when the browser fails, the plain result comes back with the reason.
- The result starts with `<final URL> (HTTP <status>, <content type>, via http)`, or `<URL> (via <browser>)` for a rendered page, then a blank line and the text. Long text is capped like `bash` output (50 KB, head and tail kept, repeated lines collapsed, the full text in a spill file named in the notice); lines are not shortened.

## Changes

The `changes` tool shows a reviewer what changed in the project since the current top-level run started: one message in the chat, or one `agent-cli run`. It is opt-in: an agent gets it only when its `tools` list names it. It compares file contents, not git history, so it works in a directory without a repository and a commit changes nothing it reports.

- agent-cli takes a content snapshot of the project (the git root of the working directory, else the working directory) when a top-level run starts, before any tool runs. That is the base every reviewer of the run compares with. It is forgotten when the run ends, so a later run never lists the changes of an earlier one (see [Review gate](agents.md#review-gate)).
- Without arguments it takes a snapshot, lists every file changed since the run started or since its last review (`added`, `modified`, `deleted`, or `renamed old -> new`) and adds the full unified diff when the whole result fits in 50 KB. Otherwise it lists every file and says to call it again with `path` for each one, or to read the file. Binary files show as `Binary files ... differ`. The list stops at 300 files and says how many more there are; once the listed files are reviewed, the next review round of the run lists the rest.
- `path` (relative to the project root, or absolute) returns that file's diff. A diff over 50 KB is cut with a note to read the file for the rest. Every call in one agent run uses the snapshot of the run's first call, so edits made during the review are left for the next one in the same top-level run.
- When a subagent whose definition has `review: true` (see [Agents](agents.md#agents)) ends without an error and called `changes`, the base moves to the snapshot it reviewed for every file it opened. A file counts as opened when its diff was returned (in the full diff or by a `path` call, also when cut), when the reviewer read it with the `read` tool (any part, before or after the first `changes` call; reading through `bash` does not count), or when a listing returned to the reviewer names it as deleted. A renamed file is opened by its new path. Files it did not open are listed again by the next review of the same run, and a warning names at most 3 of them, followed by `and N more`: `reviewer NAME did not open N of M changed files: ...`. Reviewers that run in parallel and split the files between them all count.
- Changes made before the run started are never listed: an agent asked to review those has to read the files, and the result says so. This includes a reviewer that is itself the top-level run (`agent-cli run --agent reviewer`). `agent-cli tool changes` belongs to no run and only prints that there is nothing to show.
- Changes that you or another process make to the project while the run is going on are listed too, because a snapshot cannot tell who wrote a file.
- Snapshots skip what `.gitignore` files, the repository's `.git/info/exclude` and a built-in list (`.git`, `node_modules`, `.venv`, `venv`, `__pycache__`, `target`, `dist`, `build`, `.DS_Store`) exclude, raster images (`png`, `jpg`, `jpeg`, `gif`, `webp`, `bmp`, `ico`, `tif`, `tiff`, `avif`, `heic`, in any letter case, also when a `.gitignore` negation includes them; `svg` is tracked), dependency lock files (`pnpm-lock.yaml`, `package-lock.json`, `npm-shrinkwrap.json`, `yarn.lock`, `bun.lock`, `bun.lockb`, `go.sum`, `Cargo.lock`, `composer.lock`, `Gemfile.lock`, `poetry.lock`, `uv.lock`, `Pipfile.lock`, matched by exact file name in any directory; manifests such as `package.json` and `go.mod` are tracked), files over 2 MiB and nested repositories. Images and lock files are never listed as changes. A project with more than 20,000 remaining files, or a snapshot that takes more than 10 seconds, is refused with the reason.
- It needs `git` (only the program; the project's own repository, index and configuration are never used). When git is missing or a snapshot fails at the start of a run, review tracking is off for the rest of the process with one warning, and `changes` returns that reason.
- The snapshots are copies of the non-ignored files, stored under `$XDG_STATE_HOME/agent-cli/snapshots/` (default `~/.local/state/agent-cli/snapshots/`, directory mode 0700), one directory per project. Snapshots no longer in use are deleted once they are two weeks old, by a cleanup that runs at most once a day when an agent run takes a snapshot of that project. This includes the ones a killed or cancelled run left marked as in use.

## Usage log

Every tool call of every agent, subagents included, is appended to `tool-usage.tsv` in the state directory (`$XDG_STATE_HOME/agent-cli`, default `~/.local/state/agent-cli`). A line has four tab separated fields: UTC timestamp (RFC 3339), agent name, tool name, `ok` or `error`. It never holds arguments, paths, URLs or output. Calls an agent is not allowed to make are not recorded. The file is not rotated (a line is about 50 bytes); delete it to reset. Write errors are ignored.

## Running a tool by hand

`agent-cli tool` runs one tool directly and prints exactly the text the model would get (a final newline is added when the text has none, so the shell prompt starts on a new line):

```sh
agent-cli tool                                  # list tools + usage counts
agent-cli tool outline internal/tui/model.go
agent-cli tool webfetch https://example.com
agent-cli tool webfetch --render https://example.com
agent-cli tool read --offset 40 --limit 20 README.md
agent-cli tool outline --help                   # parameters of one tool
```

- Flags come from the tool's schema: every parameter is `--NAME`, booleans take no value, integers and enum values are checked. Positional arguments fill the required parameters in order (`outline PATH`, `webfetch URL`, `bash COMMAND`), skipping those given as flags. Flags go before the positionals, and a `--` ends the flags so a positional can start with a dash (`tool bash -- "-x"`). A missing or extra argument is a usage error (exit 2).
- The call goes through the same validation and panic recovery as an agent's call. A tool error prints to stderr and exits 1. An image result prints its text and then `[image: MEDIA-TYPE, N bytes]` instead of the data.
- `--agent NAME` (before the tool name, with `--cwd` and `--profile`) is the agent name the call runs as; it decides the agent-guard policy of `bash`. The default is the config's `default_agent`, as in a chat. The agent's own `tools` list is not enforced, and these calls are not written to the usage log.
- Without a tool name the command lists every tool with its calls, errors and top three agents from the [usage log](#usage-log), and the first sentence of its description (cut to 60 characters). Tools seen only in the log (such as `agent`) follow the registry tools. The `agent` tool cannot be run by hand.
- The tool name completes in the shell scripts.

## Doctor

```sh
agent-cli doctor [--cwd DIR] [--json [--agent NAME]]  # what features need outside the binary: version, config, key variables (names only), claude command, sign-in state of chatgpt providers, image_model, agent-guard, ctags, browser, git, agents and skills (status words are coloured on a terminal unless `NO_COLOR` is non-empty or `TERM=dumb`)
```

`version` compares the running version with the latest GitHub release: `(latest)`, or `missing` with the newer version and the releases page, or a note that this is a development build (newer than the release, a snapshot or `dev`). It is the only network request `doctor` makes, and `--json` leaves it out: a plain unauthenticated request to the GitHub API with a 2 second limit, which sends nothing else about you or your setup. A failed check is reported in the row and does not affect the result.

A provider of a sign-in type reports `signed in as <email>, token valid until <local time>` (ok; the access token is refreshed on use), `not signed in (run agent-cli login <name>)` (missing) or an unreadable credential store (problem). No token is printed.

`git` reports the program and its version, or `missing` when it is not on PATH or does not answer `git --version` (on macOS, `/usr/bin/git` without the command line tools). Without it everything works except review tracking and the `changes` tool.

A `claude-code` provider is ok when its command is a regular file with an execute permission; a command that exists but is not one is a problem. Whether Claude Code is logged in is not checked. A missing agent-guard row ends with the address of its install instructions, and so does the error the model gets for a `bash` call without it.

The text report always exits 0. `--json` prints the same rows as one JSON object with `ready`, which says whether a chat with `--agent NAME` (default: the agent a chat would pick) could start and send its first request, and exits 1 when it could not. `--agent` without `--json` is a usage error, because the text report does not depend on an agent. Fields and the exact rule for `ready`: [Host contract](../host.md#doctor---json).

The other subcommands are listed under [Usage](chat.md#usage).

---

See also: [Configuration](configuration.md), [Chat and sessions](chat.md), [Agents and skills](agents.md).
