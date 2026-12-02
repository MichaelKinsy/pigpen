# pig-porter

Multi-agent porting & parity verification engine for PiG Piglets (`oh-my-pig`, `pig-hermes`, `copiglet`, `codex`, `claude-code`).

Zero third-party Go modules, zero cgo, cross-OS (`darwin`, `linux`, `windows`). Exposes both the standalone `porter` CLI (`cmd/porter`) and five PiG extension tools (`porter_verify`, `porter_allowlist`, `porter_pin`, `porter_diff_upstream`, `porter_portmap`) from the exact same Go core.

## Capabilities

1. **Hermetic Sandbox & Refusing Proxy (`internal/sandbox`)**: isolates `HOME`, `PIG_HOME`, `PIG_CODING_AGENT_DIR`, `TMPDIR`, strips known credential and host environment variables (API keys, `CLAUDE_`, `CODEX_`, `NPM_`, `OMP_`, `PI_`, `PIG_`, `HERMES_`, `OMH_`, `AWS_`, `GH_`, `SSH_`, proxies), blocks all non-loopback egress via an in-process refusing HTTP/CONNECT proxy (`0` network attempts), kills child process groups cleanly on timeout, and detects leaked tagged PIDs on Unix (reports unavailable on Windows).
2. **Dual-Protocol Deterministic Mock LLM (`internal/mockllm`)**: serves both **OpenAI Chat Completions** (`/v1/chat/completions`) and **Anthropic Messages** (`/v1/messages`) over loopback (streaming SSE & JSON, tool calls, thinking, error injection), with smart routing for parent turns, child subagent turns, and ephemeral `<composer-prediction>` side turns.
3. **Drop-In Coexistence Contract Runner (`internal/runner/dropin.go`)**: seeds upstream configs/sessions (`~/.omp`, `~/.hermes`, `~/.copilot`, `~/.codex`, `~/.claude`), hashes every upstream file before and after execution to guarantee byte-identical read-only behavior, and asserts PiG-wins precedence + non-fatal handling of malformed upstream configs.
4. **Interactive Tern Visual & DOM Gate (`internal/tern`)**: drives real headless `tern serve` (dark/light themes, post-animation waits without `sf-still`), checks computed `opacity` and bounding boxes in `<shot>.layout.json`, checks `0` Tern stylesheet errors, and executes live `type`/`key`/`click`/`shot`/`wait_tsp`/`wait_turn` steps.
5. **Classified Monotonic 0-Stale Allowlists (`internal/allowlist`)**: enforces strict diff classes (`ON_PURPOSE`, `HOST`, `LISTED`, `TIMING`, `PORT_EXTRA`, `UPSTREAM_ARTIFACT`), verifies every `refFile` + `refTerms` citation on disk, and fails on zero-hit stale entries.
6. **Pinned Upstream Reference Cache (`internal/pin`)**: copies and SHA256-pins reference upstream binaries outside auto-updating caches (e.g. Tern's `omp/versions/`) and diffs CLI surfaces across upstream versions.

## Quick Start

```sh
# Build the standalone CLI (cmd/porter is its own Go module)
cd components/pig-porter/extensions/pig-porter/cmd/porter
go build -o /tmp/porter .

# Run a declarative suite against a compiled Piglet binary
/tmp/porter verify --suite ../../../../suites/oh-my-pig.json --bin ~/.local/bin/oh-my-pig

# Pin an upstream reference binary outside auto-updating caches
/tmp/porter pin --name omp --version 19.3.0 --src "$HOME/Library/Application Support/Tern/omp/versions/19.3.0"
```
