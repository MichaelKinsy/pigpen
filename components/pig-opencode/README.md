# pig-opencode Component

Single fused Go PiG extension porting Anomaly's OpenCode v1.19.6 (`f4e363c8295fa90a03dddc451882fffe8fbce357`) tool surface, drop-in configuration coexistence, agent modes, and slash commands.

## Surface

- **Wire Tools (10)**: `bash`, `read`, `write`, `edit`, `glob`, `grep`, `webfetch`, `todowrite`, `task`, `skill` — each matching the exact JSON Schema captured from pinned `opencode` v1.19.6.
- **Drop-In `opencode.json` Coexistence**: Reads user (`~/.config/opencode/opencode.json`) and project (`opencode.json`, `.opencode/`) configuration, instructions (`AGENTS.md`, `CLAUDE.md`), custom agents, and MCP server definitions read-only without mutating upstream files.
- **Agents & Modes**: `build` (default full-access), `plan` (read-only planning), `explore` (read-only codebase search), and `general` (general-purpose subagent), plus custom agents from `.opencode/agents/`.
- **Slash Commands**: `/new`, `/clear`, `/compact`, `/agent`, `/build`, `/plan`, `/models`, `/themes`, `/sessions`, `/status`, `/share`, `/undo`, `/redo`, `/init`, `/help`, `/export`, `/exit`, plus custom commands from `.opencode/commands/`.

## Verification

Validated via `go test ./...`, PiG package/extension validation (`pig package validate`, `pig install --validate-only`), and dual-lane upstream schema/behavior diffing against pinned `opencode` v1.19.6.
