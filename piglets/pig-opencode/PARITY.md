# pig-opencode Parity Matrix

Pinned upstream reference: `anomalyco/opencode` v1.19.6 (`f4e363c8295fa90a03dddc451882fffe8fbce357`, MIT).

`pig-opencode` is an unofficial Go homage on PiG. Parity is a goal, not a promise.

## Ported Surfaces

| Area | Surface | Status | Notes |
| --- | --- | --- | --- |
| Wire Tools | `bash` | Ported | Exact v1.19.6 JSON Schema (`command`, `timeout`, `workdir`, `description`) |
| Wire Tools | `read` | Ported | Exact v1.19.6 JSON Schema (`filePath`, `offset`, `limit`) |
| Wire Tools | `write` | Ported | Exact v1.19.6 JSON Schema (`content`, `filePath`) |
| Wire Tools | `edit` | Ported | Exact v1.19.6 JSON Schema (`filePath`, `oldString`, `newString`, `replaceAll`) |
| Wire Tools | `glob` | Ported | Exact v1.19.6 JSON Schema (`pattern`, `path`) |
| Wire Tools | `grep` | Ported | Exact v1.19.6 JSON Schema (`pattern`, `path`, `include`) |
| Wire Tools | `webfetch` | Ported | Exact v1.19.6 JSON Schema (`url`, `format`, `timeout`) |
| Wire Tools | `todowrite` | Ported | Exact v1.19.6 JSON Schema (`todos[]`) |
| Wire Tools | `task` | Ported | Exact v1.19.6 JSON Schema (`description`, `prompt`, `subagent_type`, `task_id`, `command`) |
| Wire Tools | `skill` | Ported | Exact v1.19.6 JSON Schema (`name`) |
| Config | `~/.config/opencode/opencode.json` & project `opencode.json` | Ported (read-only) | Drop-in coexistence; never mutates upstream files |
| Instructions | `AGENTS.md`, `CLAUDE.md`, `opencode.json` `instructions` | Ported | Loaded into system prompt via `before_agent_start` |
| Agents & Modes | `build`, `plan`, `explore`, `general`, `.opencode/agents/` | Ported | Mode-aware permissions (read-only enforcement in `plan` / `explore`) |
| Slash Commands | `/new`, `/clear`, `/compact`, `/agent`, `/build`, `/plan`, `/models`, `/themes`, `/sessions`, `/status`, `/share`, `/undo`, `/redo`, `/init`, `/help`, `/export`, `/exit`, `.opencode/commands/` | Ported | Core interactive and custom markdown commands |
| MCP | `opencode.json` `mcp` servers | Host-native | Exposed through PiG's built-in `pig-mcp-adapter` |
| TUI | Native D91 Frontend (`frontend/`) | Ported | OpenCode-inspired layout, themes, streaming tool blocks, status bar, mode indicator |

## Host-Native / PiG-Managed Surfaces

- **Model providers, auth, and streaming transport**: Handled by PiG core (`pig` provider registry & auth store).
- **Session persistence & compaction runtime**: Handled by PiG session store.
- **Extension/skill discovery**: Handled by PiG (`discovery: { extensions: [user, workspace], skills: [user, workspace] }`).

## Out-of-Scope Surfaces

- **OpenCode HTTP server (`opencode serve`) & REST/SSE API**: Not ported; `pig-opencode` is a single-binary CLI/TUI Piglet.
- **Web UI (`packages/app`) & Desktop app (`packages/desktop` / Electron/Tauri)**: Not ported.
- **Cloud/SQLite session sync & hosted share service**: `/share` exports locally; no remote sync server.
- **LSP daemon & tree-sitter native bindings**: Not bundled to keep zero third-party Go dependencies and cross-OS single-binary builds.
