# Langfuse Observability for PiG

Go port of [`@langfuse/pi-observability-plugin`](https://github.com/langfuse/pi-observability-plugin)
(`801108fac709ee5e72aa57b5a03ab4bfb1d2195b`, v0.1.2) for PiG.

Traces user prompts, agent turns, model generations (with token usage, reasoning-token
splits, cost breakdowns, and time-to-first-token), tool executions, session compactions,
branch summaries, and subagent parent-trace propagation to Langfuse via a zero-dependency
stdlib OTLP/HTTP JSON exporter (`/api/public/otel/v1/traces`).

## Configuration

Create `<agentDir>/langfuse.json` (for example `~/.pig/agent/langfuse.json`, chmod `600`):

```json
{
  "publicKey": "pk-lf-...",
  "secretKey": "sk-lf-...",
  "baseUrl": "https://cloud.langfuse.com",
  "userId": "your-user-id",
  "environment": "development",
  "release": "0.1.2"
}
```

Or configure via environment variables (which override the file):

| Variable | Description |
| --- | --- |
| `LANGFUSE_PUBLIC_KEY` | Langfuse public key (`pk-lf-...`) |
| `LANGFUSE_SECRET_KEY` | Langfuse secret key (`sk-lf-...`) |
| `LANGFUSE_BASE_URL` / `LANGFUSE_HOST` | Langfuse base URL (default `https://cloud.langfuse.com`) |
| `LANGFUSE_USER_ID` | User ID attached to traces |
| `LANGFUSE_TRACING_ENVIRONMENT` | Environment label (e.g. `production`) |
| `LANGFUSE_RELEASE` | Release label |
| `LANGFUSE_TRACING_ENABLED` | Set to `false` to disable tracing (kill switch) |
| `LANGFUSE_MEDIA_UPLOAD_ENABLED` | Set to `false` or `0` to suppress base64 data URIs |
| `PI_LANGFUSE_MAX_CHARS` | Truncation threshold (default `20000`) |
| `PI_LANGFUSE_DEBUG` | Set to `true` for stderr debug logging |

## Parity Proof

See [`proof/PARITY.md`](proof/PARITY.md) for the verified 100% parity map against upstream.

## License

[MIT](./LICENSE)
