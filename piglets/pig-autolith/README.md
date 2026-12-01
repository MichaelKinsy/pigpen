# pig-autolith

PiG with **autolith-bridge**, a Common Lisp extension that hands work to [Autolith](https://autolith.rocks), a self-modifying
Common Lisp coding agent. The extension is original to this repository; it only runs the `autolith` program you install.

Autolith by Lambda Symbolics, autolith.rocks; no endorsement implied. See [CREDITS.md](CREDITS.md).

## What it adds

- `autolith_job` (prompt, optional role, timeout, permissions `auto` or `sandbox`): writes a job file to a mode-700 temporary
  directory, runs `autolith --permissions P run-job ... --events sexp`, reads the events with `*read-eval*` off, shows the run
  state, the current tool and counters in a widget and the status line, and returns Autolith's contracted result (`summary`,
  `evidence`) or an error with its category and status. Esc cancels the job: the extension starts Autolith in its own process
  group and signals the whole group (SIGTERM, then SIGKILL after 4 s), because Autolith's launcher defers SIGTERM while its SBCL
  child runs and would otherwise leave orphans.
- `autolith_session` (prompt, optional model, timeout): runs a primary Autolith session (which has `self.*` tools that `run-job`
  children omit). On Autolith 0.67.47+, it runs `autolith --permissions auto [--model M]` with the prompt on scripted stdin (the world
  server's `world-client-run-script` path, avoiding option parsing of leading dashes and working on fresh worlds without a pre-existing
  human participant); on Autolith 0.67.24 through 0.67.46, it falls back to `autolith --detached`, `autolith localgroup tell -- <id> <prompt>`,
  `autolith localgroup status --sexp`, and `autolith localgroup kill -- <id>`.

  What the scripted path (0.67.47+) does differently:
  - Autolith's script reader submits one line at a time, so the prompt's newlines become spaces: a code block or a list arrives
    as one line. Pass multi-line material in a file and name the file in the prompt.
  - Autolith evaluates a submission that starts with `(` or `? ` as Lisp and drops one that starts with `/`. The prompt can come
    from the model, so a prompt that starts with `(`, `?` or `/` (after leading blanks) is sent as `Task: <prompt>`. Run on
    Autolith 0.67.66 (darwin/arm64, 2026-11-30): `(+ 40 2)` on scripted stdin printed `⇒ 42`; the bridge's `Task: (+ 40 2)`,
    `Task: ? (+ 40 2)` and `Task: /model x` each went to the model.
  - It reads only the printed transcript, so the widget shows the run state and time but no tools, requests or tokens, and the
    result's details carry the extension's own `runId`, not an Autolith session id.
  - Esc sends SIGTERM to Autolith's process group, then SIGKILL after 4 s. On SIGTERM Autolith's script client closes the channel it
    opened, which ends that session in the world server, unless another terminal attached to it meanwhile. Run on the same
    Autolith with this launcher and a running `(sleep 90)` submission: `autolith status --sexp` listed the channel, SIGTERM ended
    the launcher in about 1 s, and 3 s later the channel was gone and no client process was left. After a SIGKILL, or with a
    terminal attached, the session can keep running: `autolith status` lists it and `autolith pause -- <id>` stops it.
- `/autolith [role=NAME] prompt`: runs a job from the prompt and posts the result into the conversation.

Nothing runs until the model calls a tool or you run `/autolith`. The extension counts tool calls by call id (Autolith reports a
finished call twice) and resets its counters when Autolith's launcher re-runs a failed job on clean source.

## Requirements

This Piglet does not bundle any of these. Without them the tools report the missing program.

1. **SBCL 2.6.9** to build the Lisp image (building the Binary, or running the Piglet from source). A Binary built with PiG 0.8.0
   carries the image. `pig setup` shows what is missing; `PIG_SBCL` names another executable.
   Official binaries: <https://www.sbcl.org/platform-table.html>.
2. **Autolith** installed and on `PATH`: `nix run github:lambda-symbolics/autolith`, or the installer on
   <https://autolith.rocks>. Supports Autolith 0.67.47 through 0.67.66 (top-level CLI / scripted primary session) and 0.67.24 through 0.67.46 (legacy `localgroup` CLI), detected once from `autolith --version`.
3. **A model login** for Autolith (it keeps its own) and one for PiG. With a GitHub Copilot login the bundled Autolith roles fail
   (`Unsupported reasoning effort "medium" for model copilot/auto`); give the project a role that pins a Copilot model and
   `:reasoning-effort :none` in `.autolith/agents/`.
4. **PiG 0.8.0 or later.** Common Lisp extensions first ship in 0.7.0, but 0.7.0 has a known issue: it builds a Piglet Binary with
   a Lisp member and does not embed the Lisp cell, so that Binary stops at startup (see below). Running the Piglet from source works on 0.7.0.

Autolith's `--permissions auto` denied a plain test command in one real run, where `sandbox` ran it; the tool has a `permissions`
parameter for that.

## The Piglet

`piglet.yaml` selects two extensions and strips every extension runtime except Lisp and Go:

- `autolith-bridge` (`extensions/autolith-bridge/`, an ASDF system), loaded from source into a cached SBCL image.
- `fuse-anchor` (`extensions/fuse-anchor/`), an empty Go factory with no tools, commands or hooks. PiG refuses a Binary build
  with nothing to fuse, and a Lisp member is not fused, so this is what lets the Piglet build a Binary.
- `strip.features: [node-extensions, extension-sdk-rust, extension-sdk-python, self-update]`: no Node, Rust or Python extension
  runtime. The Go SDK stays (the Binary is PiG itself) and so does the Lisp SDK.
- A closed surface (`discovery.extensions: []`, `skills: []`), as the other named compositions have.

Tests of the extension (event reader, run state, job file, result envelope, a real session conversation), offline, no Autolith or
model:

```sh
sbcl --script piglets/pig-autolith/extensions/autolith-bridge/tests/parser-tests.lisp <PiG checkout>/extensions/sdk-lisp/pig-sdk.asd
```

## Try it

```sh
npm run stage
pig piglet validate dist/staged/piglets/pig-autolith/piglet.yaml
pig --piglet dist/staged/piglets/pig-autolith/piglet.yaml
```

The first start builds the Lisp image (below); later starts reuse it.

## Binary

`pig piglet build` produces a statically linked Binary (`CGO_ENABLED=0` is the default when nothing in the Binary uses cgo; `file`
reports `statically linked`, `ldd` `not a dynamic executable`). With PiG 0.8.0 the Binary embeds the Lisp cell, so it starts with
no SBCL build step and registers `autolith_job`, `autolith_session` and `/autolith`. The Lisp cell is the image below (an SBCL core),
which is why the Binary is larger than a Go-only Piglet. The built Binary started and registered its tools on a PATH with no `sbcl`
(checked on imladris); building it, and running the Piglet from source, need SBCL. Autolith and a model login are still needed for
the tools to do anything.

**PiG 0.7.0 known issue.** 0.7.0 plans a Lisp member as binary-packed but does not embed its cell (the build warns
`cell "packed-lisp:..." is not embedded`), and the Binary stops at startup:

```
pig: baked Piglet Binary binary-packed extensions do not match its plan: missing [autolith-bridge], unexpected []
```

PiG 0.8.0 has the fix (MichaelKinsy/PiG#490). Pigpen builds this Piglet with the pinned PiG release (`PIG_COMMIT` in the workflows).
Nothing here is signed or published.

## Measured size and first-load time

Measured on **imladris** (Linux 6.8 x86-64, Intel Xeon 6746E, a shared host at load average 17 to 33 during the final runs; PiG
built from commit `7c2c1da2bcba` of `fix/071-lisp-packed`, Go 1.27.3, SBCL 2.6.9 official binary for the image build, PiG and cache
directories in a scratch HOME, `PIG_TEST_FAUX` model so no network is used), `linux/amd64`, 2026-11-05. Not measured on any other
platform.

| What | Result |
| --- | --- |
| Binary (`pig piglet build ... --targets linux/amd64`, static, stripped, Lisp cell embedded) | 112,193,696 bytes (107.0 MiB) |
| Lisp image (`cells/lisp/<hash>/runner`, an uncompressed SBCL core with the SDK and the bridge) | 48,207,344 bytes (46.0 MiB) |
| Binary first start, cold: empty PIG_HOME, extract the embedded cell, load the extension, register the tools, answer a faux turn | **0.260 s** median of 9 (0.245 to 0.269 s) |
| Binary start with the cell already extracted | **0.164 s** median of 9 |
| Piglet source, first load, cold: empty PIG_HOME and cache, build the image, load the extension, answer a turn | **16.86 s** median of 9 (16.65 to 16.99 s) |
| Piglet source with the image cached | **0.087 s** median of 9 (0.078 to 0.093 s) |

The Binary rows are the built Binary running a faux turn in JSON mode, which lists the tools the model is offered; the run fails
unless `autolith_job` and `autolith_session` are in it. The source rows were measured without `fuse-anchor` (`--without
fuse-anchor`), so that no Go cell build is in them; the image build is repeated when the extension source or the SDK changes
(`/reload` builds it again). The Binary skips that build because the image is embedded. Reproduce:

```sh
PIG_BIN=<pig built from the pinned commit> PIG_SBCL=<sbcl> node scripts/measure-lisp-piglet.mjs \
  --piglet piglets/pig-autolith/piglet.yaml --without fuse-anchor \
  --binary <built Binary> --expect-tools autolith_job,autolith_session --runs 9
```

## Platform status

pig-autolith 0.1.0 ships for linux/amd64 and darwin/arm64. Building its Binary needs a native SBCL 2.6.9 on the build machine, so a target
is listed only where the release workflow installs one: the official linux/x86-64 binary (checksum pinned) on linux/amd64, and on darwin/arm64
SBCL 2.6.9 built from its checksum-pinned official source (SBCL publishes no macOS arm64 binary of 2.6.9). `linux/arm64`, `darwin/amd64`
and `windows/amd64` are not built by a release and not claimed. The CI platform matrix leaves this Piglet out (building it needs SBCL); the
jobs `autolith-binary` (linux/amd64) and `autolith-binary-macos` (darwin/arm64) build it and start it.
