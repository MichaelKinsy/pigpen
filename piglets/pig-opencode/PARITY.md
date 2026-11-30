# pig-opencode Parity Matrix

Pinned upstream reference: `anomalyco/opencode` v2.4.3 (`4e517ca4987fd57daffef1b47dd16c31c165b114`, MIT) on PiG v0.9.0.

`pig-opencode` is an unofficial Go homage on PiG. Parity is a goal, not a promise.

## Ported Surfaces

| Area | Surface | Status | Notes |
| --- | --- | --- | --- |
| Wire Tools (Default 12) | `edit` | Ported | Exact v2.4.3 JSON Schema (`path`, `oldString`, `newString`, `replaceAll`) |
| Wire Tools (Default 12) | `execute` | Ported | Exact v2.4.3 Code Mode JSON Schema (`code`) |
| Wire Tools (Default 12) | `glob` | Ported | Exact v2.4.3 JSON Schema (`pattern`, `path`, `hidden`, `limit`) |
| Wire Tools (Default 12) | `grep` | Ported | Exact v2.4.3 JSON Schema (`pattern`, `path`, `include`, `literal`, `caseSensitive`) |
| Wire Tools (Default 12) | `question` | Ported | Exact v2.4.3 JSON Schema (`questions[]`) via PiG v0.9.0 `ui_form` |
| Wire Tools (Default 12) | `read` | Ported | Exact v2.4.3 JSON Schema (`path`, `offset`, `limit`) incl. negative offset |
| Wire Tools (Default 12) | `shell` | Ported | Exact v2.4.3 JSON Schema (`command`, `timeout`, `workdir`, `description`) |
| Wire Tools (Default 12) | `skill` | Ported | Exact v2.4.3 JSON Schema (`id`) |
| Wire Tools (Default 12) | `subagent` | Ported | Exact v2.4.3 JSON Schema (`agent`, `description`, `prompt`) backed by real `CreateAgentSession` |
| Wire Tools (Default 12) | `webfetch` | Ported | Exact v2.4.3 JSON Schema (`url`, `format`, `timeout`) |
| Wire Tools (Default 12) | `websearch` | Ported | Exact v2.4.3 JSON Schema (`query`, `numResults`, `type`, `livecrawl`, `contextMaxCharacters`) |
| Wire Tools (Default 12) | `write` | Ported | Exact v2.4.3 JSON Schema (`path`, `content`) |
| Wire Tools (Extra) | `patch`, `todowrite` | Ported | Unified multi-file patch application and session todo tracking |
| Config & Permissions | `~/.config/opencode/opencode.json` & project `opencode.json` | Ported (read-only) | JSONC support, v2 `permissions` array + v1 `permission` map, never mutates upstream files |
| MCP & Providers | `opencode.json` `mcp` & `providers` | Ported / Host-native | Registered into PiG v0.9.0 MCP (`pig-mcp-adapter`) and model registry |
| Instructions | `AGENTS.md`, `CLAUDE.md`, `opencode.json` `instructions` | Ported | Loaded into system prompt via `before_agent_start` |
| Agents & Modes | `build`, `plan`, `explore`, `general`, `.opencode/agents/` | Ported | Mode-aware permissions, Plan-directory enforcement, real child-session subagents |
| Slash Commands | `/new`, `/clear`, `/compact`, `/agent`, `/build`, `/plan`, `/models`, `/themes`, `/thinking`, `/sessions`, `/status`, `/diff`, `/find`, `/copy`, `/share`, `/undo`, `/redo`, `/init`, `/help`, `/export`, `/exit`, `.opencode/commands/` | Ported | Real interactive execution: file-snapshot undo/redo, clipboard copy, markdown export, session search & switching |
| Themes | All 47 upstream OpenCode themes | Ported | Full dark/light palette parity including `opencode`, `cyberdream`, `modus`, `tokyonight`, `catppuccin`, `gruvbox`, `nord`, etc. |
| TUI & Keybinds | Native D91 Frontend (`frontend/`) | Ported | `Shift+Tab` agent cycle, `Ctrl+P` command palette, `Ctrl+T` toggle, `Ctrl+X` leader chords (`b` sidebar, etc.), `!` shell mode, streaming tool cards |

## Host-Native / PiG-Managed Surfaces

- **Model providers, auth, and streaming transport**: Handled by PiG v0.9.0 core (`pig` provider registry & auth store), augmented by `opencode.json` `providers` registration.
- **Session persistence, child sessions, & compaction runtime**: Handled by PiG v0.9.0 session store and `CreateAgentSession`.
- **Extension/skill discovery**: Handled by PiG (`discovery: { extensions: [user, workspace], skills: [user, workspace] }`).

## Out-of-Scope Surfaces

- **OpenCode HTTP server (`opencode serve`) & REST/SSE API**: Not ported; `pig-opencode` is a single-binary CLI/TUI Piglet.
- **Web UI (`packages/app`) & Desktop app (`packages/desktop` / Electron/Tauri)**: Not ported.
- **Cloud/SQLite session sync & hosted share service**: `/share` and `/export` write locally; no remote sync server.
- **LSP daemon & tree-sitter native bindings**: Not bundled to keep zero third-party Go dependencies and cross-OS single-binary builds.
