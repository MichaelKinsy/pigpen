# Port record: @aliou/pi-guardrails

| Input | Identity |
|---|---|
| Original | `@aliou/pi-guardrails` 0.24.0 by aliou, https://github.com/aliou/pi-guardrails (`extensions/`, `src/`), commit `d7fa041445c1bb9d9d5cd1519aee36ebb4858970`, MIT per `package.json` only (the repository has no LICENSE file) |
| Oracle | Pi 1.6.0 (`@earendil-works/pi-coding-agent@1.6.0`, the version `pig 0.8.0` bundles: `pig version` prints `upstream pi: 1.6.0`), Node 24.11.1; the original package and the files it builds with, unmodified, at `port/oracle` (installed with `pnpm install --frozen-lockfile --ignore-scripts`, an npm cache outside the isolated HOME, per the Skill's third-party-original rule); **its own suite passes there: 849/849 in 36 files** |
| Target | PiG 0.8.0 (`pig 0.8.0`, sha256-verified release asset via `scripts/fetch-pig.mjs`), SDK v0.8.0, go directive `1.26` (local toolchain 1.27.4) |
| Original's tests | `port/upstream-tests.json`: 36 files / 460 titles. `pigeq twins check --ledger port/upstream-tests.json --go library` -> **450 exact twins, 7 skipped** |
| Kind | 1: Pi TypeScript extensions, no CLI built-in, no provider |

## Why this port (the decision record)

warden (the pi-warden port) judges every held call through one of three judges: TypeSafe Jev
(SystemOne, needs `TYPESAFE_API_KEY`), the session model (consumes quota), or the offline-pattern
fallback (fixed irreversible patterns only; off-task, stuck and done-claims checks do not run without
a judge). No shipped Pigpen Package offers the interactive, rule-driven control pi-guardrails has:

- `permission-gate`: allow **once / for this session / always**, deny, or decline-and-stop (aborts
  the turn); configurable command patterns; auto-deny patterns with `terminate: true`; matches inside
  `$(...)` substitutions.
- `path-access`: allow/block/ask for paths outside the workspace, with once/session/always grants
  saved to project config (trusted folders), per-direction read/write defaults.
- `guardrails`: file-protection policies, onboarding, settings, examples.
- `herdr`: adapter reporting approval prompts to Herdr `herdr:blocked`. **Scoped out**: Pigpen
  already ships Herdr (`components/herdr`, `piglets/herdr`); re-porting the adapter would double-own
  that event.

Evidence: pi-guardrails npm 7,474 downloads in 30 days, 310 stars (2026-11-18); the same rationale is
in the `pi-guardrails` row of `ports/ports.json` (`notes`) and in
[`docs/plan/pigpen-roadmap.md`](../../docs/plan/pigpen-roadmap.md). pi-permission-system
(`components/permissions`) covers session grants only: approvals never persist, trusted projects are
refused by the port, and there are no command-pattern or trusted-path rules.

## Layout

The shared library is a **nested module beside** `extensions/`, the layout `components/hardening`
uses. It cannot be an ancestor module of the extension: PiG's `coding/extension/source/resolve.go`
sorts workspace module roots and then picks the first ancestor with `pathWithin`, so an ancestor
module makes `scanGoPackage` derive a package path that does not exist.

| Path | Module | Contents |
|---|---|---|
| `components/guardrails/` | `.../components/guardrails` | `go.mod`, `doc.go` only: the root of the tree, no Go package |
| `components/guardrails/library/` | `.../components/guardrails/library` | the ported core: `check`, `dangerous`, `paths`, `glob`, `matching`, `config`, `migrations`, `delegation`, `entry`, plus every `*_test.go` and `twin_test.go` |
| `components/guardrails/extensions/guardrails/` | `.../guardrails` | policies hook, settings/examples/onboarding commands |
| `components/guardrails/extensions/path-access/` | `.../path-access` | path-access hook, prompt, grants |
| `components/guardrails/extensions/permission-gate/` | `.../permission-gate` | gate hook, prompt, session grants |

`library` resolves through the `replace <module> v0.0.0 => <dir>` line the repository's `go.work`
emits (`scripts/go-modules.mjs` `goWorkText`), which is how the repo gates build a nested module.
Each extension carries a tracked `go.work` (`use ( . ../../library )`), matching `components/angrypigs`.

## Step 1 result: `pigeq gaps --ts` (PiG 0.8.0 surface)

All three extensions: **0 MISSING**. Two PARTIALs each, both proved:

| API | Where | Stand-in | Proof |
|---|---|---|---|
| `ctx.ui.custom` | `guardrails` onboarding/examples, `path-access` prompt, `permission-gate` prompt | `Context.Custom` with a `RemoteComponent` (renders lines, handles input; host overlay owns focus) | scenario traces: both gates' prompts are answered in `permission-gate-no-ui` and `path-access-ask`; the option list and the resulting block are in the golden trace |
| `pi.registerEntryRenderer` | `src/shared/delegation/entry.ts` (path-access + permission-gate) | `Extension.EntryRenderer` (renders lines at width; a Pi Component cannot cross the process) | `extensions/path-access/entryrenderer_test.go`: asserts the extension registers `guardrails:decision`, plus the collapsed/expanded lines and the two nil cases |

## Scenarios and golden traces

Recorded from the original under Pi 1.6.0 and replayed against the port under pig 0.8.0; every
scenario reports `pig-go == pi-ts`.

| Scenario | Extension | Events | What it proves |
|---|---|---|---|
| `port/scenarios/policies.json` | `guardrails` | 24 | `.env` is blocked with the rule's message; an ordinary file is not |
| `port/scenarios-other/permission-gate-no-ui.json` | `permission-gate` | 25 | confirmation required and no UI: a dangerous command is blocked, a harmless one runs |
| `port/scenarios-other/path-access-ask.json` | `path-access` | 25 | an outside-workspace read raises the prompt and is denied; an in-workspace read is not |

`scripts/port-equivalence.test.mjs` exercises one extension per port (`readdirSync(extensions)[0]`,
which is `guardrails`), so `port/scenarios` + `port/golden` hold that one. The other two live in
`port/scenarios-other` + `port/golden-other`, the split `components/superpowers` uses for its second
extension, and are checked by hand:

```sh
pigeq check --scenarios components/guardrails/port/scenarios-other/permission-gate-no-ui.json \
  --golden components/guardrails/port/golden-other \
  --go components/guardrails/extensions/permission-gate --pig $PIG_BIN
```

`PIG_BIN=... PI_BIN=... node --test --test-name-pattern="equivalence: guardrails"
scripts/port-equivalence.test.mjs` passes: SDK gaps, port gaps, the trace check, and every mutant. Its
fifth case, which re-runs the original live under Pi, skips because `port/oracle/node_modules` is
gitignored (`npm install --ignore-scripts` in `port/oracle` turns it on); the same traces were
recorded and host-checked from that install, so the skip is about a clean checkout, not a doubt.

Each scenario declares the only command the original may start, `fd` (glob expansion in
`src/shared/glob.ts`); `exec-coverage` passes. Both gate dialogs are `select`, answered `"Deny"` in
the scenario's `steps[].ui`.

## Mutation testing

Two lists, because the two invocations differ.

**Scenario layer** (the repository gate's form, `--go extensions/<name>`): every mutant is caught.

| List | Extension | Result |
|---|---|---|
| `port/mutations.json` | `guardrails` | 3/3 killed |
| `port/mutations-permission-gate.json` | `permission-gate` | 3/3 killed |
| `port/mutations-path-access.json` | `path-access` | 2/2 killed |

**Unit layer** (`--unit-only --go library`, judged by the port's own tests):
`port/library-mutations.json` -> **18 mutations, 0 not killed**. The mutants cover the policy/gate
decision branches, the config merge and migrations, path matching, and the prompt option order.

A mutant whose `file` does not resolve under the `--go` directory cannot be judged at all, which is
why the library set is separate: the gate points `--go` at the extension. A mutant that fails to
build is `INVALID`, not killed, so `exact-pattern-escapes` mutates the escaping itself rather than
deleting the escaper. Two candidates were dropped rather than reported as survivors: removing the
`!result.Block` guard and removing the extension's bash/powershell filter are equivalent mutants,
because `HandleToolCall` already returns nil for a non-blocking result and already ignores a
non-shell tool.

## Config location decision (Q6, owner 2026-11-18)

Pigpen-conventional scopes, upstream semantics preserved:

| Scope | Upstream | Port |
|---|---|---|
| global | `~/.pi/agent/extensions/guardrails.json` | `<agent dir>/extensions/guardrails.json` (`sdk.AgentDir()`, host-provided) |
| local / always scope `local` | `<project>/.pi/extensions/guardrails.json` | `<cwd>/.pig/extensions/guardrails.json` |
| memory / always scope `global` | session grants; "always" saved to config | session grants in memory; persisted grants use the local/global file above |

## Contract table (one row per observable contract)

| ID | Upstream file and symbol | Inputs, output, side effects | Go SDK operation | Test | Disposition |
|---|---|---|---|---|---|
| G1 | `src/core/check.ts:checkAction` | command/path + config -> verdict (allow/ask/deny) with reason | pure Go | twins (`src/core/check`, 5 titles) | mapped |
| G2 | `src/core/commands/dangerous.ts` + `src/core/shell/ast.ts` | bash string -> dangerous units, substitutions | pure Go parser (`mvdan.cc/sh/v3`) | twins (`dangerous`, `ast`, `command-args` = ~100 titles) | mapped |
| G3 | `src/shared/matching.ts`, `src/shared/paths/*` | patterns + paths -> match, canonicalization | pure Go, `filepath` | twins (matching, paths) | mapped |
| G4 | `src/shared/config/loader.ts` + migrations | 3 scopes, merge, migrations -> resolved config; "always" saves | file IO via config paths above | twins (loader, migrations) | mapped; the 006/007 migrations are dead upstream code and are not ported |
| G5 | `extensions/permission-gate/index.ts` | `tool_call` event -> confirm dialog with once/session/always/deny/stop; grants; auto-deny `terminate` | `Context.OnToolCall`, `Context.Select`, session state | twins (index, grants, prompt, rules) + `permission-gate-no-ui` | mapped |
| G6 | `extensions/path-access/index.ts` | path-bearing tool calls -> allow/block/ask; trusted-path grants saved | `Context.OnToolCall`, `Context.Select`, config save | twins (index, grants, prompt, targets) + `path-access-ask` | mapped |
| G7 | `extensions/guardrails/index.ts` + `commands/*` | file policies, onboarding, settings, examples dialogs | `Context.RegisterCommand`, `Context.Select`, remote components | twins (rules, targets) + `policies` | mapped |
| G8 | `src/shared/events.ts`, `src/shared/delegation/*` | cross-extension feature/prompt events delegation | Go event bus + in-process registry | twins (board, dispatch, entry) + `entryrenderer_test.go` | mapped |
| G9 | `extensions/herdr/index.ts` | `herdr:blocked` on prompt open/close | — | — | approved exclusion (Pigpen ships `components/herdr`) |

## Equivalence gate (repository lane)

`scripts/port-equivalence.test.mjs` holds every extension a Package ships: the traces in
`port/scenarios` + `port/golden` belong to the extension `extensions/` lists first, and a further
extension keeps its traces in `port/scenarios-other` + `port/golden-other` with its mutants in
`port/mutations-<extension>.json`. The extra cases appear only when `port/scenarios-other` exists,
so a single-extension Package runs exactly as before.

Run in WSL against the pinned Linux pig (`pig 0.8.0`, Node v26.13.1):

| Port | Extension | Result |
|---|---|---|
| guardrails | `guardrails` | pass (check + mutate 3/3) |
| guardrails | `permission-gate` | pass (check + mutate 3/3) |
| guardrails | `path-access` | pass (check + mutate 2/2) |
| warden | `warden` | pass (single-extension Package, the unchanged path) |

15 tests: 12 pass, 3 skipped. The skips re-run the original under Pi and need `PI_BIN`.

Two other Packages fail this lane for reasons that predate this port and that it does not touch:

| Port | Scenario | First difference |
|---|---|---|
| goal | every scenario | wants `ui {"method":"setStatus","statusKey":"goal"}`; this pig emits `...,"statusText":""` |
| ask-user-question | `guidance-in-request` | the system prompt `inserted` guidance differs, at event 5 |

`ask-user-question` was re-run against the harness as it stood before this port changed it
(`39b4db65`) and failed identically, so the generalisation caused neither. Both are golden-trace
drift inside their own components.

## Status

`review` in `ports/ports.json`. All four modules build and vet clean; the unit suite is green
(library 13-22 s); 450 exact twins / 7 named skips; 18/18 mutants killed; three scenario traces
agree with the original. Status moves `review` at completion (never `done`; a reviewer sets that).
