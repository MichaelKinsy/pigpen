# Port record: pi-subagents (partial: definitions, discovery, list, get and status, single-agent and chain runs)

| Input | Identity |
|---|---|
| Original | `pi-subagents` 0.73.1 by Nico Bailon, https://github.com/nicobailon/pi-subagents, commit `8a403efba6975988cc0488ec8bb941db5ef1a19e`, MIT (its LICENSE file) |
| Oracle | Pi 1.0.0, Node 24.19.0; the original, unmodified except one image (`port/oracle/UPSTREAM.md`; the shim's `dist/` and `node_modules/` under `test/fixtures` are committed with `git add -f`, past this repository's ignore rules); its own suite: 3442 tests, 3428 pass, 13 skipped, 1 fails (`profiles helpers`, the same in a pristine clone) |
| Target | PiG 0.4.0+1.0.0, go1.27.1 |
| Original's tests | 3317 titles in 267 files (102,676 lines of source). Slice: 41 exact twins in 5 files; the other 264 files (and the untwinned part of two of them) are deferred by name in `port/slices.json` |
| Kind | 1: an extension, no CLI built-in, no provider |

## Scope: what is and is not ported

The original is a runtime for delegation: an executor of 7,900 lines, a background runner of 5,100, scripted workflows that run
a JavaScript workflow script, council mode, worktree isolation, fleet and status views, a watchdog, missions, an intercom
and supervisor channel, profiles and settings overrides. Its package manifest also ships skills and prompt templates. This port
takes what can be checked against the original by running it, and one execution path that PiG can do without Node.

**Ported (checked against the original)**

- the frontmatter parser (block scalars, quoted values, lists) and the markdown chain format (`.chain.md`: parse and write, tool
  budgets, outputs, reads, skills, packages);
- agent definitions: discovery in the project (`.agents` and `.pi/agents` of the project root, `.pi/chains`), the user's
  directories (`~/.agents`, `<agent dir>/agents`, `<agent dir>/chains`, `PI_SUBAGENT_EXTRA_AGENT_DIRS`) and the builtin set (the
  original's thirteen agent files, embedded byte for byte), precedence project over user over builtin, the project-root rule
  (the nearest `.pi` or `.agents`, never the home directory; `projectRootResolution` from `.pi/settings.json`), packages in
  frontmatter, aliases, name resolution, diagnostics for a malformed file;
- the tool the model sees: `subagents_enable` (the `subagent` tool is not offered until it is called), `subagent` and the two
  tools the original registers beside them, with the original's descriptions and JSON Schemas (read from the request the original
  made, `port/gen-tooldefs.py`); `subagent {action: "list"}` and `{action: "get"}` with the original's text;
- the startup behavior the trace shows: the git root probe and the clear of the `subagent-async` widget;
- the observability surfaces over the port's runs, in the original's rows and text (its `src/tui/render.ts`,
  `runs/background/fleet-view.ts`, `async-status.ts`, `run-status.ts`): the `subagent-async` widget (the "Async agents" view),
  `/subagents-fleet` and `subagent({ action: "status", view: "fleet" })` (the fleet inspector's textual fallback),
  `subagent({ action: "status" })` (the active runs list) and `{ id, view: "transcript" }` (the live transcript tail while
  the child runs — its formatLiveForegroundTranscript over the child's session entries — and the result transcript tail once
  it settles),
  and the inspector TUI itself: the original's `SubagentFleetComponent` (its `src/tui/fleet.ts` frame, roster, detail pane,
  footer and keys) as a `sdk.RemoteComponent` over `Context.Custom`, the same `ui.custom()` overlay the original mounts
  (`anchor: center, width: 95%, minWidth: 60, maxHeight: 85%, margin: 1`).
  Adaptations: Prompt Audit and tool details are refused with the port's message where the original runs them;
  Enter/H and the model's `inspector.open` / `inspector.command` / `inspector.status` / `inspector.close` go through
  the original's dispatcher (inspectors.go: resolve the target, build the default launch — `pig --session <child
  session>` — hand it to the first available plugin, and answer status/close from the plugin that owns the run,
  with the original's texts at every miss). The one built-in plugin is the Windows Terminal tab: it opens when pig
  runs inside Windows Terminal, snapshotting the transcript to a named temp `.jsonl` (the original is only read, and
  a torn tail a live child may have left is trimmed) and holding the copy open so the tab can read it but never write
  it, keeping the inspection read-only; `wt.exe` is located by the extension itself (PATH, then the WindowsApps
  execution alias, then the installed package through the AppX registry) and launched by full path, and
  `wt -w 0 new-tab` runs `pig --session <copy>` in the run's cwd. The copies are removed when the session shuts down.
  Divergences: outside Windows Terminal the dispatcher answers with the original's no-plugin text (the original's
  Herdr and Ghostty built-ins and its external inspector-registration event are not ported — a future plugin joins
  through `registerInspectorPlugin`); the port has no authority policy, so a launch always allows steer and stop; a
  `dir` parameter answers with the original's no-status text, since the port keeps no async-dir lifecycle status;
  the detail pane shows the original's live transcript events (read from the child's session entries) and its
  live progress rows (current tool, turns, tools, tokens) over them, with the original's collapsed tool form — without its
  markdown renderer or the expand key — and a child that keeps no transcript shows the port's remembered status and result
  transcript tail instead; rows the port cannot fill (token accounting a message never reports) are omitted, never
  invented; the
  expand-key hint is the original's unconfigured wording; `Recent runs:` in the fleet text is a port addition (the port
  runs children in the foreground, so the inspector's "recent children and completed output/session paths" live there);
- the runs' control: `async: true` detached runs and the `stop`, `interrupt`, `resume` and `steer` actions (`bg_wait`
  refused; the completion notification below is what wakes the session, so a wait call is not needed). A detached child
  lives in the registry and the views; its completion is delivered to the session as the original's `subagent-notify`
  completion notification (its runs/background/notify.ts: `sendMessage` with triggerTurn, which wakes the model; its
  formatSingleCompletion/formatGroupedCompletion text, and its completion-batcher: sibling successes
  batch into one grouped message, while failures, pauses and stops flush the batch and go at once). Divergence: the
  port renders every notice in the transcript (the original's display rule keeps a plain background success out of it),
  each as one compact `● …` line (`notify.go`'s notifyRenderer, the pig-bg-tasks rendering). `steer` delivers
  mid-turn like the original: over the parent link (link.go — the agreed OS socket between a session and its children,
  both ends this extension) the child's host queues the message at the running turn's next safe point, so the turn is
  never interrupted and nothing in flight is lost. Its `mode` (`steer` | `follow_up` | `auto`, the original's
  normalizeSteerDeliveryMode) is honored: `follow_up` always queues the message for the run's next turn, and so does a
  steer no link can deliver. The receipt is the original's steeringReceipt and states delivered or queued — and when
  the link itself could not deliver, the queued receipt also carries the reason (the port records the link's failure
  instead of dropping it); a steered
  turn's answer is delivered as its steer reply notification (a port addition: the original has no per-turn reply).
  A child that needs direction mid-run asks for it (contact.go, a port addition — PiG has no intercom):
  `contact_supervisor {message}`, declared only in a delegated child where it works, opens a SECOND connection to the
  parent link's own socket (the same filename; the op channel keeps its own), sends the question, and blocks for the
  answer. The parent parks the connection and wakes the session with a `subagent-question` notification (triggerTurn,
  as the completion notices use) carrying the question and the exact reply call; the model answers with `reply {id,
  message}` — `id` names the run, or the child's session — and the answer goes down the parked connection to the
  blocked tool. The wait is bounded (five minutes): on expiry the child gets a result telling it to continue with its
  best judgment rather than an error, so a blocked or absent parent (a foreground parent mid-turn, a headless one)
  cannot stall a run. Checked by `contact_test.go`.
  `resume` is the original's new run id per pass, and a stopped run is not
  resumable. It takes the original's inputs in the original's order (its resumeAsyncRun): the follow-up as `message`
  else `task`, then `timeoutMs` / `maxRuntimeMs` (validated as at launch, but with no default — the original's resume
  path applies none, so a resume without one is unbounded), then `checkpointBeforeDeadlineMs`, then `model`, which is
  refused with the original's own text (`action='resume' reuses the persisted child model and does not accept a model
  override.`) — all before the run is looked up, as the original validates before it resolves the run (its own test
  resumes a missing id with an over-long timeout and expects the timeout error). The revived run keeps the old run's
  output file (`foregroundContract?.output ?? recoveryDescriptor?.outputPath`). One divergence: the original's own
  resume path drops `maxRuntimeMs` and `checkpointBeforeDeadlineMs` even though its schema accepts both (describing
  the checkpoint as async-single-run only — a resumed run is one — and the timeout alias as `timeoutMs`'s; its
  workflow-resume path carries the alias too); the port honors them as at launch. `outputMode` is accepted as at
  launch and the revived run keeps the old run's when the call passes none. `async` is accepted and ignored: the
  original's resumeAsyncRun never reads it — a resume is detached whatever the call says (its launch reports
  `async: true`) — and `context` / `outputMode` on an action that does not read them are ignored the same way, so
  none of the ported options can surface the install refusal on a management path. Children pin
  session files in the parent's session directory (as pane children always did) so turns can continue. The port keeps
  the foreground default where the original defaults to async. `includeProgress` is honored: with it the result carries the
  run's full progress record (the original's AgentProgress) over the child's transcript and output; without it the result
  stays compact.
- the single run's launch options (`runopts.go`): `timeoutMs` / `maxRuntimeMs`, `checkpointBeforeDeadlineMs` and
  `output`, in the original's resolutions and texts — one positive integer no larger than 2147483647 for the deadline
  (the two aliases only when they agree) with its 30-minute single-agent default and its terminal
  `Subagent timed out after <n>ms.`; the pre-deadline checkpoint steer on async single runs only (its message, at the
  lead before the deadline, never less than a second after launch and only while a step runs, over the steer route, the
  deadline kill still applying); and the output file (its instruction in the task — the read-only wording for a child
  that cannot write — a file the child wrote itself read back instead of overwritten, its
  `Output saved to: <path> (<size>, <n> lines). Read this file if needed.` reference, a relative path under
  `<artifacts>/outputs/<session id>/<run id>`, an agent's own `output` frontmatter as the default and `get` showing it).
  Adaptations: the file holds the bounded answer the port keeps (its 200 KB / 5000-line truncation) rather than the
  child's whole output; the session's artifacts directory lies outside the workspace the permission system confines the
  child's write/edit tools to, so a resolved path gets the read-only wording unless it lies inside the run's cwd: the
  child returns the artifact inline and the runtime persists it (extension-process writes no tool permission gates);
  and a child with no pinned session (a
  session without a directory) is not steered the checkpoint — the port skips it rather than queue a turn the deadline
  would end. The
  original's extension-config defaults (`config.timeoutMs`, `config.checkpointBeforeDeadlineMs`,
  `singleRunOutputBaseDir`) are not ported: the port reads no extension config file. `context` (`fresh` | `fork`,
  with its preflight's `Unsupported context '<v>'; expected 'fresh' or 'fork'.` for anything else): `fresh` is the
  port's native launch — the child starts with the task alone — and `fork` is the original's
  createForkContextResolver over PiG's SessionManager.createBranchedSession: the parent's session file opened on a
  separate manager (never the live one), branched at its current leaf into the run's session directory, the thinking
  blocks a branch may not carry stripped (a signature belongs to the session that produced it), and the child pinned
  to the branch instead of a fresh id, with the original's texts for every failure (`Forked subagent context requires
  a persisted parent session.`, `Forked subagent context requires a current leaf to fork from.`, `Failed to create
  forked subagent session: <cause>.`). An agent's `defaultContext: fork` prefers a branch when the parent session can
  make one and falls back to fresh when it cannot, as the original's canUseImplicitFork does (an explicit fork never
  falls back). Divergence: the branch lands in the run's session directory rather than beside the parent's file under
  `<parent>/forks/`, where the port's children keep their sessions anyway; `config.defaultSubagentContext` is not
  ported. `outputMode` (`inline` | `file-only`, with `outputMode must be 'inline' or 'file-only'.`): inline keeps the
  answer with its reference line, file-only returns only the compact `Output saved to: ...` reference and leaves the
  answer in the file, while a failed child and a save error stay inline for debugging — the call's value over the
  agent's `outputMode` frontmatter over `inline` (resolveStepBehavior). Checked by `runopts_test.go`,
  `fork_host_test.go` and `runopts_host_test.go`.

**An addition, not a port: running.** The original runs a child through its own executor, scripted workflows and (in
Pi) in-process child sessions. The port starts a child `pig --print` with the agent's model, thinking,
tools and system prompt (`--system-prompt` or `--append-system-prompt` by `systemPromptMode`). The child discovers extensions as
the original's background child, which runs in its own process, does: a provider extension, and the login it brings, is
what lets the child reach a provider-qualified model. (The original's foreground child runs in the parent's process and
loads no extensions; it uses the providers the parent already loaded, which a pig child process cannot.) An agent picks its child's extensions as in the original: `extensions` (a list, even an empty one) turns
discovery off and loads only those (`--no-extensions` and one `--extension` each), `subagentOnlyExtensions` adds to whatever
loads, and an entry starting `./` or `../` is relative to the agent file. An agent that sets neither takes
`subagents.defaultExtensions` / `defaultSubagentOnlyExtensions` from the project's `settings.json`, else the user's, where
at each level the PiG host's file (`sdk.AgentDir`, `sdk.ConfigDirName`) comes before the original's `.pi` one (an addition:
the original reads only Pi's tree, and agent and chain discovery here still do); a
malformed value refuses the run with the original's message, and an empty `extensions` list shows the original's warning
(as a notification: the original's `console.warn`). `get` shows both fields. A child's model and thinking follow the
original's precedence: the call's `model`, then `agentOverrides.<name>.model` / `thinking` (`false` clears the agent's own),
then the agent's frontmatter, then `subagents.defaultModel` / `defaultThinking`, from the same files, each from the first file
that sets it (for a builtin agent the original takes a project `agentOverrides` entry whole, over the user's; the port takes
each field from the first file that sets it, as the original does for custom agents); malformed values refuse the run with the
original's messages, and `get` shows the resulting model. Running a child is:
`subagent {agent, task}` for one agent, and `/run-chain <chain> <task>` for a `.chain.md` chain (steps in order, `{task}` and
`{previous}`, the first failing step stops it, every agent is resolved before any child starts). The original's trace cannot
check this (a Pi child session is not a pig child process); it is covered by the port's own tests (a fake child runner, a real
child process, the fake host) and shown live in tmux (`port/demo`). What keeps it safe:

- the task reaches the child on stdin as `Task: <task>`, the original's child prompt; it is never an argument, so nothing in it
  is read as an option (`--version`, `- fix it`) or a file to attach (`@notes.txt`), and its length is not bounded by the
  per-argument limit;
- nesting stops at the original's depth (`DEFAULT_SUBAGENT_MAX_DEPTH` 2, changed by `PI_SUBAGENT_MAX_DEPTH`) with its text: a
  child knows its depth from `PIG_SUBAGENT_DEPTH` (`PIG_SUBAGENT` alone counts as 1). The child loads this extension again from the
  settings, and even `--no-extensions` would not help: a Piglet Binary keeps its fused members under it, so a Binary that
  starts itself would nest without end;
- every child also carries `PIG_PARENT_SESSION=<the session's id>` — one generic provenance marker (it names the session
  that delegated the child; no policy, no sandbox vocabulary) beside `PIG_SUBAGENT` / `PIG_SUBAGENT_DEPTH` /
  `PIG_AGENT_ROLE`. Child-side tooling such as pig-bg-tasks uses it to reach the delegating session (its escalation
  relay and workspace policy); the port's own parent link (link.go) derives its socket name from a hash of the same
  id, bounded to fit the platform's socket-path limit (macOS allows 103 usable bytes: `$TMPDIR` plus a uuidv7 would be
  106 and the bind would never come up), and steering rides that link into the running child's turn. Nested children
  re-declare it at every level;
- at most 4 children run at once (the original's `MAX_CONCURRENCY`), whatever one model turn asks for;
- a cancelled call (Escape, the session ending) sends the child SIGTERM and kills it 5 s later; on Linux a child also gets
  SIGTERM when its parent dies, so a host killed outright leaves none behind;
- every single run has a deadline: the call's `timeoutMs` / `maxRuntimeMs`, else the original's 30-minute single-agent
  default, and the child is stopped at it with `Subagent timed out after <n>ms.` — a chain's step has none, and a
  resume arms only the deadline its own call passes (the original's resume path resolves no launch timeout; see the
  resume note above). An async single run given `checkpointBeforeDeadlineMs` is steered to checkpoint
  and hand off that long before the deadline (`runopts.go`), and `output` binds its answer to a file;
- the child's environment is this process's without the host's internals for this extension (`PIG_EXT_*`, `PIG_HARNESS_*`);
- the answer is the child's stdout, bounded as the original's `truncateOutput` bounds it (200 KB, 5000 lines, its marker);
  stderr (its last 8 KB) explains a failure;
- a relative `cwd` is the session's, and a missing one or a file is refused with the original's text; a `:level` suffix on
  `model` overrides the agent's thinking, as the schema says.

**An addition, not a port: panes in Herdr Desktop.** With `subagents.herdrPanes` set, in a Herdr Desktop terminal (not on Windows),
a child runs as an interactive `pig` in a herdr-core terminal labelled with the parent's space and tab, not as a hidden
`pig --print`. The tool waits for the child's first turn to end, reads its last assistant message from the session file
(pinned with `--session-dir` and `--session-id`) and ends the child and its pane. herdr-core is told "not to type notes about the child into the parent". A `blocked` child waits for the person, with one notification per block. When herdr-core cannot be reached, or the
task is over 100 KiB, the call falls back to the hidden child with a warning. The original has no such mode. In a pane the task is an argument after `--`, not stdin, so the stdin bullet above does not hold there; the 4-child cap and the environment filtering (`PIG_EXT_*`, `PIG_HARNESS_*`, and `HC_*` for a pane) still apply.

**An addition, not a port: panes in Rex.** With `subagents.rexPanes` set, in a Rex terminal (`REX_SESSION`, `REX_BLOCK`; not on
Windows; Herdr Desktop's panes win when both apply), a child runs as an interactive `pig` in a split beside the parent's block
(`rex split --shell=none --focus=false --keep-open`, through the rex CLI of `REX_BIN_DIR`, else of `PATH`). The tool polls the
block's process and the status PiG reports (OSC 7501, `com.superlogical.terminal.program_status`): the first turn has ended at
`done` or `error`, or at `idle` once the child was seen `working` or `blocked` (Rex counts no turns), or when the program ended.
The answer, the fallbacks (Rex unreachable, a task over 100 KiB), the one notification per block and the cleanup
(`rex block close`) are the Herdr runner's; the two share `paneArgs`, `paneName`, `sessionAnswer` and `paneAnswer`. The
environment (without `REX_*`) goes in a 0600 file that the child's `/bin/sh` reads and removes before it execs `pig`, so it is
not on a command line. The original has no such mode.

The pig to start is `PIG_SUBAGENT_PIG_BINARY`, else the pig running this extension (`PIG_HARNESS_BINARY`), else a `pig` next
to this program, else `PATH`. A Piglet Binary as the child refuses `--system-prompt`, so a `replace`-mode agent cannot run in one
(finding 9).

**Not ported:** parallel, async and background runs and their status; scripted workflows (they need the original's JavaScript
workflow runtime, which no Package may carry); council mode; worktree isolation and lanes; the fleet and status views, slash
commands other than `/run-chain`; steering, the supervisor channel and `bg_wait` (declared so the model sees the same tools; they
answer that they are not ported); the watchdog; missions; profiles, `agentOverrides` fields other than `model` and `thinking`,
`defaultProvider`, `maxThinking`, `disableThinking` and model scopes; the agent serializer and
the management actions create, update, delete, eject and disable; `.chain.json` chains and the acceptance, tool-budget and
dynamic fan-out validators they need; external CLI and external job runners (their agents are listed, not run); the advertised
agent catalog; the original's skills and prompt templates (their names would have to change to be Pigpen skills, and they
document features that are not ported); the original's session-resume memory of whether `subagent` was enabled.

**Refusals (`refuse.go`; the port's own, the original has none).** Everything above that is not ported is refused, never
accepted and ignored: a call to `subagent` that sets a parameter the port does not honor (anything but `agent`, `task`,
`agentScope`, `cwd`, `model`, `async`, `includeProgress`, `context`, `outputMode`, `timeoutMs`, `maxRuntimeMs`,
`checkpointBeforeDeadlineMs` and `output`; for `list` and `get`, `action`, `agent` and `agentScope`, plus `capabilities` for `list`, which gives the original's capability rows as text without its `agentCapabilities` details), `workflow`, `workflowScript`, `workflowScriptPath`, `tasks`, `chain`, `parallel`, `concurrency`, `chainDir`, `chainName`, an action
other than `list`, `get`, `status`, `stop`, `interrupt`, `resume`, `steer`, `reply`, `inspector.open`,
`inspector.command`, `inspector.status` and `inspector.close`, a run without `task`, and the tools `bg_wait` and `subagent_supervisor` (declared, as the
original's request shows them). The original's 19 other slash commands are not registered: a command the port lacks is not offered. The text is always `@pi-in-go/pigpen-subagents (Go port) does not support
<feature> yet. Install the original extension, npm:pi-subagents@0.73.1, which runs unchanged in PiG.`; a tool refuses with an error. The
original's own errors for an empty call, a blank agent, a non-string task and a blank action are kept verbatim. Checked by
`refuse_test.go` (every parameter of the original's schema, one case each) and 19 mutations. One difference stays:
the original runs in the background unless `async: false` (`asyncByDefault`); an omitted `async` runs in the foreground here.

## Mapping

| ID | Original | Go | Checked by |
|---|---|---|---|
| M1 | `agents/frontmatter.ts` | `frontmatter.go` | 5 twins + `extras_test.go` |
| M2 | `agents/chain-serializer.ts`, `identity.ts`, `runs/shared/tool-budget.ts` (validation) | `chain.go`, `identity.go` | 6 twins + `extras_test.go` |
| M3 | `agents/agent-scope.ts`, `agent-selection.ts`, `agents.ts` (resolveAgentName) | `scope.go` | 15 twins |
| M4 | `agents/agents.ts` (discovery, loading, project root) | `discovery.go`, `agents.go`, `builtin/` | 15 twins + 5 Pi scenarios |
| M5 | `agents/agent-management.ts` (list, get) | `management.go` | 5 Pi scenarios, `builtin_test.go` (the original's recorded text), `extras_test.go` |
| M6 | `extension/tool-activation.ts`, `extension/index.ts` (registration) | `extension.go`, `tooldefs.json` | 5 Pi scenarios (tools, system prompt snippets, startup) |
| M7 | (addition) child process runs; `agents.ts` and `child-tool-plan.ts` (extensions, their settings defaults; model and thinking settings) | `run.go`, `child_*.go`, `agents.go`, `discovery.go`, `panes.go`, `hc.go`, `rexpanes.go` | `run_test.go`, `panes_test.go`, `hc_test.go`, `rexpanes_test.go`, `run_safety_test.go`, `run_cancel_unix_test.go`, `run_host_test.go`, `extensions_test.go`, `models_test.go` |
| M8 | JavaScript semantics (ordered objects, UTF-16, trim) | `jsjson.go`, `jsutil.go` (copies from the powerline port) | everything that parses |
| M9 | the observability views (`tui/render.ts` widget rows; `runs/background/fleet-view.ts`, `async-status.ts`, `run-status.ts` text; `tui/fleet.ts` inspector) | `fleet.go`, `fleet_tui.go` | `fleet_test.go`, `fleet_tui_test.go` (the original's rows, text and frame, pinned) |
| M10 | (addition) async runs and control actions; `runs/background` control-channel semantics | `async.go`, `run.go` | `async_test.go` |
| M11 | `runs/foreground/subagent-executor.ts` + `execution.ts` (the run deadline), `runs/background/subagent-runner.ts` (the pre-deadline checkpoint steer), `runs/shared/single-output.ts` (the output file) | `runopts.go` | `runopts_test.go`, `runopts_host_test.go` |

## Process: what was written before its tests

The twins are tests first: 38 were written from the original's tests, with their inputs and assertions, against stubs that panic
(commit `cc44d72`, `port/red-run.log`), and the code followed; three more (the failing-agent isolation case and two default cases)
were added after the code. The extension is **not** tests first: the six scenarios were recorded from the original under Pi
first (so the goldens are the original's), the extension was written against them, and its own tests came after. The running
addition is tests first (`79ee551` red, then the code), and so are the review's safety fixes (22 tests red on the stubs,
`port/red-run-review.log`, then the code). The pane runner and the herdr-core client were written before their tests, in their
first commit (`a34f8e42`); the later fixes were tests first.

## Results

- `go test -race`: pass. 41 twins (`pigeq twins check --deferred port/slices.json`: exit 0).
- `pigeq check` against the Pi 1.0.0 goldens: 5 of 5 scenarios (enable, list, list with scopes, list with diagnostics, get) +
  port-gaps + exec-coverage, three runs in a row. The golden is recorded from `port/oracle/index.ts`, not from the package
  directory: Pi would also load the original's skills when given the directory, which the port does not ship.
- A sixth scenario (`get` on builtin agents) is host-bound: the original prints the install directory of its agent files, which no
  port can share. `port/host-bound` holds its scenario and golden (the path replaced by `<oracle>`); `builtin_test.go` compares the
  port's text with it, that one line aside.
- `pigeq mutate --unit`: 74 mutations, all killed in the lane's final run. The first run of 76 killed 38. The survivors got tests
  (`extras_test.go`: CRLF input, hyphenated list items, tool-budget bounds, trailing spaces, package edges, shadowed and
  out-of-scope diagnostics, the tool-list arithmetic, source precedence); 2 mutants were equivalent (the sanitized-name retry in
  `get` has a second path that finds the same agent; trailing blanks at the end of a file are trimmed before the chain parser
  sees them) and were removed; 4 did not build and were rebuilt. The review (rev-port-popular-5) found the run path untested
  (the real runner's directory and environment, the tool's `cwd` and `agentScope`, `/run-chain`'s task, the binary override all
  survived when mutated) and added 42 mutations for it and its fixes: **116 mutations, all killed**. The pane work added `pane-*` mutations (the setting, the labels, the environment, the cleanup, the
  fallback, the chain wiring) and the pane tests (`panes_test.go`, `hc_test.go`, the wiring tests in `run_host_test.go`): 174 mutations. The Rex pane work added 22 `rex-*` mutations (the setting, the environment file, the root status record, the turn end, the fallback, the cleanup, the wiring), one for the
  shared `paneAnswer`, and `rexpanes_test.go` with a wiring test in `run_host_test.go`, all killed: **197 mutations** in the generator now.
- `pig install --validate-only --json`: valid (2 commands, 3 handlers, 4 tools).
- Piglet: `piglets/pig-popular` now selects six ports. A Binary built from this member alone gives traces equal to the Pi goldens in
  every event outside the `llm` channel (5 of 5); the `llm` channel differs by the host (a Binary's default tool set), as for the permissions port.
- tmux, detached, interactive pig 0.4.0 (`port/demo/pane-*.txt`): the model enables the tool, lists the project's agents, runs
  `helper`, and the child's answer comes back. `pane-review.txt` (`turns-review.json`): a task that starts with `- ` reaches the
  child as `Task: - say hello` (before the review, pig refused it: `Unknown option: - say hello`).
- The review's live checks, pig 0.4.0 with a scripted model: an aborted run (RPC `abort`) stops its child at once (before, the
  child ran on); killing the host with SIGKILL leaves no child (before, it was re-parented to init); a pig-popular Binary that
  starts itself stops at depth 2 with the original's text (before, it nested as deep as the script went, four children).
- Size: 2,880 hand-written Go lines (non-test; 375 are copied helpers; 364 added by the review), 1,552 test lines beyond the two
  template files (566 added by the review); generated or
  copied: `tooldefs.json` (read from the original's request), `builtin/*.md` (the original's files).
- `pigeq gaps`: Go side 1 PARTIAL (`SetWidget`), 0 blocking; the original has blocking gaps (`provider.streamSimple` in its
  watchdog and fork pruning) that no slice reaches, and its `exec-coverage` cannot pass (it starts `/usr/bin/osascript` by path).

## Comparison with the owner's Go subagent extension (unpublished)

The owner's subagent extension (7,930 lines of Go, 117 tests; read for this comparison, nothing copied) is a PiG-native
design for the same job. What each has:

| | pi-subagents (original and this port) | owner's Go subagent |
|---|---|---|
| Agent files | `.pi/agents`, `.agents` (nearest project root), user directories, packages, a builtin set; frontmatter with aliases, packages, runners, tools, model, thinking, context, acceptance | `<name>.md` in `.pig/agents`, `.pi/agents` (the cwd), then `agent/agents` and `agents` under the PiG config home, first match wins; frontmatter with model, tools, extensions, thinking, auto-exit |
| Single run | `subagent {agent, task}`, many options (context, model, output, async) | `dispatch_subagent {agent, task}`: background by default (`check_subagent`, `cancel_subagent`, the answer delivered when done), `wait` with a timeout (300 s by default, then the user is asked), or an interactive tab |
| Chains | `.chain.md` / `.chain.json` files, run as scripted workflows | **`dispatch_chain` over `agents/chains.yaml`** and `/chain`: sequential, each output threaded into the next step as `## Input`; durable run manifests, resume, human requests between steps |
| Parallel | parallel and dynamic fan-out inside workflows | `dispatch_subagents` (up to 6 agent/task pairs) and **`dispatch_team` over `agents/teams.yaml`**: named teams, 6 at once |
| Member resolution | agent name against the discovered definitions | **piglet first: `pig --piglet <name>` if a piglet of that name exists, else the agent file** |
| Child process | Pi child sessions (in-process or process), depth limit 2 | `pig --print` with `PIG_SUBAGENT=1`; a warning after 2 minutes without output, killed at its timeout or on cancel; the extension registers no dispatch tool inside a child |
| Views | fleet, status widgets, async widget | agent view with grid, zoom and panes; interactive runs in a herdr or tmux tab |

**Features the original lacks that the owner's has, to add as a PiG layer on top of this port:**

1. `dispatch_chain` over `chains.yaml` (and the `/chain` command): this port's `/run-chain` runs the original's chain files with
   the same threading idea; a YAML chain table and durable manifests are the owner's.
2. `teams.yaml` and `dispatch_team`: named parallel teams (the original only has workflow fan-out).
3. Piglet-first member resolution: `pig --piglet <name>` before the agent file. This port resolves agent files only.
4. Durable chain runs with resume and human-in-the-loop requests, interactive runs in a terminal tab, and the grid/zoom/pane views.

Conversely, the original has what the owner's lacks and this port brings: the richer frontmatter (aliases, packages, runners,
context, acceptance), the nearest-project-root rule and the builtin agent set, diagnostics for a malformed definition, the
`subagents_enable` activation that keeps the tool out of the model's tools until delegation is authorized, and `list` and `get`
as model-facing actions. A merged design would keep the owner's execution layer (teams, chains.yaml, piglet-first, durable
runs) and take this port's definitions, discovery and activation. Nothing of the owner's extension was copied or committed.

## Findings (to file against PiG, and notes on the porter)

1. **pigeq normalizer gaps (fixed here):** an exec event's args (`[]string`) and the model request's messages
   (`[]map[string]any`) were not normalized, so a path a run printed (`git -C <cwd>`, a tool result quoting a path) differed
   between runs. Fixed in `eq/normalize.go` with a test; goldens re-recorded.
2. **`commands` mode `missing` for git hides `/usr/bin`:** the host's own launcher then cannot find `dirname`. The scenarios use
   `canned` with exit 1.
3. **A package directory loads its skills under Pi:** `--ts <package dir>` makes the original's skills part of the system prompt,
   which `--go <extension dir>` cannot match; the golden is recorded from the extension entry file.
4. **SDK: an explicit `isError: false`.** `ToolResult.IsError` is omitted when false; the original's results carry `isError: false`
   and the trace compares it. A result type with its own `MarshalJSON` (`is_error: false`) works as a workaround. A refused action
   is a failed tool call in Pi (`details: {}`, the flag on the event): `sdk.NewToolError` matches it, a `ToolResult{IsError: true}` does not.
5. **`exec-coverage` and `sdk-gaps` cannot be scoped to a slice:** they fail for the whole original (a path-started program,
   `provider.streamSimple` in code the slice never reaches).
6. **A tool list that changes at runtime:** `subagents_enable` appends `subagent` to the active tools, so the tool order in the model
   request is registration order of the others, then `subagent`. `Context.SetActiveTools` made it reproducible.
7. **The oracle's own suite has a failing test at the pin** (`profiles helpers`), the same in a pristine clone; the quality gate
   needed to skip `SKILL.md` files under `port/oracle` (the original ships skills named without `pigpen-`).
8. **`--no-extensions` does not remove a Piglet Binary's fused members.** A child started from a Piglet Binary that carries this
   port has the `subagent` tool again, so the port bounds nesting itself (the depth guard above). The review saw a pig-popular
   Binary that starts itself nest four children deep, as far as the scripted model went; with the guard it stops at depth 2.
9. **A Piglet Binary refuses `--system-prompt`** ("a Piglet Binary's baseline system prompt cannot be replaced"): when the child
   is a Piglet Binary, an agent with `systemPromptMode: replace` (the default for an ordinary agent) fails with that message.
10. **An extension process's environment carries the host's internals** (`PIG_EXT_SOCKET_<name>`, `PIG_EXT_PACKED_CELL`,
   `PIG_HARNESS_ARGV_FILE`, ...), and a program the extension starts inherits them unless it removes them; the SDK could
   offer the environment for a child process, or the variables could be documented as not to be passed on.

## Where a generated skeleton (`pig-codegen extension`) would have saved hand work

- Module, `Extension()`, event and tool registration; the tool definition from a JSON Schema (here read from the original).
- The JS helper layer a fourth time (`jsjson.go`, `jsutil.go`: 375 lines copied).
- The twin ledger and slice file (264 entries by name, grouped by hand) and the 41 twins' file layout.
- The mutation generator (173 pairs by hand, 42 of them the review's) and the scenario generator.
- A tool-definition importer that reads a recorded request would replace `gen-tooldefs.py`.
