# Port record: @aliou/pi-guardrails (skeleton, pre-port: step 0 inventory)

| Input | Identity |
|---|---|
| Original | `@aliou/pi-guardrails` 0.24.0 by aliou, https://github.com/aliou/pi-guardrails (`extensions/`, `src/`), commit `d7fa041445c1bb9d9d5cd1519aee36ebb4858970`, MIT (its LICENSE file) |
| Oracle | Pi 1.4.0 (pig 0.5.3+1.4.0, built from PiG v0.5.3 source), Node `<version>` TODO; the original package and the repository files it builds with, unmodified, at `port/oracle` (installed with an npm cache outside the isolated HOME, peers symlinked, per the Skill's third-party-original rule); its own suite passes there: TODO |
| Target | PiG 0.5.3 (`pig 0.5.3+1.4.0`, built locally from PiG tag v0.5.3), SDK v0.5.3, go `<toolchain>` TODO |
| Original's tests | TODO: run `pigeq twins list --tests <oracle tests dir>` and paste the ledger line |
| Original's decisions | TODO: `port/record-probe.sh` or equivalent probe, if any decision table needs freezing |
| Kind | 1: four Pi TypeScript extensions, no CLI built-in, no provider |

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
- `herdr`: adapter reporting approval prompts to Herdr `herdr:blocked`. **Scoped out** (first slice):
  Pigpen already ships Herdr (`components/herdr`, `piglets/herdr`); re-porting the adapter would
  double-own that event.

Evidence: pi-guardrails npm 7,474 downloads in 30 days, 310 stars (2026-11-18); the same rationale is
in the `pi-guardrails` row of `ports/ports.json` (`notes`) and in
[`docs/plan/pigpen-roadmap.md`](../../docs/plan/pigpen-roadmap.md). pi-permission-system
(`components/permissions`) covers session grants only: approvals never persist, trusted projects are
refused by the port, and there are no command-pattern or trusted-path rules.

## Scope: what is and is not ported

TODO (step 0/2, written before any implementation):

- Slice plan: one contract table per sub-extension; leaf parsers first (`src/shared/matching`,
  `src/shared/glob`, `src/core/check`), then `permission-gate`, then `path-access`, then `guardrails`.
- Contract table per slice: upstream file and symbol, inputs/outputs/side effects, Go SDK operation,
  test, disposition (`mapped` / `blocked` / `approved exclusion`).
- Step 1 `pigeq gaps --ts` output against PiG 0.5.3: every Pi API the four extensions use
  (`ctx.ui.custom`, `pi.events`, `ctx.markComplete/markIncomplete`, `ctx.cwd`, `ctx.goNext`,
  `ctx.abort`, `ctx.sessionManager`, `ctx.modelRegistry`, `ctx.mode`, `ctx.signal`,
  `@aliou/pi-utils-settings` config binding) cleared or accepted in `port/accepted-gaps.json`.
- Deferred items named in `port/slices.json`, not hidden behind blanket skips.

## Step 1 result: `pigeq gaps --ts` (PiG 0.5.3 surface, run in WSL)

All three extensions: **0 MISSING**. Two PARTIALs each, no owner decision needed at step 1; each needs a scenario proving the stand-in is sufficient:

| API | Where | Stand-in | Proof planned |
|---|---|---|---|
| `ctx.ui.custom` | `guardrails` onboarding/examples (2 sites), `path-access` prompt (1), `permission-gate` prompt (1) | `Context.Custom` with a `RemoteComponent` (renders lines, handles input; host overlay owns focus) | scenario: prompt renders, option chosen, effect on trace; layer-1 TUI case |
| `pi.registerEntryRenderer` | `src/shared/delegation/entry.ts` (used by path-access + permission-gate) | `Extension.EntryRenderer` (renders lines at width; Pi Component cannot cross process) | layer-1 case with rendered entry lines; scenario if delegation is in scope |

## Step 0/2: identities and inputs (verified in WSL)

- PiG source: `/tmp/PiG-source` at commit `526c86df885eba5e214355e7f70205e06d59bfa2` (tag v0.5.3); pig binary fetched by `scripts/fetch-pig.mjs` (sha256 verified), prints `0.5.3+1.4.0`.
- Pi oracle: `@earendil-works/pi-coding-agent@1.4.0` in `/tmp/pi-oracle` (npm cache `/tmp/npm-cache`), source `/tmp/pi-source` at `74f46864025c68504cd10c89eeb626b7e3d64cea`.
- `pigeq` built from this checkout with `PIG_BIN=/tmp/pig-bin/pig-0.5.3-linux-amd64/pig`; `pigeq env` generated `/tmp/guardrails-env.sh` (scratch HOME/PIG_HOME/agent dirs, all under `/tmp`).
- Upstream tests **do exist**: `port/upstream-tests.json` ledger, 36 files / 460 titles. `herdr` files are deferred (sub-extension out of scope).
- No upstream LICENSE file; owner-approved vendoring recorded in `port/oracle/UPSTREAM.md`.

## Config location decision (Q6, owner 2026-11-18)

Pigpen-conventional scopes, upstream semantics preserved:

| Scope | Upstream | Port |
|---|---|---|
| global | `~/.pi/agent/extensions/guardrails.json` | `<agent dir>/extensions/guardrails.json` (host info, `PIG_CODING_AGENT_DIR`/`PIG_HOME` fallback) |
| local / always scope `local` | `<project>/.pi/extensions/guardrails.json` | `<cwd>/.pig/extensions/guardrails.json` |
| memory / always scope `global` | session grants; "always" saved to config | session grants in memory; persisted grants use the local/global file above |

## Contract table (step 2, one row per observable contract; growing)

| ID | Upstream file and symbol | Inputs, output, side effects | Go SDK operation | Test | Disposition |
|---|---|---|---|---|---|
| G1 | `src/core/check.ts:checkAction` | command/path + config -> verdict (allow/ask/deny) with reason | pure Go | twins (`src/core/check`, 5 titles) | mapped |
| G2 | `src/core/commands/dangerous.ts` + `src/core/shell/ast.ts` | bash string -> dangerous units, substitutions | pure Go parser | twins (`dangerous`, `ast`, `command-args` = ~100 titles) | mapped |
| G3 | `src/shared/matching.ts`, `src/shared/paths/*` | patterns + paths -> match, canonicalization | pure Go, `filepath` | twins (matching, paths) | mapped |
| G4 | `src/shared/config/loader.ts` + migrations | 3 scopes, merge, migrations -> resolved config; "always" saves | file IO via config paths above | twins (loader, migrations) | mapped |
| G5 | `extensions/permission-gate/index.ts` | `tool_call` event -> confirm dialog with once/session/always/deny/stop; grants; auto-deny `terminate` | `Context.OnToolCall`, `Context.Select`, session state | twins (index, grants, prompt, rules) + scenarios | mapped |
| G6 | `extensions/path-access/index.ts` | path-bearing tool calls -> allow/block/ask; trusted-path grants saved | `Context.OnToolCall`, `ctx.Select`, config save | twins (index, grants, prompt, targets) + scenarios | mapped |
| G7 | `extensions/guardrails/index.ts` + `commands/*` | file policies, onboarding, settings, examples dialogs | `Context.RegisterCommand`, `ctx.Select`, remote components | twins (rules, targets) + scenarios | mapped; PARTIAL ui.custom proof pending |
| G8 | `src/shared/events.ts`, `src/shared/delegation/*` | cross-extension feature/prompt events delegation | Go event bus + in-process registry; no Pi Component in delegation entry renderer | layer-1 cases | mapped; PARTIAL renderer proof pending |
| G9 | `extensions/herdr/index.ts` | `herdr:blocked` on prompt open/close | — | — | approved exclusion (Pigpen ships `components/herdr`); in `port/slices.json` |

## Status

`queued` in `ports/ports.json` (priority 1). This file is the skeleton the port fills in; nothing is
implemented yet. Status moves `porting` at the start of the work and `review` at completion
(never `done`; a reviewer sets that).
