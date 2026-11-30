# pig-opencode

An unofficial single-binary fused Go homage to Anomaly's [OpenCode](https://github.com/anomalyco/opencode) v2.4.3 (commit `4e517ca4987fd57daffef1b47dd16c31c165b114`) built on PiG v0.9.0. Not affiliated with or endorsed by Anomaly.

## Highlights

- **Exact 12-tool OpenCode v2.4.3 wire surface**: `edit`, `execute`, `glob`, `grep`, `question`, `read`, `shell`, `skill`, `subagent`, `webfetch`, `websearch`, and `write` — plus `patch` and `todowrite` — with zero PiG built-in tools exposed.
- **Drop-in read-only coexistence**: Reads `~/.config/opencode/opencode.json` (JSONC, v1 `permission` maps & v2 `permissions` arrays, `mcp` servers, and `providers`), project `opencode.json`, `.opencode/agents/`, `.opencode/commands/`, and `AGENTS.md` / `CLAUDE.md` without mutating upstream files.
- **Agents, Modes & Real Subagents**: `build`, `plan`, `explore`, and `general` agents with mode-aware tool permissions, Plan-directory enforcement, and real child-session `subagent` execution via PiG v0.9.0's `CreateAgentSession`.
- **Rich Slash Commands**: `/new`, `/clear`, `/compact`, `/agent`, `/build`, `/plan`, `/models`, `/themes`, `/thinking`, `/sessions`, `/status`, `/diff`, `/find`, `/copy`, `/share`, `/undo`, `/redo`, `/init`, `/help`, `/export`, `/exit`, plus custom `.opencode/commands/`.
- **Native D91 TUI**: OpenCode-inspired terminal UI with all **47** upstream themes, interactive keybinds (`Shift+Tab` agent cycle, `Ctrl+P` command palette, `Ctrl+T` thinking/theme toggle, `Ctrl+X` leader chords, `!` shell mode), streaming tool cards, and collapsible right sidebar.
- **Single fused binary**: Zero third-party Go dependencies beyond stdlib and `github.com/MichaelKinsy/PiG/extensions/sdk v0.9.0`.

See [`PARITY.md`](./PARITY.md) for the detailed parity matrix against OpenCode v2.4.3.
