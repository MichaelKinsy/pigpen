# pig-slate

Single-binary Go Piglet fusing [`components/pi-slate`](../../components/pi-slate) (Go port of `pi-slate` 0.4.2 + all 63 themes) with a native PiG D91 frontend (`./frontend`) that renders Slate's full workbench layout:

- **Live Split-Pane Session Sidebar** (when width ≥ 100 & rows ≥ 30 and focused mode is off): session identity, model/thinking, 1/8-block `CONTEXT` bar, `CACHE` hit share, token totals, turns/cost, and workspace path.
- **Transcript & Tool Cards**: `messageLength` windowing, consecutive collapsed tool-card grouping, per-block `Thought for Ns` labels, UI-only turn completion receipts (`Worked for Ns • HH:MM`), and theme-tinted split/unified diffs.
- **Bordered Composer**: inscribed project/branch/model/thinking/context labels, animated progress indicator (`waves`, `dna-helix`, `snake`, `cylon-scanner`), `/theme` live preview across 63 themes, `/prompts`, `/shortcuts`, `/logo`, `/slate`, and `/exit`.
- **Escape Hatch**: set `PIG_SLATE_STOCK_TUI=1` to use PiG's stock ANSI renderer while keeping the fused `pi-slate` extension active.
