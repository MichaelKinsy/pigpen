# Port record: pi-slate

| Input | Identity |
|---|---|
| Original | `pi-slate` 0.4.2 by Gagan Devagiri, https://github.com/GaganSD/coding-agent-toolkit (path `pi-slate`), commit `358d243e18e078334d561f71de2be03c30dc78a1` (MIT, `port/oracle/LICENSE`). |
| Target | PiG `0.8.0` (upstream Pi `1.6.0`), Go `1.26`+, `github.com/MichaelKinsy/PiG/extensions/sdk v0.8.0`. |
| Artifacts | Package `components/pi-slate` (`@pi-in-go/pigpen-pi-slate`: Go extension + 63 verbatim theme JSONs) and fused Piglet `piglets/pig-slate` (native PiG D91 `slots.frontend` split-sidebar workbench). |

## Architecture & Surface Mapping

Upstream `pi-slate` owns 6 independent opt-in surfaces (`header`, `footer`, `editor`, `sidebar`, `tool-cards`, `transcript`; fresh default `["editor", "sidebar", "tool-cards"]`). Four features in the TypeScript original mutate Pi's in-process TUI object graph (`tui.layoutRoot` via `SidebarSplit`, `chatContainer.render`/`addChild`, `tool-style` `next()` wrapping, and in-process `Component` exchange on `pi.events`).

This port splits cleanly along PiG's public extension + frontend contracts with zero Node.js runtime or private imports:

| Upstream module(s) | Go implementation | Notes |
|---|---|---|
| `surfaces.ts`, `index.ts` config | `extensions/pi-slate/config.go` | Atomic `pi-slate.json` read/write, legacy `footer` mirroring, malformed-file preservation. |
| `layout.ts`, `sidebar-layout.ts` | `extensions/pi-slate/layout.go` | Full `/slate` & `/logo` arg parsing, argument completions, sidebar width/clamping math, compact token/cost/duration formatting. |
| `working-wave.ts`, `working-helix.ts`, `working-snake.ts`, `working-cylon.ts`, `working-words.ts`, `thinking-fold.ts` | `extensions/pi-slate/working.go` | All 4 deterministic animations (`waves`, `dna-helix`, `snake`, `cylon-scanner`) + working word cycle and live thinking timer formatting. |
| `themes.ts`, `catppuccin.ts`, `theme-palette.ts`, `themes/*.json` | `extensions/pi-slate/themes.go` + `themes/*.json` | All 63 theme JSONs shipped verbatim via `pi.themes`, Catppuccin palette catalog, `MixHex`, and theme-derived `DiffColors`. |
| `header.ts`, `callouts.ts` | `extensions/pi-slate/header_callouts.go` | 4×2 half-block Pi logo (`minimal` and `original`), 3-row `SlateHeader`, and GitHub alert callout `MarkdownTransformer` (`[!NOTE]`..`[!CAUTION]`, fenced blocks untouched). |
| `diff.ts`, `diff-config.ts`, `diff-renderer.ts`, `tool-style.ts`, `read-group.ts` | `extensions/pi-slate/diff_tools.go` | Split/unified theme-tinted `DiffCard` with word-level emphasis, self-contained Claude Code `ToolRenderer` (avoiding PiG D89 `next()` nil-callback gap), and `ReadGrouper`. |
| `composer.ts`, `composer-selection.ts`, `theme-selector.ts`, `prompts.ts`, `diagnostics.ts`, `sidebar-inspector.ts`, `sidebar-data.ts` | `extensions/pi-slate/composer_ui.go` | `SlateComposer` (`sdk.EditorComponent` + `EditorStatusEmbedder`, Ctrl+A/C/Esc+Esc), 2-column live-preview `/theme` picker, `/prompts` filter overlay, `TextInspector`, `Diagnostics`, and `/slate sidebar` telemetry dashboard. |
| `index.ts`, `exit.ts`, `bug.ts` | `extensions/pi-slate/extension.go` | `/slate`, `/theme`, `/logo`, `/prompts`, `/shortcuts`, `/exit`, user-configured shortcuts, lifecycle hooks, and `OnThemeChange`. |
| `sidebar-split.ts`, `sidebar.ts`, `chat-surface.ts`, `tool-groups.ts`, `thinking-label.ts`, `turn-completion.ts` | `piglets/pig-slate/frontend/frontend.go` | Native PiG D91 `slots.frontend` providing live right-hand split-pane session sidebar (1/8-block `CONTEXT` bar, `CACHE` hit %, turns/cost, model/thinking), `messageLength` transcript windowing, consecutive collapsed tool-card grouping, per-block `Thought for Ns` duration labels, UI-only turn completion receipts (`Worked for Ns • HH:MM`), and automatic narrow-viewport collapse (`<100 cols` or `<30 rows`). Set `PIG_SLATE_STOCK_TUI=1` to fall back to stock ANSI rendering. |

## Verification

- `GOOS={darwin,linux,windows} go vet ./...` clean across both `components/pi-slate/extensions/pi-slate` and `piglets/pig-slate/frontend`.
- `go test -race -count=1 ./...`: 11/11 tests pass across both Go modules (config, arg parser/completions, all 4 animations, 63 theme files, header/callouts, split/unified diff cards, read grouper, theme/prompt/inspector overlays, and D91 split-sidebar frontend).
- `npm run check` and `npm test`: all repository quality, npm-package, Go-only, ports-list, and layout checks pass.
- `npm run build:piglet -- pig-slate`: fuses standalone single binary with zero third-party Go modules.
- Live `porter verify --suite components/pi-slate/port/pig-slate-suite.json --bin ~/.local/bin/pig-slate`: 3/3 PASS (`dropin`, `e2e`, and 120×36 → 80×24 live VT100 PTY split-sidebar + resize + `/exit`, 0 external network attempts, 0 leaked PIDs).
