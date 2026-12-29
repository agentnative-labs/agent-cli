# Agents and skills

How to define agents and subagents, how AGENTS.md instructions reach the system prompt, and how skills are discovered and used.

- [Agents](#agents)
- [Subagents](#subagents)
- [Instructions](#instructions)
- [Skills](#skills)

## Agents

Agent definitions are Markdown files in `~/.agents/agents/` (user) and `<cwd>/.agents/agents/` (project). A new install has only the built-in `default` agent; for a working set of agents, instructions and skills to copy from, see [agentnative-labs/agents](https://github.com/agentnative-labs/agents). The frontmatter configures the agent; the body is its system prompt.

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
review: true                   # optional; user level only, marks a reviewer, whose review counts for the review gate
---
You review code changes. Report findings ordered by severity.
```

- Tool names are case-insensitive. `agent` lets the agent call any other agent with a description; `agent(a, b)` only those. Inside the list, `project:*` stands for every project-level agent that has a description, for example `agent(explorer, project:*)`; it is expanded on every run, never adds user-level or embedded agents, skips the caller itself and duplicates, and `agent(project:*)` alone is valid. Any other entry containing a colon is an unknown agent name (dropped with a warning). `project:*` is an explicit opt-in on the calling agent. Project agent files come from the repository you work on and run with the tools their own file grants; which shell commands they may run is defined in agent-guard per project. A project agent can call only other project agents, never your user-level agents (bare `agent` in a project agent means every other project agent with a description; other names are dropped with a warning), and a project agent file can also set `instructions: false` and `catalog: false` for itself. Each agent's description in the `agent` tool is cut to 200 display cells. `tools:` with no value is the same as omitting the key (every tool except `image`). `tools: []` (or an empty string) gives an agent no tools at all: no tool definitions are sent, it cannot call subagents and it gets no skills catalog. `instructions: false` leaves `~/.agents/AGENTS.md` and the project `AGENTS.md` files out of the system prompt (body, preloaded skills, environment block and catalog stay; `agents` shows `instructions: off`); a non-boolean value skips the file with a warning. An unknown tool name skips the file. Other keys (such as `color`) are ignored.
- `outline` comes with `read`: every agent that has `read` also has `outline`, whether or not its `tools` list names it. Without `read` it is not implied.
- `image` is never part of the default: an agent gets it only when its `tools` list names it, because every call costs provider credits. The same holds for `webfetch`, because it gives the agent network access, and for `changes`, which belongs to reviewers.
- `review: true` marks a reviewer: when it runs as a subagent, ends without an error and called the [`changes` tool](tools.md#changes), every changed file it opened, by its diff or with `read`, counts as reviewed for the rest of the top-level run. Files it did not open are reported in a warning (at most 3 by name, then `and N more`) and are listed again in the next review of that run. Only user-level files (and embedded agents) can set it; in a project-level file it is ignored with a warning naming the file, so a cloned repository cannot declare its own agent the reviewer. A value other than true or false skips the file with a warning.
- On a name collision the user definition wins and a warning is recorded. File tools are not guarded, so a cloned repository must not be able to replace the owner's agents. A project file named `default` cannot replace the embedded `default` agent; a user file can.
- A bad model reference is a warning at load; using that agent is an error.
- `agent-cli agents` lists the loaded agents, skills and warnings. `agent-cli agents --json` prints only the agents, as a JSON array with name, description, model, resolved model, source and error, and the warnings on stderr; see [Host contract](../host.md#agents---json).
- The primary agent's model is, in order: the chat override (`--model`, or `/model REF` in the chat), the agent's `model`, then `default_model`. Subagents ignore the override: they use their own `model`, or the per-call `model` of the `agent` tool.
- A file whose frontmatter is not valid YAML (typically an unquoted colon in `description`) is skipped with a warning naming the YAML error; quote such values.

## Subagents

The `agent` tool takes `agent`, `prompt`, an optional `model` (one of the aliases under `models`, for this call only) and an optional `description`, a three to five word label for the task that the chat shows in its agent list (without it the first line of the prompt is the label; either way it is cut to 40 display cells, control characters removed, and the `agent` tool's one-line summary is `agent (model): label`). The `description` is offered on every provider, including the Claude Code bridge. The subagent runs in process with a fresh conversation, its own prompt, model, effort and tools, and the same working directory. Its final text is the tool result; a failure becomes an error result and the caller continues. Several `agent` calls in one reply run in parallel. Chains are limited to 3 runs deep. Events from subagents carry `parent_run_id`, and the guard receives the subagent's name for its shell commands.

## Review gate

In the chat, code does not end a turn unreviewed. The gate is active when the primary agent can call at least one review agent through the `agent` tool (an agent with `review: true` in its callable list) and review tracking works; headless `run`, subagents and agents without a callable reviewer are never gated. It takes a snapshot when the turn starts and another when the agent would end it. Raster images and dependency lock files are [not tracked](tools.md#changes), so a turn that only changes those is not gated. When files changed during the turn, the agent is asked through the queued message path to run a review agent on the listed files, and the turn continues. The gate guarantees one review per changed turn; once a reviewer run finished without error and read the changes it stays silent (a failed run, or one that never called `changes`, still counts against the cap but not as a review), and whether a later correction is reviewed again is the agent's call. At most `limits.max_reviews` (default 3) reviewer runs start per user message; further calls to a review agent are refused with an error. When the agent ends without having run a reviewer, the turn ends with a warning and the user reviews the files by hand (see [Review gate](chat.md#review-gate)).

The reviewer sees what changed since the top-level run started, that is since your message in the chat or since the start of a headless `run`:

- Changes made before that (your edits, a formatter, `git pull`, a branch switch, the work of earlier runs) are never shown to a reviewer.
- Nothing carries over. When a run ends without a review, also because it was cancelled, failed or was killed, a later run's reviewer is not offered its changes.
- Changes you or another process make to the project while the run is going on are listed, because a snapshot cannot tell who wrote a file.
- A review agent started as its own top-level run (`agent-cli run --agent reviewer`, or a chat whose primary agent is the reviewer) gets nothing from `changes`, and neither does a reviewer called for a later message such as "review that". Name the files or the commit range in the prompt, so the agent reads them directly.

To set it up, give a user-level agent `review: true` and `changes` in its `tools`, and list it in the primary agent's `agent(...)` entry:

```markdown
---
description: Reviews the changes of the current run.
tools: [read, changes]
review: true
---
Call changes first, then open every listed file: call changes with path, or read it.
```

## Instructions

The system prompt is assembled in this order: agent body, preloaded skills, an environment block (cwd, date, platform), `~/.agents/AGENTS.md`, the project `AGENTS.md` files, then the skills catalog. An agent with `instructions: false` gets neither instruction level.

The project files are every `AGENTS.md` on the path from the git root down to cwd, root first, each labelled with its path. The git root is the nearest ancestor of cwd (cwd included) that contains a `.git` entry, a directory or a file (worktrees). Without a git root only `<cwd>/AGENTS.md` is read, and nothing above the git root ever is. The files are read at the start of every agent run, so edits and new files apply from the next run.

## Skills

Skills follow the agentskills.io layout: `~/.agents/skills/<name>/SKILL.md` and `<cwd>/.agents/skills/<name>/SKILL.md`, with `name` and `description` in the frontmatter. Collisions follow the agent rule. Agents with the `read` tool get a catalog and read a skill's SKILL.md before a matching task. The catalog lists skills grouped by the directory they were found in (user level first; a group with no visible skill is omitted), so the absolute path is not repeated per line:

```
Skills: before a task that matches a skill's description, read its SKILL.md with the read tool. Other files in a skill's directory are relative to it.
In /Users/x/.agents/skills (read <name>/SKILL.md):
- code-review: Use when reviewing a diff, branch, pull request, or changed files.
In /work/project/.agents/skills (read <name>/SKILL.md):
- shown-name (directory actual-dir): a skill whose frontmatter name differs from its directory
```

A skill whose `name` differs from its directory is shown with the directory to read. Skills with `disable-model-invocation: true` stay out of the catalog but can still be preloaded, and a skill an agent preloads through `skills:` is left out of that agent's catalog (no visible skill left means no catalog block). `catalog: false` in an agent file removes the catalog for that agent; preloaded skills still apply, and `agents` shows `catalog: off`.

To send a skill's instructions with a chat message, see `/skill:NAME` in [Chat and sessions](chat.md#slash-commands).

---

See also: [Configuration](configuration.md), [Chat and sessions](chat.md), [Tools](tools.md).
