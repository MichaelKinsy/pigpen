# pig-opencode

An unofficial single-binary fused Go homage to Anomaly's [OpenCode](https://github.com/anomalyco/opencode) v1.19.6 (commit `f4e363c8295fa90a03dddc451882fffe8fbce357`) built on PiG. Not affiliated with or endorsed by Anomaly.

## Highlights

- **Exact 10-tool OpenCode wire surface**: `bash`, `read`, `write`, `edit`, `glob`, `grep`, `webfetch`, `todowrite`, `task`, and `skill` — with zero PiG built-in tools exposed.
- **Drop-in read-only coexistence**: Reads `~/.config/opencode/opencode.json`, project `opencode.json`, `.opencode/agents/`, `.opencode/commands/`, and `AGENTS.md` / `CLAUDE.md` without mutating upstream files.
- **Agents & Modes**: `build`, `plan`, `explore`, and `general` agents with mode-aware tool permissions and system prompt assembly.
- **Native D91 TUI**: OpenCode-inspired terminal UI with dark/light themes, agent mode badge, streaming tool panels, and slash command palette.
- **Single fused binary**: Zero third-party Go dependencies beyond stdlib and `github.com/MichaelKinsy/PiG/extensions/sdk v0.8.0`.

See [`PARITY.md`](./PARITY.md) for the detailed parity matrix against OpenCode v1.19.6.
