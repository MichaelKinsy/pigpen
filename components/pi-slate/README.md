# pi-slate (Go port for PiG)

A native Go port of [pi-slate](https://github.com/GaganSD/coding-agent-toolkit/tree/main/pi-slate) (`v0.4.2`, commit `358d243e18e078334d561f71de2be03c30dc78a1`) by Gagan Devagiri for **PiG 0.8.0**, with zero Node.js dependencies and full Piglet binary fusion support.

## What's Included

- **63 Themes (`themes/*.json`)**: Catppuccin (Latte, Frappé, Macchiato, Mocha — 15–16 accent styles each), `tokyo-night`, and `black-metal`, exposed via `pi.themes` and previewable live via `/theme`.
- **Independent Surfaces (`pi-slate.json`)**: `header`, `footer`, `editor`, `sidebar`, `tool-cards`, `transcript` (fresh default: `["editor", "sidebar", "tool-cards"]`).
- **Commands**:
  - `/slate` — settings menu & subcommands (`diagnostics`, `surfaces`, `density`, `footer`, `width`, `focused`, `pid`, `effort-border`, `progress`, `message-length`, `theme`, `sidebar`, `bug`) with argument completions.
  - `/theme` — live-preview 2-column theme & palette picker.
  - `/logo [original|minimal]` — switch between the stock 4×2 half-block brand mark and classic white Pi mark.
  - `/prompts` — searchable prompt template picker overlay that inserts into the composer.
  - `/shortcuts` — configure keyboard shortcuts persisted to `pi-slate.json`.
  - `/exit` — clean shutdown alias.
- **UI & Renderers**:
  - Compact 3-row workspace header (`SlateHeader`).
  - Bordered composer chrome (`SlateComposer`) with inscribed project/branch/model/thinking/context labels, optional effort border color, Ctrl+A/C/Esc+Esc selection ergonomics, and 4 deterministic working animations (`waves`, `dna-helix`, `snake`, `cylon-scanner`).
  - Claude Code tool card style (`ToolRenderer`) with split/unified theme-tinted diff cards + word-level emphasis for `edit`/`write` and `ReadGrouper`.
  - GitHub alert callout Markdown transformer (`[!NOTE]`, `[!TIP]`, `[!IMPORTANT]`, `[!WARNING]`, `[!CAUTION]`) on assistant messages.
  - Sidebar session telemetry overlay (`/slate sidebar`) plus full native split-pane sidebar, transcript windowing, tool-card grouping, and turn receipts in the fused `pig-slate` Piglet (`piglets/pig-slate`).
