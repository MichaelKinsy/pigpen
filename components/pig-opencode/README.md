# pig-opencode Component

Single fused Go PiG v0.9.0 extension porting Anomaly's OpenCode v2.4.3 (`4e517ca4987fd57daffef1b47dd16c31c165b114`) tool surface, drop-in configuration coexistence, real child-session subagents, MCP/provider registration, agent modes, and slash commands.

## Surface

- **Default Wire Tools (12)**: `edit`, `execute`, `glob`, `grep`, `question`, `read`, `shell`, `skill`, `subagent`, `webfetch`, `websearch`, `write` — each matching the exact JSON Schema captured from pinned `opencode` v2.4.3 — plus `patch` and `todowrite`.
- **Drop-In `opencode.json` Coexistence**: Reads user (`~/.config/opencode/opencode.json`) and project (`opencode.json`, `.opencode/`) JSONC configuration, v1/v2 permission rules, instructions (`AGENTS.md`, `CLAUDE.md`), custom agents, custom providers, and MCP server definitions read-only without mutating upstream files.
- **Agents, Modes & Real Subagents**: `build` (default full-access), `plan` (read-only with Plan-directory enforcement), `explore` (read-only codebase search), and `general` (general-purpose subagent) backed by PiG v0.9.0 `CreateAgentSession`, plus custom agents from `.opencode/agents/`.
- **Slash Commands**: `/new`, `/clear`, `/compact`, `/agent`, `/build`, `/plan`, `/models`, `/themes`, `/thinking`, `/sessions`, `/status`, `/diff`, `/find`, `/copy`, `/share`, `/undo`, `/redo`, `/init`, `/help`, `/export`, `/exit`, plus custom commands from `.opencode/commands/`.

## Verification

Validated via `go test ./...`, PiG package/extension validation (`pig package validate`, `pig install --validate-only`), VT100 PTY interactive TUI suites, and dual-lane upstream schema/behavior diffing against pinned `opencode` v2.4.3.
