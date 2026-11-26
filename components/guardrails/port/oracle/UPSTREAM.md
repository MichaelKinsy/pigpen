# Upstream oracle

- Package: `@aliou/pi-guardrails` 0.24.0
- Repository: https://github.com/aliou/pi-guardrails
- Author: aliou
- Pinned full commit: `d7fa041445c1bb9d9d5cd1519aee36ebb4858970` (git HEAD at inventory time, 2026-11-18)
- License: **MIT per `package.json` only**. The repository has **no LICENSE file** at the pinned
  commit (verified). The owner explicitly approved vendoring these sources on 2026-11-18; keep this
  note with the attribution in `CREDITS.md` and `provenance.json`.
- Vendored byte-for-byte with `git archive <pin> extensions src tests package.json pnpm-lock.yaml vitest.config.ts tsconfig.json schema.json`;
  nothing in this directory is compiled into the Go port.
- Install for the oracle lane: `pnpm install --frozen-lockfile` (Node 24, peers as named in the root
  `package.json`), with an npm cache outside the isolated HOME; the oracle lane needs Linux/macOS
  (Windows is unsupported for `pigeq record/run`), parked in this session by owner decision.
