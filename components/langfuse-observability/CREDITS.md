# Credits

`extensions/langfuse-observability` is a Go port of **@langfuse/pi-observability-plugin**,
https://github.com/langfuse/pi-observability-plugin, by **Langfuse GmbH**
(MIT, Copyright (c) 2026 Langfuse GmbH).

- Original: `src/index.ts` of `@langfuse/pi-observability-plugin` v0.1.2.
- Revision: commit `801108fac709ee5e72aa57b5a03ab4bfb1d2195b`.
- Proof bundle: [`proof/inventory.json`](proof/inventory.json), [`proof/portmap.json`](proof/portmap.json),
  [`proof/gap-baseline.txt`](proof/gap-baseline.txt), and [`proof/PARITY.md`](proof/PARITY.md).

The Go implementation, pure-stdlib OTLP/HTTP JSON trace exporter, and unit tests were written
for this package by Michael Kinsy. All 12 lifecycle event hooks and payload/redaction/usage
helpers follow the upstream plugin's semantics.
