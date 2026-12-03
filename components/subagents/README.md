# pi-subagents (Go port, partial)

A Go extension for PiG: delegate work to specialist agents defined in markdown files. It is a port of **pi-subagents** by Nico
Bailon (see [CREDITS.md](CREDITS.md)), made with the [extension porting Skill](../extension-port/README.md), and needs no Node.

## Use

Define an agent in `.pi/agents/<name>.md` (the project) or `~/.pi/agent/agents/<name>.md` (you), the original's format:

```markdown
---
name: helper
description: Helps with things
model: provider/model
tools: read, grep
---

You help.
```

The model sees two tools. `subagents_enable` makes the `subagent` tool available (it is not offered until then, as in the
original); then:

- `subagent {action: "list"}` lists the agents (`agentScope`: user, project or both; `capabilities: true` adds each one's tools, model
  and thinking), `{action: "get", agent: "helper"}` shows one;
- `subagent {agent: "helper", task: "..."}` runs one agent in a child `pig --print` process and returns its answer;
- `subagent {agent, task, async: true}` runs the child detached: the call returns `Async: <agent> [<id>]` at once and the
  run lives in the fleet views. `stop`, `interrupt`, `resume` and `steer` manage it (`resume` and `steer` continue the
  child's session; `steer` delivers your message into the running turn at its next safe point — or queues it as the next
  turn when no link reaches the child — without interrupting either). Completions and steer replies are delivered as the
  original's `subagent-notify` completion notifications that wake the session (siblings finishing together arrive as one
  grouped message) and render in the transcript as one compact `● …` line each (the port renders every notice; the
  original keeps a plain background success out of the transcript). The original defaults to async; the port keeps the foreground default. `bg_wait` is not ported;
- `subagent {agent, task, timeoutMs: 120000, output: "notes/report.md"}` takes the original's run options. `timeoutMs`
  (alias `maxRuntimeMs`, same value or one alone) is the run's deadline: the child is stopped at it with the original's
  `Subagent timed out after <n>ms.`, and a run without one gets the original's 30-minute single-agent default. `output`
  binds the answer to a file — the child is told the authoritative path in its task, a relative path lands under the
  session's `subagent-artifacts/outputs/<session id>/<run id>/` — a path outside the run's cwd is persisted by the
  runtime instead of written by the child (the permission system confines the child's writes to the workspace) —
  `false` turns the file off, and an agent's own `output` frontmatter
  (`get` shows it) is the default — and the result ends with the original's
  `Output saved to: <path> (<size>, <n> lines). Read this file if needed.` line; a file the child wrote itself is read
  back, not overwritten. `checkpointBeforeDeadlineMs` (async single runs) steers the child to checkpoint and stop that
  long before the deadline — the original's handoff message, with the deadline kill still applying. `context`
  (`fresh` | `fork`, the default `fresh`) runs the child with the task alone or on a branched copy of this session's
  transcript up to its current leaf, which the child continues (the original's fork, with its texts; an agent's
  `defaultContext: fork` prefers a branch and falls back to fresh when the session cannot make one).
  `outputMode: "file-only"` returns only the `Output saved to: ...` reference and leaves the answer in the file (the
  default `inline` keeps both); a failed child or a save error stays inline; a child that needs direction mid-run asks
  for it with `contact_supervisor {message}` (contact.go, declared only in a child): the question rides a second
  connection on the parent link's own socket, wakes this session with a `subagent-question` notification, and blocks
  for the answer — `reply {id, message}` delivers it (id: the run, or the child's session), and five minutes without
  one tells the child to continue with its best judgment;
- `/run-chain <chain> <task>` runs a `.chain.md` chain (`.pi/chains/` or `~/.pi/agent/chains/`): each step's answer flows into the
  next as `{previous}`, the request as `{task}`.

Thirteen agents ship with the package (the original's `scout`, `worker`, `reviewer`, ...). `PIG_SUBAGENT_PIG_BINARY` names the pig
to start for a child; otherwise the pig running this extension, then a `pig` beside this program, then `PATH`. A child gets the
task on stdin, discovers extensions as the original's background child does (a model provider and its login come from one), and
may itself delegate only to depth 2 (`PI_SUBAGENT_MAX_DEPTH`, as in the original); at most 4 children run at once, and a cancelled call (Escape) stops its child. An agent with
`systemPromptMode: replace` cannot run in a Piglet Binary child (a Binary keeps its own system prompt).

An agent chooses its child's extensions as in the original. `extensions: a, b` loads only those (an empty `extensions:` loads
none, not even a model provider), and `subagentOnlyExtensions: c` loads `c` in the child on top of the rest. Entries are what
`pig --extension` takes: a path (`./` and `../` are relative to the agent file), `builtin:<name>`, or an `npm:`/`git:`
source. For agents that set neither, `subagents.defaultExtensions` and `subagents.defaultSubagentOnlyExtensions` in
`settings.json` are the default: PiG's own files (`.pig/settings.json` in the cwd, `~/.pig/agent/settings.json`) and the
original's (`.pi/settings.json` at the project root, `~/.pi/agent/settings.json`) are all read, project over user and PiG's
over Pi's at each level:

```json
{ "subagents": { "defaultSubagentOnlyExtensions": ["/path/to/child-only-extension"] } }
```

A child's model and thinking level come, strongest first, from the call's `model`, `subagents.agentOverrides.<name>.model`
and `.thinking` (`false` clears the agent's own), the agent's frontmatter, then `subagents.defaultModel` and
`defaultThinking`, read from the same files, each from the first file that sets it. Without any of them the child runs on
the host's default model. Other `agentOverrides` fields, `defaultProvider` and `modelScope` are not read:

```json
{ "subagents": { "defaultModel": "provider/small-model", "agentOverrides": { "oracle": { "model": "provider/large-model", "thinking": "high" } } } }
```

```sh
pig install ./components/subagents
```

## Panes in Herdr Desktop (opt-in)

Set `herdrPanes` to show each child in a pane beside yours. It is read from the same settings files as the options above
(project over user, PiG's file over Pi's):

```json
{ "subagents": { "herdrPanes": true } }
```

It applies only when PiG runs in a Herdr Desktop terminal (`HC_TERMINAL_SOCKET` and `HC_TERMINAL_ID` are set), and never on
Windows. Each `subagent` child and `/run-chain` step then starts as an interactive `pig` in a herdr-core terminal labelled
with your Herdr space and tab, so Herdr Desktop shows it as a pane beside yours (split to the right, focus unchanged).
Without those labels the child runs with no pane and is listed under yours in Herdr's agents list. herdr-core is told not to
type notes about the child into your terminal.

The tool waits until the child's first turn ends, returns the same text the hidden child would (its last assistant message,
read from its session file), then ends the child and closes its pane. Escape ends it too. A child that stops on a dialog
(`blocked`) waits for you, with one notification per block. A child that cannot start its turn waits for you in its pane, and
Escape in the parent cancels it.

The child's session file goes in your session's directory, so you can resume it with `pig --session <file>`. When your session
has no file, it goes in a temporary directory that is removed afterwards.

The child's environment (yours, as for the hidden child) is passed through herdr-core, which keeps it in its terminal record, so
secrets in your environment reach herdr-core. In a pane the task is an argument of the child's command line, visible in process
listings, not stdin. A parent PiG that is killed outright can leave pane children running until its own Herdr terminal ends.

The child runs hidden, as without the setting, with a warning, when herdr-core cannot be reached or your terminal is unknown,
and when the task is over 100 KiB (it travels as an argument).

Checked with PiG 0.5.3, herdr-core 0.1.16 and 0.1.17, and the Herdr app 0.1.11.

## Panes in Rex (opt-in)

Set `rexPanes` to show each child in a pane beside yours in [Rex](https://www.superlogical.com/rex). It is read like `herdrPanes`:

```json
{ "subagents": { "rexPanes": true } }
```

It applies only when PiG runs in a Rex terminal (`REX_SESSION` and `REX_BLOCK` are set), and never on Windows. In a Herdr
Desktop terminal with `herdrPanes` on, Herdr's panes win. Each `subagent` child and `/run-chain` step then starts as an
interactive `pig` in a split to the right of your pane (`rex split`, focus unchanged), labelled with the agent's name. PiG
drives Rex through its CLI: the `rex` in `REX_BIN_DIR`, else the one on `PATH`.

The tool waits until the child's first turn ends, returns the same text the hidden child would (its last assistant message,
read from its session file), then ends the child and closes its pane. Escape ends it too. Rex counts no turns, so the turn has
ended when the child reports `done` or `error` (OSC 7501), or `idle` after it was seen working. A child that stops on a dialog
(`blocked`) waits for you, with one notification per block. The session file goes where it does for a Herdr pane.

The child's environment is yours, as for the hidden child, without the `REX_` variables of your pane (Rex sets the child's
own). It travels in a file only you can read, which the child's shell (`/bin/sh`) reads and removes before it starts `pig`, so
it is neither on a command line nor read by a login shell. The task is an argument of the child's command line, visible in
process listings. A parent PiG that is killed outright leaves the child's pane open.

The child runs hidden, as without the setting, with a warning, when Rex cannot be reached or your pane is unknown to it, and
when the task is over 100 KiB.

Checked with PiG 0.7.0 and Rex 0.1.0-preview.21 on macOS.

## The fleet inspector and the async agents view

The original's two observability surfaces are ported over the runs this port makes (a `subagent` child, a `/run-chain` step),
in the original's rows and text:

- the **async agents view** is the `subagent-async` widget under the editor, live while children run: one child is an
  `async subagent <agent> · background` block with its `Step 1/1` row, its task and its activity (`⎿`), several children sit
  under the `● Async agents · background` header, and a finished child collapses to `✓ <agent> · complete · <elapsed>`;
- the **fleet inspector** is `/subagents-fleet` (and `subagent({ action: "status", view: "fleet" })`): the original's
  inspector overlay (a centred 95% frame with the roster, the detail pane and the key footer, driven by the original's
  keys: `↑/k` `↓/j` select, `K`/`J` scroll, `r` refresh, `Esc` close, `D` stops the selected run, `s` composes a steer
  message (Enter sends, Esc cancels); `p` and `x` show the port's refusal text where the original runs Prompt
  Audit and tool details, and `Enter` opens the child's session in a new Windows Terminal tab when pig runs inside
  one — a read-only snapshot copy through the original's inspector dispatcher (inspectors.go) — with the
  dispatcher's original no-plugin message otherwise) and, without a UI, the
  original's text: `Subagent fleet: N tracked`, `Foreground runs:`, `Recent runs:` with the session paths the port keeps
  (a port addition: the port runs children in the foreground), and the `Commands:` block.

`subagent({ action: "status" })` lists the active runs; `{ action: "status", id }` shows one run's block and, with
`view: "transcript"` (`index` picks the step of a chain), the child's live transcript while it runs (its session entries
as the original's live view) and its result transcript tail once it settles. The inspector's Prompt Audit is not
ported (Enter's Windows Terminal tab is the port's Inspect — see above); the detail pane shows the child's live
transcript and the progress rows the port can fill
(current tool, turns, tools, tokens); rows it cannot fill are omitted.

A session's fleet survives the process: every run-state transition is written to `<session dir>/<session id>.subagents.json`
and the session's last snapshot at shutdown records a run that had not finished as `paused`. Resuming the session
(`pig -r`, `/resume`, `/reload`) re-attaches those runs with the ids the transcript names them by — the widget and the
inspector show them again, `status` and `transcript` read them, and `resume` continues a paused run's child session.
A restored run is not live: `stop`, `interrupt` and `steer` refuse it, and its child's environment is never written —
the restore rebuilds it.

## What is ported

Frontmatter parsing, agent and chain definitions (discovery in the project, the user's directories and the builtin set,
precedence project over user over builtin, packages, aliases, name resolution), markdown chain files (parse and write), the
`subagent` tool's `list`, `get` and `status`, the `subagents_enable` loader, running one agent or a chain through a child
process (a Go addition: the original runs children through its own executor and scripted workflows), and the runs'
control: `async: true` detached runs and the `stop`, `interrupt`, `resume` and `steer` actions. `includeProgress` carries
the run's full progress record (the original's AgentProgress) in the result.

**Not ported, and refused:** parallel runs, scripted workflows (`workflow`, `workflowScript`,
`workflowScriptPath`) and the legacy `tasks`/`chain` inputs, council mode, worktree isolation, the fleet inspector's
Prompt Audit and tool details, the supervisor channel, the watchdog, missions, profiles,
`agentOverrides` other than `model` and `thinking`, `.chain.json` chains, `bg_wait`, the management actions other than
`list`, `get`, `status`, `stop`, `interrupt`, `resume`, `steer`, `reply` and the four `inspector.*` actions. The tool honors `agent`, `task`, `agentScope`, `cwd`, `model`,
`timeoutMs`, `maxRuntimeMs`, `checkpointBeforeDeadlineMs` and `output` (the run's deadline, its pre-deadline checkpoint
steer and its output file),
`async` (true detaches the child), for `list` and `get`, `action`, `agent` and `agentScope` (and `capabilities` for `list`),
for `status`, `id`, `view`, `index` and `lines`, for `stop` and `interrupt`, `id`, for `steer`, `id` and `message`, for
`reply`, `id` and `message` (a supervisor's answer to a parked child question), for the four `inspector.*` actions
(`open`, `command`, `status`, `close`) `id` (or `runId`), `index`, `dir` and `focus` — the original's inspector
dispatcher (inspectors.go: `command` prints the standalone `pig --session <file>` command, `open` goes to the first
available plugin — the port's built-in one is the Windows Terminal tab — and `status`/`close` answer from the plugin
that owns the run), and
for `resume`, `id`, `message` (or `task`), `timeoutMs`, `maxRuntimeMs` and `checkpointBeforeDeadlineMs` — the revived
run's deadline and checkpoint steer, with no default deadline when none is given, as the original's resume applies
none; `model` on a resume is answered with the original's own error (it reuses the persisted child model). Any other
parameter or action, and the tools `bg_wait` and `subagent_supervisor` (declared so the model sees the original's tools), is refused
with one message and nothing runs:

> @pi-in-go/pigpen-subagents (Go port) does not support the `acceptance` option yet. Install the original extension, npm:pi-subagents@0.73.1, which runs unchanged in PiG.

The original's slash commands other than the port's own `/run-chain` and the fleet inspector's `/subagents-fleet` (`/run`,
`/subagents`, `/subagents-stop`, `/prompt-workflow`, ...) are not registered, and neither are its skills and prompt
templates. See [port/PORT.md](port/PORT.md).
