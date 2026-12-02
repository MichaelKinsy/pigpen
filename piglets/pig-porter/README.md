# Pigpen porter (`pig-porter`)

`pig-porter` is Pigpen's multi-agent porting & parity verification Piglet. It **extends**
[`pig-extension-porter`](../pig-extension-porter/README.md) (inheriting Pi TS → Go extension
equivalence via `pigeq`) and adds [`components/pig-porter`](../../components/pig-porter/README.md):

- **Hermetic Sandbox & Refusing Proxy**: 0 external network attempts, 0 leaked process groups.
- **Dual-Protocol Mock LLM**: deterministic loopback OpenAI **and** Anthropic APIs (parent, child subagents, and ephemeral `<composer-prediction>` routing).
- **Drop-In Coexistence Contract Runner**: verifies read-only upstream config/session compatibility (`~/.omp`, `~/.hermes`, `~/.copilot`, `~/.codex`, `~/.claude`) with pre/post SHA256 immutability guarantees.
- **Interactive Tern Visual & DOM Gate**: drives real headless `tern serve` past animations and checks computed `opacity`/geometry, `0` stylesheet errors, and interactive keystrokes/actions.
- **Interactive PTY + VT100 2D Cell-Grid Channel**: zero-cgo POSIX PTY driver with full VT100/ANSI/truecolor virtual terminal grid, spatial row-ordering checks (`above`), and live `TIOCSWINSZ`+`SIGWINCH` resize testing.
- **Dual-Lane Upstream-vs-Port Differential Engine**: runs identical scripted turns against both pinned upstream binaries and compiled Piglets, comparing advertised tools, JSON schemas, workspace files byte-for-byte, tool results, and 0 port network egress.
- **Classified 0-Stale Allowlists, Derived PortMaps & Pinned Upstream Reference Cache**: `porter_verify`, `porter_allowlist`, `porter_pin`, `porter_diff_upstream`, `porter_portmap`, and the `pigpen-porter-verify` porting playbook skill.

## CLI (`porter`) & Dogfooding

```sh
cd components/pig-porter/extensions/pig-porter/cmd/porter
go build -o /tmp/porter .
/tmp/porter verify --suite ../../../../suites/oh-my-pig.json --bin ~/.local/bin/oh-my-pig
/tmp/porter verify --suite ../../../../suites/pig-hermes.json --bin ~/.local/bin/pig-hermes
/tmp/porter verify --suite ../../../../suites/oh-my-hermes.json --bin ~/.local/bin/oh-my-hermes-pig
```

## Why it extends `pig-extension-porter`

It keeps one copy of `extension-equivalence` and `extension-port` via PiG's `extends` field,
while adding `components/pig-porter` (`porter_*` tools + `pigpen-porter-verify` skill) for full
coding-agent Piglet ports (`oh-my-pig`, `pig-hermes`, `copiglet`, `codex`, `claude-code`).

```sh
npm ci --ignore-scripts
npm run stage
pig piglet validate dist/staged/piglets/pig-porter/piglet.yaml
pig --piglet dist/staged/piglets/pig-porter/piglet.yaml
```

Staging copies the shared Packages into the base Piglet's generated tree and leaves the
`extends` path (`../pig-extension-porter/piglet.yaml`) valid, because both Piglets are
staged as siblings. Do not run the authored manifests directly, edit staged copies, or
commit `dist/`.

## Status

Source only, no published release. Original composition: [MIT](../../LICENSE).
