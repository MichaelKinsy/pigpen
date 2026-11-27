# pigpen-guardrails (Go port)

Three Go extensions for PiG, ported from `@aliou/pi-guardrails` 0.24.0 (see [CREDITS.md](CREDITS.md)) with the
[extension porting Skill](../extension-port/README.md). No Node runtime, and no LLM in any decision: every answer comes
from a rule.

| Extension | What it guards |
| --- | --- |
| `guardrails` | File-protection **policies** (`noAccess`, `readOnly`), the feature registry, and the `/guardrails:` onboarding, settings and examples commands |
| `path-access` | Tool calls that reach **outside the working directory**, with once / for-this-session / always grants |
| `permission-gate` | **Dangerous bash commands**, matched by the built-in matchers or your own patterns, with a confirmation prompt |

They share one config file and one rule engine (the Package's root Go module). Install any subset; the extensions read the
same scopes and the same `features` switches.

```sh
pig install ./components/guardrails
```

## Use

The config lives at `<agent dir>/extensions/guardrails.json` (global) and `<cwd>/.pig/extensions/guardrails.json`
(project, read only when the project is trusted). The agent directory is the one the session runs with: the port reads it
from the host, then falls back outside a host to PiG's own rule (`PIG_CODING_AGENT_DIR`, then `PIG_HOME`, else
`~/.pig/agent`).

```json
{
  "enabled": true,
  "features": { "policies": true, "pathAccess": true, "permissionGate": true },
  "policies": {
    "rules": [
      {
        "id": "secrets",
        "name": "Secret env files",
        "patterns": [{ "pattern": ".env" }, { "pattern": ".env.*" }],
        "allowedPatterns": [{ "pattern": ".env.example" }],
        "protection": "noAccess",
        "onlyIfExists": true
      }
    ]
  },
  "pathAccess": { "mode": "ask", "alwaysScope": "local" },
  "permissionGate": { "requireConfirmation": true, "useBuiltinMatchers": true }
}
```

`/guardrails:settings` edits the scopes, `/guardrails:examples` applies a preset, and `/guardrails:onboarding` writes the
first config.

## What is ported

- **Policies.** Pattern matching (`*`, `?`, `**`, regex, case handling), the three protection levels, policy ranking and
  the cwd-relative target forms a rule is judged against (`respectCwd`, `onlyIfExists`, unresolved targets), and the
  block messages.
- **Path access.** The plausibility filter that keeps a flag or a bare word from reading as a path, the bash AST walk
  (subshells, brace groups, `cd` following, here-documents, redirections), the read/write direction, the three modes
  (`block`, `ask`, `allow`), the grant scopes (`memory`, `local`, `global`), and the always/once prompt.
- **Permission gate.** The built-in dangerous-command matchers, your own patterns (literal and regex), the auto-deny and
  allowed-pattern lists, `requireConfirmation`, and the `once` / `session` / `deny` / `stop` answers.
- **Delegation.** A decision delegate can answer a gate or path prompt instead of the user, with a timeout and a
  progress widget; the decision is recorded as a session entry.
- **Config.** The scopes, the deep merge, the rules a plain merge cannot express (dedupe, union, scope priority), and the
  migrations that carry an older file forward.

**Not ported, and diverging rather than refused:**

- the `@aliou/pi-utils-settings` panel and wizard layout: the three commands are PiG-native dialogs. The behaviour is
  kept — the scope written, the untrusted-local notice, the no-save guarantee and the preset merging — but not the
  panel's layout;
- the Pi TUI entry component behind a delegated-decision entry: PiG entry renderers return lines and the host owns
  expansion, so there is no click handler and no mouse handling to port;
- the `herdr` sub-extension: Pigpen ships `components/herdr`, which covers the same adapter;
- dead code the original still carries: the `006` and `007` config migrations.

Three parse-level divergences follow from using `mvdan.cc/sh/v3` where upstream uses `@aliou/sh` (locale strings,
structured heredocs, and a word-part type Go cannot express); each is pinned by a named test. See
[port/PORT.md](port/PORT.md).

## Layout

The Package root is the shared Go module. Each extension is its own module beside it, with a `go.work` that names the
library by relative path — PiG's resolver reads it and supplies the substitution at build time.

```
components/guardrails/          the shared module: matching, shell, config, the gates, the prompts
  extensions/guardrails/        the policies extension and its commands
  extensions/path-access/       the outside-cwd gate
  extensions/permission-gate/   the dangerous-command gate
  port/                         the pinned original, the ledger, PORT.md
```
