#!/usr/bin/env python3
"""Standalone offline real-binary E2E verification suite for oh-my-pig Wave 7–10 features.

Exercises the real compiled `oh-my-pig` fused binary against a local deterministic
OpenAI-compatible mock HTTP server in isolated sandboxes (zero external network calls,
refusing proxy + macOS loopback-only `sandbox-exec`, isolated HOME/PIG_HOME/TMPDIR,
and zero leaked PIDs via `ORACLE_RUN_TAG`).

Scenarios verified:
  1. Dual PiG + omp session support (`ompsession` + `cli_hook`):
     `--continue` imports omp session with `title`, `session`, `model_change`,
     `title_change`, `user`/`assistant`, and `snapcompact` compaction without touching
     the original `~/.omp` file; `--session <omp-file-path>` translates and opens cleanly.
  2. `archive` eval prelude over BOTH PiG & omp sessions (`archive.sessions`, `archive.search`).
  3. Python `@tool` + `task(tools=[...])` end-to-end callback into parent's live Python kernel.
  4. Opt-in `memory.backend: mnemopi` + `autolearn.enabled: true` + `memory://` +
     `externalThinking: true` + `compaction.experimentalContextManagement: true`:
     advertised tool catalog verification (opt-in vs clean default) + live round-trip
     (`retain` -> `recall` -> `read memory://<id>` -> `think` -> `context_notes`).
  5. `bash.gitGuard: true` refusal in BOTH `bash` and `eval` `sh()`.
  6. `eval.autoBackground.enabled: true` (`thresholdMs: 500`) auto-backgrounding to `eval_1`
     and clean delivery via `wait`.

Usage:
  OH_MY_PIG_BIN=/path/to/oh-my-pig python3 piglets/oh-my-pig/proof/e2e_features.py
"""

from __future__ import annotations

import argparse
import hashlib
import http.server
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import traceback
import uuid
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable

# Avoid writing __pycache__ litter into the git worktree.
sys.dont_write_bytecode = True

SCRIPT_DIR = Path(__file__).resolve().parent
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

from harness_isolation import (  # noqa: E402
    RefusingProxyServer,
    apply_proxy_env,
    augment_tool_path,
    clean_base_env,
    find_tagged_pids,
    pig_offline_config_yml,
    reap_tagged_processes,
    sandbox_cmd,
)

DEFAULT_BIN = shutil.which("oh-my-pig") or ""


# ---------------------------------------------------------------------------
# Local deterministic OpenAI-compatible mock HTTP server
# ---------------------------------------------------------------------------

def _msg_text(msg: dict[str, Any]) -> str:
    c = msg.get("content", "")
    if isinstance(c, str):
        return c
    if isinstance(c, list):
        parts: list[str] = []
        for item in c:
            if isinstance(item, dict):
                if item.get("type") == "text":
                    parts.append(str(item.get("text", "")))
                else:
                    parts.append(json.dumps(item, ensure_ascii=False))
            else:
                parts.append(str(item))
        return "\n".join(parts)
    return str(c)


def _extract_tool_names(body: dict[str, Any]) -> list[str]:
    names: list[str] = []
    for t in body.get("tools") or []:
        fn = t.get("function") if isinstance(t, dict) else None
        if isinstance(fn, dict) and isinstance(fn.get("name"), str):
            names.append(fn["name"])
    return names


def _extract_system_prompt(messages: list[dict[str, Any]]) -> str:
    return "\n\n".join(
        _msg_text(m) for m in messages if m.get("role") in ("system", "developer")
    )


@dataclass
class ScriptedCall:
    tool: str
    arguments: dict[str, Any] | Callable[[list[dict[str, Any]], dict[int, str]], dict[str, Any]]
    delay_ms: int = 0


@dataclass
class MockSessionState:
    parent_marker: str
    parent_turns: list[list[ScriptedCall]] = field(default_factory=list)
    child_turns: list[list[ScriptedCall]] = field(default_factory=list)
    child_final_reply: str | Callable[[list[dict[str, Any]], dict[int, str]], str] = "E2E_CHILD_DONE"
    parent_final_reply: str = "E2E_PARENT_DONE"
    lock: threading.Lock = field(default_factory=threading.Lock)
    parent_turn_idx: int = 0
    child_turn_idx: int = 0
    parent_call_counter: int = 0
    child_call_counter: int = 0
    parent_requests: list[dict[str, Any]] = field(default_factory=list)
    child_requests: list[dict[str, Any]] = field(default_factory=list)
    parent_tool_results: dict[int, str] = field(default_factory=dict)
    child_tool_results: dict[int, str] = field(default_factory=dict)
    parent_tool_names: list[str] = field(default_factory=list)
    child_tool_names: list[str] = field(default_factory=list)
    parent_system_prompt: str = ""
    child_system_prompt: str = ""


class LocalMockLLMServer:
    def __init__(self, state: MockSessionState) -> None:
        self.state = state
        self._server: http.server.ThreadingHTTPServer | None = None
        self._thread: threading.Thread | None = None
        self.port: int = 0

    @property
    def base_url(self) -> str:
        return f"http://127.0.0.1:{self.port}/v1"

    def start(self) -> int:
        state = self.state

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, fmt: str, *args: Any) -> None:
                pass

            def _send_json(self, code: int, payload: Any) -> None:
                raw = json.dumps(payload).encode("utf-8")
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def _stream_sse(
                self,
                model_id: str,
                chunk_id: str,
                *,
                content: str = "",
                tool_calls: list[tuple[str, str, str]] | None = None,
            ) -> None:
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.send_header("Cache-Control", "no-cache")
                self.send_header("Connection", "close")
                self.end_headers()

                def emit(delta: dict[str, Any], finish: str | None) -> bool:
                    chunk = {
                        "id": chunk_id,
                        "object": "chat.completion.chunk",
                        "created": 1,
                        "model": model_id,
                        "choices": [{"index": 0, "delta": delta, "finish_reason": finish}],
                    }
                    try:
                        self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode("utf-8"))
                        self.wfile.flush()
                        return True
                    except (BrokenPipeError, ConnectionResetError, OSError):
                        return False

                if not emit({"role": "assistant", "content": ""}, None):
                    return
                if content and not emit({"content": content}, None):
                    return
                if tool_calls:
                    for j, (call_id, name, args_str) in enumerate(tool_calls):
                        if not emit(
                            {
                                "tool_calls": [
                                    {
                                        "index": j,
                                        "id": call_id,
                                        "type": "function",
                                        "function": {"name": name, "arguments": args_str},
                                    }
                                ]
                            },
                            None,
                        ):
                            return
                    if not emit({}, "tool_calls"):
                        return
                else:
                    if not emit({}, "stop"):
                        return

                usage_chunk = {
                    "id": chunk_id,
                    "object": "chat.completion.chunk",
                    "created": 1,
                    "model": model_id,
                    "choices": [],
                    "usage": {"prompt_tokens": 64, "completion_tokens": 16, "total_tokens": 80},
                }
                try:
                    self.wfile.write(f"data: {json.dumps(usage_chunk)}\n\n".encode("utf-8"))
                    self.wfile.write(b"data: [DONE]\n\n")
                    self.wfile.flush()
                except (BrokenPipeError, ConnectionResetError, OSError):
                    pass

            def do_GET(self) -> None:
                if self.path.rstrip("/") in ("/v1/models", "/models"):
                    self._send_json(
                        200,
                        {
                            "object": "list",
                            "data": [{"id": "proof-1", "object": "model", "created": 1, "owned_by": "proof"}],
                        },
                    )
                    return
                self._send_json(404, {"error": "not found"})

            def do_POST(self) -> None:
                if not self.path.endswith("/chat/completions"):
                    self._send_json(404, {"error": f"unsupported path {self.path}"})
                    return
                n = int(self.headers.get("Content-Length", "0"))
                raw = self.rfile.read(n) if n > 0 else b"{}"
                body = json.loads(raw.decode("utf-8"))
                model_id = str(body.get("model") or "proof-1")
                messages = body.get("messages") or []

                last_text = _msg_text(messages[-1]) if messages else ""
                if "<composer-prediction>" in last_text:
                    self._stream_sse(model_id, "aux-pred", content="")
                    return

                # Distinguish parent vs child subagent by checking whether ANY user message
                # contains the parent marker (works even when resuming a seeded session!).
                is_parent = any(
                    m.get("role") == "user" and state.parent_marker in _msg_text(m)
                    for m in messages
                )

                if not is_parent:
                    dispatched: list[tuple[str, str, str]] = []
                    delay_ms = 0
                    with state.lock:
                        cidx = len(state.child_requests)
                        state.child_requests.append(body)
                        req_tools = _extract_tool_names(body)
                        if req_tools and not state.child_tool_names:
                            state.child_tool_names = req_tools
                            state.child_system_prompt = _extract_system_prompt(messages)
                        for m in messages:
                            if m.get("role") == "tool":
                                tcid = str(m.get("tool_call_id") or "")
                                if tcid.startswith("e2e_child_call_"):
                                    try:
                                        num = int(tcid.split("_")[-1])
                                        state.child_tool_results[num] = _msg_text(m)
                                    except ValueError:
                                        pass
                        if req_tools and state.child_turn_idx < len(state.child_turns):
                            batch = state.child_turns[state.child_turn_idx]
                            state.child_turn_idx += 1
                            for spec in batch:
                                cnum = state.child_call_counter
                                state.child_call_counter += 1
                                args_obj = (
                                    spec.arguments(messages, dict(state.child_tool_results))
                                    if callable(spec.arguments)
                                    else dict(spec.arguments)
                                )
                                dispatched.append(
                                    (f"e2e_child_call_{cnum}", spec.tool, json.dumps(args_obj, ensure_ascii=False))
                                )
                                delay_ms = max(delay_ms, spec.delay_ms)
                        final_reply = (
                            state.child_final_reply(messages, dict(state.child_tool_results))
                            if callable(state.child_final_reply)
                            else str(state.child_final_reply)
                        )
                    if delay_ms > 0:
                        time.sleep(delay_ms / 1000.0)
                    if dispatched:
                        self._stream_sse(model_id, f"e2e-child-{cidx}", tool_calls=dispatched)
                    else:
                        self._stream_sse(model_id, f"e2e-child-done-{cidx}", content=final_reply)
                    return

                dispatched = []
                delay_ms = 0
                with state.lock:
                    idx = state.parent_turn_idx
                    state.parent_turn_idx += 1
                    state.parent_requests.append(body)
                    if not state.parent_tool_names:
                        state.parent_tool_names = _extract_tool_names(body)
                        state.parent_system_prompt = _extract_system_prompt(messages)
                    for m in messages:
                        if m.get("role") == "tool":
                            tcid = str(m.get("tool_call_id") or "")
                            if tcid.startswith("e2e_call_"):
                                try:
                                    num = int(tcid.split("_")[-1])
                                    state.parent_tool_results[num] = _msg_text(m)
                                except ValueError:
                                    pass
                    if idx < len(state.parent_turns):
                        for spec in state.parent_turns[idx]:
                            cnum = state.parent_call_counter
                            state.parent_call_counter += 1
                            args_obj = (
                                spec.arguments(messages, dict(state.parent_tool_results))
                                if callable(spec.arguments)
                                else dict(spec.arguments)
                            )
                            dispatched.append(
                                (f"e2e_call_{cnum}", spec.tool, json.dumps(args_obj, ensure_ascii=False))
                            )
                            delay_ms = max(delay_ms, spec.delay_ms)
                    final_reply = state.parent_final_reply
                if delay_ms > 0:
                    time.sleep(delay_ms / 1000.0)
                if dispatched:
                    self._stream_sse(model_id, f"e2e-parent-{idx}", tool_calls=dispatched)
                else:
                    self._stream_sse(model_id, f"e2e-parent-done-{idx}", content=final_reply)

        self._server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.port = self._server.server_address[1]
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)
        self._thread.start()
        return self.port

    def stop(self) -> None:
        if self._server is not None:
            self._server.shutdown()
            self._server.server_close()
            self._server = None


# ---------------------------------------------------------------------------
# Sandbox & execution helpers
# ---------------------------------------------------------------------------

@dataclass
class RunResult:
    rc: int
    stdout: str
    stderr: str
    timed_out: bool
    elapsed_ms: int
    state: MockSessionState
    events_by_call_id: dict[str, dict[str, Any]]
    all_events: list[dict[str, Any]]
    network_attempts: list[dict[str, Any]]
    leaked_pids: list[int]


def _parse_json_events(stdout: str) -> tuple[dict[str, dict[str, Any]], list[dict[str, Any]]]:
    by_call_id: dict[str, dict[str, Any]] = {}
    all_events: list[dict[str, Any]] = []
    for line in stdout.splitlines():
        s = line.strip()
        if not s.startswith("{"):
            continue
        try:
            ev = json.loads(s)
        except json.JSONDecodeError:
            continue
        if not isinstance(ev, dict):
            continue
        all_events.append(ev)
        ev_type = ev.get("type")
        if ev_type == "tool_execution_start":
            tcid = str(ev.get("toolCallId") or ev.get("tool_call_id") or "")
            if tcid:
                rec = by_call_id.setdefault(tcid, {})
                rec["toolName"] = ev.get("toolName") or ev.get("tool_name")
                rec["startArgs"] = ev.get("args")
        elif ev_type == "tool_execution_end":
            tcid = str(ev.get("toolCallId") or ev.get("tool_call_id") or "")
            if tcid:
                res = ev.get("result") if isinstance(ev.get("result"), dict) else {}
                text_parts = [
                    str(item.get("text", ""))
                    for item in (res.get("content") or [])
                    if isinstance(item, dict) and item.get("type") == "text"
                ]
                rec = by_call_id.setdefault(tcid, {})
                rec.update({
                    "toolName": ev.get("toolName") or ev.get("tool_name"),
                    "isError": bool(ev.get("isError", False)),
                    "details": res.get("details"),
                    "text": "\n".join(text_parts),
                })
    return by_call_id, all_events


def _encode_pig_session_bucket(cwd: str) -> str:
    trimmed = cwd.lstrip("/\\")
    encoded = trimmed.replace("/", "-").replace("\\", "-").replace(":", "-")
    return f"--{encoded}--"


def _encode_omp_session_bucket(home: str, cwd: str) -> str:
    """Match ompsession.SourceDirs(home, cwd)[0] (home-relative when cwd is inside home, else --abs--)."""
    try:
        rel = os.path.relpath(cwd, home)
    except ValueError:
        rel = ".."
    if rel != "." and not rel.startswith("..") and not os.path.isabs(rel):
        encoded = rel.replace("/", "-").replace("\\", "-").replace(":", "-")
        return f"-{encoded}"
    return _encode_pig_session_bucket(cwd)


def _sha256_file(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


class Sandbox:
    """Isolated temp HOME + work + TMPDIR for one scenario (or sub-invocation)."""

    def __init__(self, root: Path, name: str) -> None:
        self.base = root / name
        shutil.rmtree(self.base, ignore_errors=True)
        self.home = self.base / "home"
        self.work = self.base / "work"
        self.tmp = self.base / "tmp"
        for d in (
            self.home,
            self.home / ".config",
            self.home / ".local" / "share",
            self.home / ".local" / "state",
            self.home / ".cache",
            self.work,
            self.tmp,
        ):
            d.mkdir(parents=True, exist_ok=True)
        self.home_real = os.path.realpath(str(self.home))
        self.work_real = os.path.realpath(str(self.work))
        self.tmp_real = os.path.realpath(str(self.tmp))
        self.pighome = Path(self.home_real) / ".pig"
        self.agent_dir = self.pighome / "agent"
        self.agent_dir.mkdir(parents=True, exist_ok=True)

    def write_models_and_trust(
        self,
        llm_url: str,
        *,
        config_yml: str | None = "",
        write_config_yml: bool = True,
    ) -> None:
        (self.agent_dir / "models.json").write_text(
            json.dumps(
                {
                    "providers": {
                        "proof": {
                            "baseUrl": llm_url,
                            "apiKey": "proof-key",
                            "api": "openai-completions",
                            "models": [
                                {
                                    "id": "proof-1",
                                    "name": "Proof 1",
                                    "reasoning": False,
                                    "input": ["text"],
                                    "cost": {"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0},
                                    "contextWindow": 128000,
                                    "maxTokens": 4096,
                                }
                            ],
                        }
                    }
                },
                indent=2,
            ),
            encoding="utf-8",
        )
        (self.agent_dir / "settings.json").write_text(
            json.dumps({"lastChangelogVersion": "1.5.2"}),
            encoding="utf-8",
        )
        cfg_path = self.agent_dir / "config.yml"
        if write_config_yml:
            cfg_path.write_text(pig_offline_config_yml(config_yml or ""), encoding="utf-8")
        elif cfg_path.exists():
            cfg_path.unlink()
        (self.agent_dir / "trust.json").write_text(
            json.dumps({self.work_real: True}),
            encoding="utf-8",
        )

    def run_binary(
        self,
        binary: str,
        *,
        state: MockSessionState,
        proxy: RefusingProxyServer,
        run_tag: str,
        prompt: str | None = None,
        extra_args: list[str] | None = None,
        config_yml: str | None = "",
        write_config_yml: bool = True,
        persist_session: bool = False,
        set_session_dir_env: bool = False,
        extra_env: dict[str, str] | None = None,
        timeout_s: int = 60,
    ) -> RunResult:
        llm = LocalMockLLMServer(state)
        llm.start()
        try:
            self.write_models_and_trust(
                llm.base_url,
                config_yml=config_yml,
                write_config_yml=write_config_yml,
            )
            env = clean_base_env()
            augment_tool_path(env)
            apply_proxy_env(env, proxy.url)
            env.update({
                "HOME": self.home_real,
                "USERPROFILE": self.home_real,
                "PIG_HOME": str(self.pighome),
                "PI_HOME": str(self.pighome),
                "PIG_CODING_AGENT_DIR": str(self.agent_dir),
                "PI_CODING_AGENT_DIR": str(self.agent_dir),
                "PIG_OFFLINE": "1",
                "PI_OFFLINE": "1",
                "PI_NO_RULES": "1",
                "XDG_CONFIG_HOME": str(Path(self.home_real) / ".config"),
                "XDG_DATA_HOME": str(Path(self.home_real) / ".local" / "share"),
                "XDG_STATE_HOME": str(Path(self.home_real) / ".local" / "state"),
                "XDG_CACHE_HOME": str(Path(self.home_real) / ".cache"),
                "TMPDIR": self.tmp_real,
                "GIT_TERMINAL_PROMPT": "0",
                "ORACLE_RUN_TAG": run_tag,
            })
            if set_session_dir_env:
                env["PIG_CODING_AGENT_SESSION_DIR"] = str(self.agent_dir / "sessions")
                env["PI_CODING_AGENT_SESSION_DIR"] = str(self.agent_dir / "sessions")
            if extra_env:
                env.update(extra_env)

            cmd = [
                binary,
                "-p",
                "--mode", "json",
                "--model", "proof/proof-1",
                "--approve",
                "--no-extensions",
                "--no-context-files",
                "--no-skills",
            ]
            if not persist_session:
                cmd.append("--no-session")
            if extra_args:
                cmd.extend(extra_args)
            user_prompt = prompt if prompt is not None else f"{state.parent_marker} Execute scripted E2E calls."
            cmd.append(user_prompt)

            wrapped = sandbox_cmd(cmd)
            proxy_before = len(proxy.snapshot())
            t0 = time.monotonic()
            proc = subprocess.Popen(
                wrapped,
                cwd=self.work_real,
                env=env,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                start_new_session=True,
            )
            timed_out = False
            try:
                stdout, stderr = proc.communicate(timeout=timeout_s)
                rc = proc.returncode
            except subprocess.TimeoutExpired:
                timed_out = True
                try:
                    os.killpg(proc.pid, signal.SIGTERM)
                except OSError:
                    try:
                        proc.terminate()
                    except OSError:
                        pass
                try:
                    stdout, stderr = proc.communicate(timeout=5)
                except subprocess.TimeoutExpired:
                    try:
                        os.killpg(proc.pid, signal.SIGKILL)
                    except OSError:
                        try:
                            proc.kill()
                        except OSError:
                            pass
                    stdout, stderr = proc.communicate()
                rc = proc.returncode
            except BaseException:
                try:
                    os.killpg(proc.pid, signal.SIGKILL)
                except OSError:
                    try:
                        proc.kill()
                    except OSError:
                        pass
                try:
                    proc.wait(timeout=2)
                except Exception:
                    pass
                reap_tagged_processes(run_tag)
                raise
            elapsed_ms = int((time.monotonic() - t0) * 1000)

            # Poll briefly up to 2s for short-lived children to finish exiting before flagging leaks.
            poll_deadline = time.monotonic() + 2.0
            leaked = find_tagged_pids(run_tag)
            while leaked and time.monotonic() < poll_deadline:
                time.sleep(0.1)
                leaked = find_tagged_pids(run_tag)
            if leaked:
                reap_tagged_processes(run_tag)
            net_attempts = proxy.snapshot()[proxy_before:]
            events_by_call_id, all_events = _parse_json_events(stdout)
            return RunResult(
                rc=rc,
                stdout=stdout,
                stderr=stderr,
                timed_out=timed_out,
                elapsed_ms=elapsed_ms,
                state=state,
                events_by_call_id=events_by_call_id,
                all_events=all_events,
                network_attempts=net_attempts,
                leaked_pids=leaked,
            )
        finally:
            llm.stop()


def _assert(cond: bool, msg: str) -> None:
    if not cond:
        raise AssertionError(msg)


def _assert_clean_run(res: RunResult, label: str) -> None:
    _assert(not res.timed_out, f"{label}: timed out after {res.elapsed_ms}ms\nstderr:\n{res.stderr}")
    _assert(res.rc == 0, f"{label}: expected exit 0, got {res.rc}\nstderr:\n{res.stderr}\nstdout:\n{res.stdout[:1000]}")
    _assert(not res.network_attempts, f"{label}: unexpected external network attempts: {res.network_attempts}")
    _assert(not res.leaked_pids, f"{label}: leaked PIDs after exit: {res.leaked_pids}")


# ---------------------------------------------------------------------------
# Seed helpers for omp + PiG JSONL sessions
# ---------------------------------------------------------------------------

def _omp_session_lines(cwd: str, session_id: str, unique_token: str) -> list[str]:
    """Realistic omp session JSONL with title, session, model_change, title_change, messages, and snapcompact."""
    return [
        json.dumps({"type": "title", "v": 1, "title": "OMP Seeded Title", "source": "auto"}),
        json.dumps({
            "type": "session",
            "version": 3,
            "id": session_id,
            "timestamp": "2026-11-25T09:00:00.000Z",
            "cwd": cwd,
            "title": "OMP Seeded Title",
            "titleSource": "auto",
        }),
        json.dumps({
            "type": "model_change",
            "id": "om1",
            "parentId": None,
            "timestamp": "2026-11-25T09:00:01.000Z",
            "model": "proof/proof-1",
        }),
        json.dumps({
            "type": "title_change",
            "id": "om2",
            "parentId": "om1",
            "timestamp": "2026-11-25T09:00:02.000Z",
            "title": "OMP Renamed Session",
        }),
        json.dumps({
            "type": "message",
            "id": "om3",
            "parentId": "om2",
            "timestamp": "2026-11-25T09:00:03.000Z",
            "message": {
                "role": "user",
                "content": f"Earlier omp question about {unique_token}",
                "timestamp": 1764061203000,
            },
        }),
        json.dumps({
            "type": "message",
            "id": "om4",
            "parentId": "om3",
            "timestamp": "2026-11-25T09:00:04.000Z",
            "message": {
                "role": "assistant",
                "content": [{"type": "text", "text": f"Earlier omp answer confirming {unique_token}."}],
                "timestamp": 1764061204000,
            },
        }),
        json.dumps({
            "type": "compaction",
            "id": "om5",
            "parentId": "om4",
            "timestamp": "2026-11-25T09:00:05.000Z",
            "summary": "COMPACTED_SUMMARY\n",
            "firstKeptEntryId": "om4",
            "tokensBefore": 12345,
            "method": "snapcompact",
            "preserveData": {
                "snapcompact": {
                    "frames": [{"data": "blob:noop"}],
                    "text": f"¶user:archived {unique_token}\u2588¶think:\x0einternal thought\x0f",
                }
            },
        }),
        json.dumps({
            "type": "message",
            "id": "om6",
            "parentId": "om5",
            "timestamp": "2026-11-25T09:00:06.000Z",
            "message": {
                "role": "user",
                "content": f"Followup omp prompt referencing {unique_token}",
                "timestamp": 1764061206000,
            },
        }),
        json.dumps({
            "type": "message",
            "id": "om7",
            "parentId": "om6",
            "timestamp": "2026-11-25T09:00:07.000Z",
            "message": {
                "role": "assistant",
                "content": [{"type": "text", "text": f"Followup omp reply with {unique_token}."}],
                "timestamp": 1764061207000,
            },
        }),
    ]


def _pig_session_lines(cwd: str, session_id: str, unique_token: str) -> list[str]:
    return [
        json.dumps({
            "type": "session",
            "version": 3,
            "id": session_id,
            "timestamp": "2026-11-24T08:00:00.000Z",
            "cwd": cwd,
        }),
        json.dumps({
            "type": "session_info",
            "id": "pg1",
            "parentId": None,
            "timestamp": "2026-11-24T08:00:01.000Z",
            "name": "Native PiG Session",
        }),
        json.dumps({
            "type": "model_change",
            "id": "pg2",
            "parentId": "pg1",
            "timestamp": "2026-11-24T08:00:02.000Z",
            "provider": "proof",
            "modelId": "proof-1",
        }),
        json.dumps({
            "type": "message",
            "id": "pg3",
            "parentId": "pg2",
            "timestamp": "2026-11-24T08:00:03.000Z",
            "message": {
                "role": "user",
                "content": f"Native PiG prompt about {unique_token}",
                "timestamp": 1763971203000,
            },
        }),
        json.dumps({
            "type": "message",
            "id": "pg4",
            "parentId": "pg3",
            "timestamp": "2026-11-24T08:00:04.000Z",
            "message": {
                "role": "assistant",
                "content": [{"type": "text", "text": f"Native PiG answer confirming {unique_token}."}],
                "timestamp": 1763971204000,
            },
        }),
    ]


# ---------------------------------------------------------------------------
# Scenario 1: Dual PiG + omp session support (ompsession + cli_hook)
# ---------------------------------------------------------------------------

def scenario_1_dual_sessions(binary: str, work_root: Path, proxy: RefusingProxyServer) -> str:
    sb = Sandbox(work_root, "s1_dual_sessions")

    omp_bucket = _encode_omp_session_bucket(sb.home_real, sb.work_real)
    omp_dir = Path(sb.home_real) / ".omp" / "agent" / "sessions" / omp_bucket
    omp_dir.mkdir(parents=True, exist_ok=True)
    omp_src = omp_dir / "sess-omp-1.jsonl"
    omp_src.write_text(
        "\n".join(_omp_session_lines(sb.work_real, "sess-omp-1", "OMP_DUAL_TOKEN_42")) + "\n",
        encoding="utf-8",
    )

    pig_bucket = _encode_pig_session_bucket(sb.work_real)
    pig_dir = sb.agent_dir / "sessions" / pig_bucket
    pig_dir.mkdir(parents=True, exist_ok=True)
    pig_src = pig_dir / "sess-pig-1.jsonl"
    pig_src.write_text(
        "\n".join(_pig_session_lines(sb.work_real, "sess-pig-1", "PIG_DUAL_TOKEN_42")) + "\n",
        encoding="utf-8",
    )

    # Make the omp session slightly newer so `--continue` picks the mirrored omp session
    # while still keeping both files valid.
    now = time.time()
    os.utime(pig_src, (now - 120, now - 120))
    os.utime(omp_src, (now - 10, now - 10))
    omp_mtime_before = omp_src.stat().st_mtime_ns
    omp_sha_before = _sha256_file(omp_src)

    # 1a. Run `--continue -p --mode json`
    marker_a = "[e2e:s1a-continue]"
    state_a = MockSessionState(parent_marker=marker_a, parent_final_reply="PONG_CONTINUE")
    res_a = sb.run_binary(
        binary,
        state=state_a,
        proxy=proxy,
        run_tag=f"e2e-s1a-{uuid.uuid4().hex[:10]}",
        prompt=f"{marker_a} ping",
        extra_args=["--continue"],
        persist_session=True,
    )
    _assert_clean_run(res_a, "s1a(--continue)")
    _assert(
        "imported 1 omp session(s)" in res_a.stderr,
        f"s1a: expected 'imported 1 omp session(s)' in stderr, got:\n{res_a.stderr}",
    )

    mirrored = pig_dir / "sess-omp-1-omp.jsonl"
    _assert(mirrored.is_file(), f"s1a: expected mirrored file {mirrored} to exist; dir has {list(pig_dir.iterdir())}")
    mirrored_text = mirrored.read_text(encoding="utf-8")
    _assert('"type":"session"' in mirrored_text, "s1a: mirrored file missing session header")
    _assert('"type":"session_info"' in mirrored_text and "OMP Renamed Session" in mirrored_text,
            "s1a: mirrored file missing translated title_change -> session_info")
    _assert('"provider":"proof"' in mirrored_text and '"modelId":"proof-1"' in mirrored_text,
            "s1a: mirrored file missing translated model_change split")
    _assert("COMPACTED_SUMMARY" in mirrored_text and "archived OMP_DUAL_TOKEN_42" in mirrored_text,
            "s1a: mirrored file missing translated snapcompact archive text")
    _assert('"preserveData"' not in mirrored_text, "s1a: preserveData should be stripped on snapcompact translation")

    # Original ~/.omp file must be completely untouched (mtime and sha256 identical).
    _assert(omp_src.stat().st_mtime_ns == omp_mtime_before, "s1a: original ~/.omp session mtime changed!")
    _assert(_sha256_file(omp_src) == omp_sha_before, "s1a: original ~/.omp session sha256 changed!")
    _assert(len(state_a.parent_requests) >= 1, "s1a: expected at least one LLM request")

    # 1b. Run `--session <omp-file-path> -p --mode json` on a second standalone omp file
    omp_direct = Path(sb.home_real) / "standalone-omp-session.jsonl"
    omp_direct.write_text(
        "\n".join(_omp_session_lines(sb.work_real, "sess-omp-direct", "OMP_DIRECT_TOKEN_99")) + "\n",
        encoding="utf-8",
    )
    direct_mtime_before = omp_direct.stat().st_mtime_ns
    direct_sha_before = _sha256_file(omp_direct)

    marker_b = "[e2e:s1b-session-path]"
    state_b = MockSessionState(parent_marker=marker_b, parent_final_reply="PONG_DIRECT")
    res_b = sb.run_binary(
        binary,
        state=state_b,
        proxy=proxy,
        run_tag=f"e2e-s1b-{uuid.uuid4().hex[:10]}",
        prompt=f"{marker_b} ping",
        extra_args=["--session", str(omp_direct)],
        persist_session=True,
    )
    _assert_clean_run(res_b, "s1b(--session <omp-path>)")
    direct_mirror = pig_dir / "standalone-omp-session-omp.jsonl"
    _assert(direct_mirror.is_file(), f"s1b: expected translated mirror {direct_mirror}")
    _assert(omp_direct.stat().st_mtime_ns == direct_mtime_before, "s1b: original standalone omp file mtime changed")
    _assert(_sha256_file(omp_direct) == direct_sha_before, "s1b: original standalone omp file sha256 changed")

    # Verify the model actually received the resumed omp history in its messages.
    _assert(len(state_b.parent_requests) >= 1, "s1b: expected LLM request")
    sent_text = "\n".join(_msg_text(m) for m in (state_b.parent_requests[0].get("messages") or []))
    _assert(
        "OMP_DIRECT_TOKEN_99" in sent_text,
        f"s1b: expected translated omp session history in LLM request messages, got:\n{sent_text[:800]}",
    )

    return "imported 1 omp session(s), mirrored *-omp.jsonl, ~/.omp untouched, --session <omp-path> opened & sent history"


# ---------------------------------------------------------------------------
# Scenario 2: `archive` eval prelude over BOTH PiG & omp sessions
# ---------------------------------------------------------------------------

def scenario_2_archive_prelude(binary: str, work_root: Path, proxy: RefusingProxyServer) -> str:
    sb = Sandbox(work_root, "s2_archive_prelude")

    # Seed one omp session in ~/.omp/agent/sessions/<bucket>/ and one PiG session in ~/.pig/agent/sessions/<bucket>/.
    omp_bucket = _encode_omp_session_bucket(sb.home_real, sb.work_real)
    omp_dir = Path(sb.home_real) / ".omp" / "agent" / "sessions" / omp_bucket
    omp_dir.mkdir(parents=True, exist_ok=True)
    (omp_dir / "sess-arch-omp.jsonl").write_text(
        "\n".join(_omp_session_lines(sb.work_real, "sess-arch-omp", "QUANTUM_WIDGET_OMP")) + "\n",
        encoding="utf-8",
    )

    pig_bucket = _encode_pig_session_bucket(sb.work_real)
    pig_dir = sb.agent_dir / "sessions" / pig_bucket
    pig_dir.mkdir(parents=True, exist_ok=True)
    (pig_dir / "sess-arch-pig.jsonl").write_text(
        "\n".join(_pig_session_lines(sb.work_real, "sess-arch-pig", "QUANTUM_WIDGET_PIG")) + "\n",
        encoding="utf-8",
    )

    py_code = (
        "res = await archive.sessions(project='*', silent=True)\n"
        "ids = sorted(r['id'] for r in res)\n"
        "required_keys = {'id', 'file', 'project', 'title', 'created', 'modified', 'messages', 'status', 'recap'}\n"
        "missing_keys = [sorted(required_keys - set(r.keys())) for r in res if not required_keys.issubset(r.keys())]\n"
        "hits = await archive.search('QUANTUM_WIDGET', project='*', silent=True)\n"
        "hit_ids = sorted(h['id'] for h in hits)\n"
        "print('ARCHIVE_CHECK', len(res), ids, 'MISSING_KEYS', missing_keys, 'HITS', hit_ids)\n"
    )
    marker = "[e2e:s2-archive]"
    state = MockSessionState(
        parent_marker=marker,
        parent_turns=[
            [ScriptedCall("eval", {"language": "py", "code": py_code, "title": "Query archive sessions and search"})],
        ],
    )
    res = sb.run_binary(
        binary,
        state=state,
        proxy=proxy,
        run_tag=f"e2e-s2-{uuid.uuid4().hex[:10]}",
    )
    _assert_clean_run(res, "s2(archive)")
    ev = res.events_by_call_id.get("e2e_call_0") or {}
    _assert(not ev.get("isError", True), f"s2: eval call errored: {ev}")
    out = state.parent_tool_results.get(0) or ev.get("text") or ""
    _assert("ARCHIVE_CHECK" in out, f"s2: missing ARCHIVE_CHECK in output:\n{out}")
    _assert("sess-arch-omp" in out and "sess-arch-pig" in out, f"s2: archive.sessions did not return both sessions:\n{out}")
    _assert("MISSING_KEYS []" in out, f"s2: archive records missing explicit keys:\n{out}")
    _assert(
        "HITS ['sess-arch-omp', 'sess-arch-pig']" in out,
        f"s2: archive.search('QUANTUM_WIDGET') did not hit both sessions:\n{out}",
    )
    return "archive.sessions & archive.search returned both PiG + omp sessions with all explicit keys"


# ---------------------------------------------------------------------------
# Scenario 3: Python `@tool` + `task(tools=[...])` end-to-end callback
# ---------------------------------------------------------------------------

def scenario_3_python_tool_task_callback(binary: str, work_root: Path, proxy: RefusingProxyServer) -> str:
    sb = Sandbox(work_root, "s3_py_tool_task")

    define_code = (
        "@tool\n"
        "def double_num(x: int) -> int:\n"
        '    """Double an integer value."""\n'
        "    return x * 2\n"
        "print('DEFINED_TOOLS:', tool.defined())\n"
    )

    def _child_double_args(messages: list[dict[str, Any]], _results: dict[int, str]) -> dict[str, Any]:
        # Pass `x: 21` and `i: "Doubling"` only if `i` is in schema (or pass `i` always — eval_tools strips harness `i`).
        return {"x": 21, "i": "Doubling"}

    def _child_final(messages: list[dict[str, Any]], results: dict[int, str]) -> str:
        val = results.get(0, "")
        return f"CHILD_GOT_RESULT:{val.strip()}"

    marker = "[e2e:s3-py-tool]"
    state = MockSessionState(
        parent_marker=marker,
        parent_turns=[
            [ScriptedCall("eval", {"language": "py", "code": define_code, "title": "Define double_num"})],
            [ScriptedCall("task", {
                "context": "test",
                "tasks": [
                    {
                        "name": "Calc",
                        "agent": "task",
                        "task": "call double_num(21)",
                        "solutionSpace": "one call",
                        "tools": ["double_num"],
                    }
                ],
            })],
            [ScriptedCall("wait", {})],
            [ScriptedCall("read", {"path": "agent://Calc"})],
        ],
        child_turns=[
            [ScriptedCall("double_num", _child_double_args)],
        ],
        child_final_reply=_child_final,
    )
    res = sb.run_binary(
        binary,
        state=state,
        proxy=proxy,
        run_tag=f"e2e-s3-{uuid.uuid4().hex[:10]}",
        timeout_s=60,
    )
    _assert_clean_run(res, "s3(py-@tool+task)")

    out_eval = state.parent_tool_results.get(0, "")
    _assert("double_num" in out_eval, f"s3: tool.defined() did not report double_num:\n{out_eval}")

    ev_task = res.events_by_call_id.get("e2e_call_1") or {}
    _assert(not ev_task.get("isError", True), f"s3: task spawn failed: {ev_task}")

    _assert("double_num" in state.child_tool_names, f"s3: child advertised tools missing double_num: {state.child_tool_names}")
    child_res = state.child_tool_results.get(0, "").strip()
    _assert("42" in child_res, f"s3: child call to double_num(21) did not return 42, got: {child_res!r}")

    out_wait = state.parent_tool_results.get(2, "")
    out_agent = state.parent_tool_results.get(3, "")
    combined = out_wait + "\n" + out_agent
    _assert("CHILD_GOT_RESULT:42" in combined, f"s3: parent did not receive child's 42 result:\nwait={out_wait}\nagent={out_agent}")
    return "child advertised double_num, executed in parent Python kernel, returned 42 with zero deadlock"


# ---------------------------------------------------------------------------
# Scenario 4: Opt-in memory(mnemopi) + autolearn + memory:// + think + ctxnotes
# ---------------------------------------------------------------------------

OPT_IN_TOOLS = (
    "retain",
    "recall",
    "reflect",
    "memory_edit",
    "learn",
    "think",
    "context_notes",
    "new_context",
)


def scenario_4_opt_in_tools_and_defaults(binary: str, work_root: Path, proxy: RefusingProxyServer) -> str:
    # 4a. Clean default HOME (NO config.yml at all) -> NONE of the 8 opt-in tools may appear.
    sb_def = Sandbox(work_root, "s4a_default_off")
    marker_def = "[e2e:s4a-default]"
    state_def = MockSessionState(parent_marker=marker_def, parent_final_reply="DEFAULT_OK")
    res_def = sb_def.run_binary(
        binary,
        state=state_def,
        proxy=proxy,
        run_tag=f"e2e-s4a-{uuid.uuid4().hex[:10]}",
        write_config_yml=False,
    )
    _assert_clean_run(res_def, "s4a(default-off)")
    _assert(len(state_def.parent_tool_names) > 0, "s4a: no tools advertised in default session")
    leaked_tools = [t for t in OPT_IN_TOOLS if t in state_def.parent_tool_names]
    _assert(
        not leaked_tools,
        f"s4a: opt-in tools leaked into clean default session: {leaked_tools} (all={state_def.parent_tool_names})",
    )

    # 4b. Opt-in config.yml enabling all 4 subsystems -> all 8 tools advertised & live round-trip works.
    sb_opt = Sandbox(work_root, "s4b_opt_in")
    opt_config = (
        "memory:\n"
        "  backend: mnemopi\n"
        "autolearn:\n"
        "  enabled: true\n"
        "externalThinking: true\n"
        "compaction:\n"
        "  experimentalContextManagement: true\n"
    )
    mem_fact = "The secret deployment codename for project Orion is CERULEAN_FALCON_77."
    note_text = "Session note: verified Orion codename CERULEAN_FALCON_77."

    def _read_recalled_memory_args(_messages: list[dict[str, Any]], results: dict[int, str]) -> dict[str, Any]:
        recall_out = results.get(1, "")
        m = re.search(r"\(id:\s*([A-Za-z0-9._-]+)\)", recall_out)
        if not m:
            raise AssertionError(f"s4b: could not parse memory id from recall output:\n{recall_out}")
        return {"path": f"memory://{m.group(1)}"}

    marker_opt = "[e2e:s4b-opt-in]"
    state_opt = MockSessionState(
        parent_marker=marker_opt,
        parent_turns=[
            [ScriptedCall("retain", {"items": [{"content": mem_fact, "context": "e2e verification"}]})],
            [ScriptedCall("recall", {"query": "Orion deployment codename CERULEAN_FALCON_77"})],
            [ScriptedCall("read", _read_recalled_memory_args)],
            [ScriptedCall("think", {"thoughts": "Private reasoning about Orion codename."})],
            [ScriptedCall("context_notes", {"text": note_text})],
            [ScriptedCall("context_notes", {})],
        ],
    )
    res_opt = sb_opt.run_binary(
        binary,
        state=state_opt,
        proxy=proxy,
        run_tag=f"e2e-s4b-{uuid.uuid4().hex[:10]}",
        config_yml=opt_config,
        persist_session=True,
    )
    _assert_clean_run(res_opt, "s4b(opt-in)")

    missing_tools = [t for t in OPT_IN_TOOLS if t not in state_opt.parent_tool_names]
    _assert(
        not missing_tools,
        f"s4b: expected opt-in tools missing from catalog: {missing_tools} (got={state_opt.parent_tool_names})",
    )

    for idx, name in enumerate(("retain", "recall", "read(memory://)", "think", "context_notes(write)", "context_notes(read)")):
        ev = res_opt.events_by_call_id.get(f"e2e_call_{idx}") or {}
        _assert(not ev.get("isError", True), f"s4b: call {idx} ({name}) errored: {ev}")

    _assert("1 memory stored." in state_opt.parent_tool_results.get(0, ""),
            f"s4b: unexpected retain output: {state_opt.parent_tool_results.get(0, '')!r}")
    _assert("CERULEAN_FALCON_77" in state_opt.parent_tool_results.get(1, ""),
            f"s4b: recall did not find stored memory: {state_opt.parent_tool_results.get(1, '')!r}")
    _assert("CERULEAN_FALCON_77" in state_opt.parent_tool_results.get(2, ""),
            f"s4b: read memory://<id> did not return stored content: {state_opt.parent_tool_results.get(2, '')!r}")
    _assert("------" in state_opt.parent_tool_results.get(3, ""),
            f"s4b: unexpected think output: {state_opt.parent_tool_results.get(3, '')!r}")
    _assert("Context notes saved." in state_opt.parent_tool_results.get(4, ""),
            f"s4b: unexpected context_notes write output: {state_opt.parent_tool_results.get(4, '')!r}")
    _assert(note_text in state_opt.parent_tool_results.get(5, ""),
            f"s4b: context_notes read did not round-trip saved text: {state_opt.parent_tool_results.get(5, '')!r}")

    # Verify persistence across a fresh process invocation (mnemopi bank on disk + context_notes via --continue).
    marker_p = "[e2e:s4c-persist]"
    state_p = MockSessionState(
        parent_marker=marker_p,
        parent_turns=[
            [ScriptedCall("recall", {"query": "CERULEAN_FALCON_77"})],
            [ScriptedCall("context_notes", {})],
        ],
    )
    res_p = sb_opt.run_binary(
        binary,
        state=state_p,
        proxy=proxy,
        run_tag=f"e2e-s4c-{uuid.uuid4().hex[:10]}",
        config_yml=opt_config,
        extra_args=["--continue"],
        persist_session=True,
    )
    _assert_clean_run(res_p, "s4c(persistence)")
    _assert("CERULEAN_FALCON_77" in state_p.parent_tool_results.get(0, ""),
            f"s4c: persisted mnemopi memory not recalled in new process: {state_p.parent_tool_results.get(0, '')!r}")
    _assert(note_text in state_p.parent_tool_results.get(1, ""),
            f"s4c: persisted context_notes not loaded after --continue: {state_p.parent_tool_results.get(1, '')!r}")

    return "all 8 opt-in tools absent in default session, advertised & persisted end-to-end when opted in"


# ---------------------------------------------------------------------------
# Scenario 5: `bash.gitGuard: true` in both `bash` and `eval` `sh()`
# ---------------------------------------------------------------------------

def scenario_5_git_guard(binary: str, work_root: Path, proxy: RefusingProxyServer) -> str:
    sb = Sandbox(work_root, "s5_git_guard")

    # Initialize a real temp git repo (main checkout) with 2 commits and a dirty tracked file.
    git_env = clean_base_env()
    git_env.update({
        "HOME": sb.home_real,
        "GIT_AUTHOR_NAME": "E2E Tester",
        "GIT_AUTHOR_EMAIL": "e2e@example.invalid",
        "GIT_COMMITTER_NAME": "E2E Tester",
        "GIT_COMMITTER_EMAIL": "e2e@example.invalid",
        "GIT_TERMINAL_PROMPT": "0",
    })

    def _git(*args: str) -> str:
        cp = subprocess.run(
            ["git", *args],
            cwd=sb.work_real,
            env=git_env,
            capture_output=True,
            text=True,
            check=True,
        )
        return cp.stdout.strip()

    _git("init", "-b", "main")
    tracked = Path(sb.work_real) / "tracked.txt"
    tracked.write_text("commit-1\n", encoding="utf-8")
    _git("add", "tracked.txt")
    _git("commit", "-m", "initial commit")
    tracked.write_text("commit-2\n", encoding="utf-8")
    _git("add", "tracked.txt")
    _git("commit", "-m", "second commit")
    head_before = _git("rev-parse", "HEAD")

    # Leave an uncommitted edit to verify gitGuard blocks BEFORE modifying repo or working tree.
    tracked.write_text("dirty-uncommitted-change\n", encoding="utf-8")

    cfg = "bash:\n  gitGuard: true\n"
    marker = "[e2e:s5-git-guard]"
    state = MockSessionState(
        parent_marker=marker,
        parent_turns=[
            [ScriptedCall("bash", {"command": "git reset --hard"})],
            [ScriptedCall("bash", {"command": "git reset HEAD~1 2>&1"})],
            [ScriptedCall("eval", {"language": "py", "code": "sh('git reset --hard')", "title": "Eval sh git reset"})],
        ],
    )
    res = sb.run_binary(
        binary,
        state=state,
        proxy=proxy,
        run_tag=f"e2e-s5-{uuid.uuid4().hex[:10]}",
        config_yml=cfg,
    )
    _assert_clean_run(res, "s5(gitGuard)")

    for idx, label in ((0, "bash git reset --hard"), (1, "bash git reset HEAD~1 2>&1"), (2, "eval sh('git reset --hard')")):
        ev = res.events_by_call_id.get(f"e2e_call_{idx}") or {}
        txt = state.parent_tool_results.get(idx) or ev.get("text") or ""
        _assert(
            ev.get("isError") or "git-guard" in txt.lower() or "blocked" in txt.lower(),
            f"s5: expected {label} to be refused by gitGuard, got isError={ev.get('isError')} text={txt!r}",
        )
        _assert(
            "git-guard" in txt.lower(),
            f"s5: expected git-guard refusal message for {label}, got:\n{txt}",
        )

    # Repo HEAD and dirty tracked file MUST be completely unchanged.
    head_after = _git("rev-parse", "HEAD")
    _assert(head_after == head_before, f"s5: git HEAD moved despite gitGuard ({head_before} -> {head_after})")
    _assert(
        tracked.read_text(encoding="utf-8") == "dirty-uncommitted-change\n",
        f"s5: tracked.txt was modified despite gitGuard: {tracked.read_text(encoding='utf-8')!r}",
    )
    return "refused git reset --hard, git reset HEAD~1 2>&1, and eval sh('git reset --hard') with HEAD & worktree intact"


# ---------------------------------------------------------------------------
# Scenario 6: `eval.autoBackground.enabled: true` (`thresholdMs: 500`)
# ---------------------------------------------------------------------------

def scenario_6_eval_auto_background(binary: str, work_root: Path, proxy: RefusingProxyServer) -> str:
    sb = Sandbox(work_root, "s6_eval_autobg")
    cfg = (
        "eval:\n"
        "  autoBackground:\n"
        "    enabled: true\n"
        "    thresholdMs: 500\n"
    )
    sleep_code = (
        "import time\n"
        "time.sleep(2.0)\n"
        "print('AUTOBG_EVAL_FINISHED_OK')\n"
    )
    marker = "[e2e:s6-eval-autobg]"
    state = MockSessionState(
        parent_marker=marker,
        parent_turns=[
            [ScriptedCall("eval", {"language": "py", "code": sleep_code, "title": "Slow python sleep"})],
            [ScriptedCall("wait", {})],
        ],
    )
    res = sb.run_binary(
        binary,
        state=state,
        proxy=proxy,
        run_tag=f"e2e-s6-{uuid.uuid4().hex[:10]}",
        config_yml=cfg,
        timeout_s=60,
    )
    _assert_clean_run(res, "s6(eval.autoBackground)")

    ev0 = res.events_by_call_id.get("e2e_call_0") or {}
    _assert(not ev0.get("isError", True), f"s6: eval call errored: {ev0}")
    eval_text = state.parent_tool_results.get(0) or ev0.get("text") or ""
    _assert(
        "eval_1" in eval_text and "Backgrounded as job eval_1" in eval_text,
        f"s6: expected eval cell to auto-background as eval_1, got:\n{eval_text}",
    )
    details0 = ev0.get("details") or {}
    async_info = details0.get("async") if isinstance(details0, dict) else None
    _assert(
        isinstance(async_info, dict) and async_info.get("jobId") == "eval_1" and async_info.get("state") == "running",
        f"s6: expected details.async={{jobId: 'eval_1', state: 'running'}}, got: {details0}",
    )

    # Completion output should be delivered cleanly via wait (or follow-up notice into parent messages).
    ev1 = res.events_by_call_id.get("e2e_call_1") or {}
    _assert(not ev1.get("isError", True), f"s6: wait call errored: {ev1}")
    wait_text = state.parent_tool_results.get(1) or ev1.get("text") or ""
    all_parent_text = "\n".join(
        _msg_text(m)
        for req in state.parent_requests
        for m in (req.get("messages") or [])
    )
    _assert(
        "AUTOBG_EVAL_FINISHED_OK" in wait_text or "AUTOBG_EVAL_FINISHED_OK" in all_parent_text,
        f"s6: expected AUTOBG_EVAL_FINISHED_OK delivered via wait/follow-up.\nwait={wait_text}\nall={all_parent_text[-1200:]}",
    )
    return "2s Python cell auto-backgrounded into eval_1 and delivered AUTOBG_EVAL_FINISHED_OK cleanly via wait"


# ---------------------------------------------------------------------------
# Main runner
# ---------------------------------------------------------------------------

SCENARIOS: list[tuple[str, Callable[[str, Path, RefusingProxyServer], str]]] = [
    ("1. Dual PiG + omp session support (ompsession + cli_hook)", scenario_1_dual_sessions),
    ("2. archive eval prelude over PiG & omp sessions", scenario_2_archive_prelude),
    ("3. Python @tool + task(tools=[...]) callback", scenario_3_python_tool_task_callback),
    ("4. Opt-in mnemopi + autolearn + memory:// + think + ctxnotes (vs default)", scenario_4_opt_in_tools_and_defaults),
    ("5. bash.gitGuard: true in bash and eval sh()", scenario_5_git_guard),
    ("6. eval.autoBackground.enabled: true (thresholdMs: 500)", scenario_6_eval_auto_background),
]


def main() -> int:
    parser = argparse.ArgumentParser(description="Real-binary E2E verification for oh-my-pig Wave 7-11 features.")
    parser.add_argument(
        "--bin",
        default=os.environ.get("OH_MY_PIG_BIN", DEFAULT_BIN),
        help="Path to compiled oh-my-pig binary (required via --bin, $OH_MY_PIG_BIN, or PATH)",
    )
    parser.add_argument(
        "--only",
        default="",
        help="Optional comma-separated scenario numbers to run (e.g. 1,4,6)",
    )
    parser.add_argument(
        "--keep",
        action="store_true",
        help="Keep temporary sandbox directory on exit for debugging",
    )
    args = parser.parse_args()

    binary = args.bin
    if not binary or not (os.path.isfile(binary) and os.access(binary, os.X_OK)):
        print(f"error: oh-my-pig binary not found or not executable (set --bin or OH_MY_PIG_BIN): {binary!r}", file=sys.stderr)
        return 2

    def _on_sigterm(_signum: int, _frame: Any) -> None:
        raise SystemExit(143)

    signal.signal(signal.SIGTERM, _on_sigterm)

    only_nums: set[str] = {s.strip() for s in args.only.split(",") if s.strip()}
    work_root: Path | None = None
    proxy: RefusingProxyServer | None = None
    failures: list[tuple[str, str]] = []
    passed = 0

    try:
        work_root = Path(tempfile.mkdtemp(prefix="omp-e2e-features-"))
        proxy = RefusingProxyServer()
        proxy.start()
        print(f"oh-my-pig real-binary E2E suite | binary={binary}")
        for idx, (title, fn) in enumerate(SCENARIOS, start=1):
            if only_nums and str(idx) not in only_nums:
                continue
            t0 = time.monotonic()
            try:
                detail = fn(binary, work_root, proxy)
                dt = time.monotonic() - t0
                passed += 1
                print(f"  [PASS] {title} ({dt:.2f}s) — {detail}")
            except Exception as exc:
                dt = time.monotonic() - t0
                tb = traceback.format_exc()
                failures.append((title, f"{exc}\n{tb}"))
                print(f"  [FAIL] {title} ({dt:.2f}s) — {exc}")

        total_net = proxy.snapshot()
        if total_net:
            failures.append(("Global network isolation", f"Refusing proxy recorded {len(total_net)} attempt(s): {total_net}"))
            print(f"  [FAIL] Global network isolation — {len(total_net)} external network attempt(s)")

        total_run = passed + len(failures)
        print(f"\nSummary: {passed}/{total_run} passed, {len(failures)} failed, {len(total_net)} external network attempts")
        if failures:
            print("\nFailure details:", file=sys.stderr)
            for title, detail in failures:
                print(f"\n--- {title} ---\n{detail}", file=sys.stderr)
            return 1
        return 0
    finally:
        if proxy is not None:
            proxy.stop()
        if work_root is not None:
            if not args.keep:
                shutil.rmtree(work_root, ignore_errors=True)
            else:
                print(f"Kept sandbox directory: {work_root}")

if __name__ == "__main__":
    raise SystemExit(main())
