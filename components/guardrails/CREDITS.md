# Credits

`extensions/guardrails`, `extensions/path-access` and `extensions/permission-gate` are a Go port of
**@aliou/pi-guardrails** 0.24.0, https://github.com/aliou/pi-guardrails, by **aliou**.

- License: MIT, as the original's `package.json` declares. The upstream repository ships no `LICENSE` file, so the
  text in [`LICENSE`](LICENSE) is the standard MIT text with both copyright lines: the original's author and this port's.
- Commit: `d7fa041445c1bb9d9d5cd1519aee36ebb4858970` of aliou/pi-guardrails (the 0.24.0 release commit).
- The original is kept unmodified at [`port/oracle/`](port/oracle) as the equivalence oracle; `port/oracle/UPSTREAM.md`
  is a note added by this Package.

The Go code, the scenarios and the tests were written for this Package by Michael Kinsy. Wording, rule semantics
(protection levels, policy ranking, plausibility, the shell-path extraction, the grant scopes, the prompt text) and
behaviour follow the original; none of the original is modified, and the port is a separate implementation. What is
deliberately not ported is listed in [port/PORT.md](port/PORT.md).

## Third-party Go modules

- [`mvdan.cc/sh/v3`](https://github.com/mvdan/sh) v3.14.1, **BSD-3-Clause**, is the bash parser behind the shell-path
  extraction and the dangerous-command matching. Upstream uses `@aliou/sh`; the AST this port walks is `mvdan.cc/sh`'s,
  so the three named parse-level divergences in [port/PORT.md](port/PORT.md) follow from that swap.
