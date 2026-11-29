# Credits

`extensions/pi-slate` and `themes/*.json` are a Go port of **pi-slate** 0.4.2,
https://github.com/GaganSD/coding-agent-toolkit (path `pi-slate`), by **Gagan Devagiri**.

- License: **MIT** ([LICENSE](LICENSE), verbatim upstream notice in [port/oracle/LICENSE](port/oracle/LICENSE)).
- Pinned commit: `358d243e18e078334d561f71de2be03c30dc78a1` (`pi-slate` v0.4.2).
- The 63 theme JSON files under `themes/` (Catppuccin Latte/Frappé/Macchiato/Mocha across all styles, `tokyo-night`, and `black-metal`) are shipped verbatim from the pinned upstream commit.
- The Go extension (`extensions/pi-slate`) and the companion `pig-slate` native frontend slot (`piglets/pig-slate/frontend`) were written in Go for PiG v0.8.0 by Michael Kinsy, preserving pi-slate's settings schema (`pi-slate.json`), surfaces, commands, animations, header, callouts, diff cards, Claude Code tool style, theme picker, prompt picker, and sidebar layout.
