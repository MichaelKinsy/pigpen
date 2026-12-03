---
name: pigpen-porter-verify
description: Multi-agent Piglet porting & parity verification playbook. Use when porting a coding agent or CLI (omp, hermes, copilot, codex, claude-code) to a PiG Piglet, running real-binary drop-in coexistence checks, interactive Tern visual/DOM gates, classified 0-stale allowlists, or pinning upstream reference binaries.
---

# Pigpen Multi-Agent Porting & Parity Playbook (`pig-porter`)

Use this workflow whenever porting a coding agent or interactive CLI/TUI to a PiG Piglet (`oh-my-pig`, `pig-hermes`, `copiglet`, `codex`, `claude-code`).

## 1. Hard Invariants

1. **Never rely on fake-host unit tests alone.** Every ported tool, slash command, mode, setting, and UI component must be verified through the **compiled Piglet binary** against a deterministic loopback mock LLM (`openai` or `anthropic`) with a refusing HTTP proxy (`0` external network attempts) and process-group leak check (`0` leaked PIDs).
2. **Enforce read-only drop-in coexistence.** When a Piglet reads upstream config/session directories (`~/.omp`, `~/.hermes`, `~/.copilot`, `~/.codex`, `~/.claude`):
   - Upstream files load read-only as a fallback below PiG's own files (PiG wins on conflict).
   - Malformed upstream files warn non-fatally and never block startup or `/save`.
   - Every seeded upstream file is SHA256-hashed before and after execution and MUST stay byte-identical.
3. **Verify what the user's eyes see, not just wire JSON.** Run `ternSuites` inside real headless `tern serve` (both dark and light themes, **without** `sf-still`, sleeping past intro clocks such as Tern 0.9.37's 0.6s splash shader) and assert computed `opacity`, bounding boxes, `0` stylesheet errors, and interactive keystrokes/clicks.
4. **Classified, cited, 0-stale allowlists.** Every accepted parity diff must carry a strict class (`ON_PURPOSE`, `HOST`, `LISTED`, `TIMING`, `PORT_EXTRA`, `UPSTREAM_ARTIFACT`) and a verified `refFile` + `refTerms` citation in `UPSTREAM.md`. Zero-hit non-optional allowlist entries fail CI so parity converges monotonically.
5. **Pin reference upstream binaries outside auto-updating caches.** Run `porter pin` (or `porter_pin`) before starting a port so auto-updaters (e.g. Tern pruning old `omp` versions) cannot break reproducibility.

## 2. Standard Wave Loop

1. **Pin & Scout**: Pin upstream binary (`porter pin`) and inspect upstream source/CLI surface (`porter diff-upstream <old> <new>` when bumping).
2. **Define Declarative Suite (`pig-porter.json`)**:
   - `dropIn[]`: upstream read-only config/session coexistence + pig-wins precedence + malformed upstream tolerance.
   - `scenarios[]`: real-binary E2E scenarios for every new tool, mode, setting, and subagent/callback path.
   - `ternSuites[]`: live `tern serve` visual/DOM/keystroke checks (splash SVG opacity, composer ghost predictions + `Accept`/`N more`, `omp.tray` or native HUD, pickers).
   - `ptySuites[]`: live POSIX PTY + 2D VT100 cell-grid interactive checks (truecolor/SGR, spatial row ordering like FloatBox strictly above composer, `TIOCSWINSZ`+`SIGWINCH` resize, clean exit).
   - `diffSuites[]`: dual-lane side-by-side upstream-vs-port differential verification (shared tools, JSON schema compatibility, byte-identical workspace files, tool results, 0 port egress).
3. **Disjoint Parallel Waves**: Fan out disjoint implementation slices with clear file ownership; skip builds/tests mid-flight.
4. **Integrate & `-race` + Cross-OS `go vet`**: Run `gofmt`, `GOOS={darwin,linux,windows} go vet`, and `go test -race` across all touched packages.
5. **Adversarial Review & Fix**: Audit security (SSRF, operator authority, symlink/lock safety), concurrency (file locks, goroutine/subprocess leaks), and UX regressions; fix every finding.
6. **Single-Binary Gate (`porter verify`)**: Build the fused Piglet binary and run `porter verify --suite <suite.json> --bin <binary>` (or `porter_verify` tool) + `porter allowlist-check`.
7. **Prune & Ship**: Delete stale allowlist entries, update `PARITY.md` from verified tool output, and ship.

## 3. CLI & Extension Tools

| CLI (`porter`) | PiG Tool | Purpose |
|---|---|---|
| `porter verify --suite <file> --bin <exe>` | `porter_verify` | Run full declarative suite (`dropIn` + `scenarios` + `ternSuites` + `ptySuites` + `diffSuites` + allowlist citation check) against a compiled Piglet binary. |
| `porter allowlist-check --file <file> --repo <dir>` | `porter_allowlist` | Validate allowlist schema, regexes, and `refFile`/`refTerms` citations (fail on dead refs). |
| `porter pin --name <n> --version <v> --src <exe>` | `porter_pin` | Copy & SHA256-pin an upstream reference binary into `~/.local/share/pig-porter/refs/`. |
| `porter refs` | `porter_pin` (`action: "list"`) | List and verify SHA256 integrity of pinned upstream binaries. |
| `porter diff-upstream --old <exe> --new <exe>` | `porter_diff_upstream` | Diff deterministic CLI/help probes between two upstream versions. |
| `porter portmap --file <portmap.json> --suite <suite.json> --repo <dir>` | `porter_portmap` | Verify derived completeness portmap against upstream inventory, Go AST symbols/tests, suite proof cases, and shrink-only gap baseline. |
| `porter audit --repo <dir>` | `porter_audit` | Run 14 compiler-grade Go AST static invariant passes (`FUSE001`, `TERM001-004`, `INPUT001-002`, `FS001`, `PROC001-002`, `PROMPT001`, `RPC001`, `TRUST001`, `NOCOLOR001`). Fails on any P0/P1. |
| `porter extract --src <dir> --write-inventory <inv.json> --write-portmap <pm.json>` | `porter_extract` | Deterministically extract upstream Pi extension/agent surfaces (tools, commands, shortcuts, events, flags, config, UI, themes, modules) into `inventory.json` and a starter `portmap.json`. |
