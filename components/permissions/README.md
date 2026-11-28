# pi-permission-system (Go port, partial)

A Go extension for PiG: allow, ask and deny rules for tool calls. A rule names a surface (a tool such as `bash`, `read` or one of
your own) and a wildcard pattern; the last matching rule wins; a call that no rule names falls to the top-level `*` (default
`ask`). A denied call is refused with the reason the rule gives, and a tool that is denied outright is not offered to the model.

It is a port of `@gotgenes/pi-permission-system` 39.0.3 (see [CREDITS.md](CREDITS.md)), made with the
[extension porting Skill](../extension-port/README.md). It needs no Node runtime.

## Use

Put the rules in `<agent dir>/extensions/pi-permission-system/config.json`, in the original's format. The agent
directory is the one the session runs with: the port reads it from the host (`PIG_EXT_HOST_INFO`, the same fact the
original read through the coding-agent's `getAgentDir()`, without which a default-mode PiG session resolves
`~/.pi/agent`, finds no file and asks on every call), and falls back outside a host to PiG's own rule
(`PIG_CODING_AGENT_DIR`, then `PIG_HOME`, `XDG_CONFIG_HOME`, else `~/.pig/agent`; with `PIG_USE_PI_DIRS=1` Pi's
`PI_CODING_AGENT_DIR`, else `~/.pi/agent`):

```json
{
  "yoloMode": false,
  "permission": {
    "*": "ask",
    "path": "allow",
    "external_directory": "allow",
    "bash": {
      "*": "ask",
      "git status": "allow",
      "npm *": { "action": "deny", "reason": "Use pnpm instead" }
    },
    "write": "deny"
  }
}
```

```sh
pig install ./components/permissions
```

## What is ported

The wildcard matcher (`*`, `?`, a trailing ` *` that also matches the bare command, `~` and `$HOME`), rule evaluation and
merging, the config's `permission` map and `yoloMode` (comments and a `$schema` key allowed; a file the original's schema
rejects is not used at all, and a warning says why), the `tool_call` gate for `bash` (simple commands, alone or joined by
`&&`, `||`, `;`, `|` or newlines, each matched on its own; a wrapper such as `sudo`, `env`, `xargs`, `nice`, `eval` or
`sh -c` has its allow floored to **ask** unless its payload provably only reads (`sudo ls` is allowed by the inner
command's rule, `sudo rm x` asks, and the `"bash_unchecked": "allow"` directive grants the floored ask — see Paths
below), while a command that merely runs another one without a wrapper flag — `ssh`, `source`,
`bash script.sh` — and a command the port reads by neither its patterns nor its parser are decided by the rules alone, as
in the original) and for the other tools by name, reading a listed skill's files under the `skill` rules, the original's denial text,
withholding fully denied tools, and the permissive-`*` warning.

**The ask** is the approval dialog, in PiG's select dialog: *Approve*, *Approve for this session*, *Deny* and *Deny with a
reason*. A dismissal, a missing UI or a dialog failure denies, fail-closed; an approval for the session records a rule that
answers the next matching call — a wrapper's floor included, since the grant is matched against the command's own text and
a session-layer allow is never re-floored, as in the original's session fast path — cleared with the session; `yoloMode`
turns asks into allows, as in the original. The skill
gates (a listed skill's files, a `/skill:<name>` input) ask without the session option, as in the original, and a denied
`/skill:` input is handled with the original's notice.

**MCP.** A `mcp` proxy call and a built-in `mcp__<server>__<tool>` call are decided on the `mcp` surface by the
candidates their input and name derive — `mcp-dap_start_session`, `mcp-dap:start_session`, `mcp-dap`,
`mcp_dap_start_session`, `start_session`, the full Pi name and `mcp_call` for `mcp__mcp_dap__start_session` when `mcp-dap`
is a server in `mcp.json` (the agent's, and the trusted project's) — and the last rule matching any candidate wins, so a rule
can be written either way: `"mcp": {"mcp_dap*": "allow"}` and the top-level `"mcp__mcp_dap__*": "allow"` (relocated
onto the `mcp` surface) allow the same call. An ask shows the candidate the deciding rule matched and offers the exact
tool name for the session (the proxy offers the target's server pattern when that grants one server, and no session
option when it would be wider — `*` or `mcp_*` matches every tool of every server); a deny names the `mcp` surface and withholds
the tool from the model, as in the original.

**Paths.** A call's `path` input and the words of a simple `bash` command are judged against the working directory: a path
inside it is decided by the tool's rules (and by explicit `path` rules, which the original's backward-compatibility rule
makes fire only when the config writes them), and a path outside it consults `external_directory_read` /
`external_directory_write` (or the bare `external_directory`, folded most-restrictive, when the tool proves no direction:
`edit`, an unknown command). Reads and writes of your project work; an external write asks. A unit's command word is
executed, not accessed as an operand, so it is not gated: `C:/tools/bash -lc …` does not gate C:/tools/bash, while
`bash /c/x.sh` still gates its script operand. The permission map's `"bash_unchecked": "allow"` directive (a port
key: the original reads it as an ordinary surface rule and leaves both the gate and the asks on) leaves the bash
surface unchecked: it skips that word scan entirely — a `bash` command's external paths are then decided by the
`bash` rules alone — and it grants every ask the surface raises, a rule's ask and a wrapper unit's floored allow
alike, so the approval dialog never appears for a `bash` call. A deny on the `bash` surface still denies, and a
command the port cannot read is still refused while `bash` has value patterns; the path and external-directory
gates on the path-bearing tools keep applying. Any other state or an absent key leaves the gate and the asks in
place. Set it when `bash` should run unchecked, e.g. for build commands that wrap other commands or write caches
outside the working directory.

**Refused, and never allowed** (`refusal.go`; each is machinery the original has and the port does not):

- a `bash` command the port cannot read (quotes, `$`, redirection, `&`, ...) while the config has bash *patterns*: the raw
text cannot be matched against rules the original matches against its parse. With no patterns the command asks instead;
- a path-bearing tool (`read`, `write`, `edit`, `find`, `grep`, `ls`) whose own rules have path patterns;
- a tool that `shellTools` routes through the bash surface, and the `skill` *surface* (a `skill` tool call: PiG registers
no `skill` tool — a skill is read as a file, which the skill-read gate decides);
- the project scope (`<project>/.pi/extensions/pi-permission-system/config.json`, read by the original only for a trusted
project) and the agent scope (`permission` in the frontmatter of an agent definition): while one applies, every call the
port would allow is refused, and a warning at session start says which file;
- the config options that nothing reads yet (`debugLog`, `permissionReviewLog`, `doublePressToConfirm`,
`permissionDialogKeys`, `promptNotifications`, `forwardingTimeoutMs`, the prompt and log width limits,
`piInfrastructureReadPaths`, `authorizerChain`): a warning at session start names the ones that are set.

**Not ported at all, and diverging rather than refused:** path *canonicalization* (a pattern that names only a symlink-
resolved or differently spelled alias of a path is not matched; the port matches the path as resolved against the working
directory), the original's inline keybind dialog (PiG's picker instead), the bash arity table (a session grant suggests
`<first word> *` where the original can suggest a longer exact prefix), forwarding of approvals between sessions, the
review and debug logs, the config modal and the cross-extension service. PiG's `powershell` tool is not a bash alias here:
deny it, or name it in `shellTools` so that it is refused. See [port/PORT.md](port/PORT.md).
