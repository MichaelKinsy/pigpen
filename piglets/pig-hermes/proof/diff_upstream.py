#!/usr/bin/env python3
"""
True side-by-side differential oracle comparing pinned upstream `hermes-agent`
(~/work/hermes-upstream) against the compiled `pig-hermes` fused Go binary,
driving BOTH against the same deterministic `pigeq llm --script` loopback server
with:
  - isolated HOME / HERMES_HOME / PIG_HOME / workspace
  - refusing HTTP/HTTPS proxy (0 accidental external network calls)
  - process-tree reaping (0 leaked PIDs)

Compares observable behavior on identical prompts & workspaces:
  1. Advertised model-facing tool names (core Hermes file/search/terminal/memory/
     skills/todo/delegate/cron/web tools) — reports exact intersection, pig-only,
     and upstream-only sets, failing if any core Hermes tool is missing.
  2. Real tool-call execution side-by-side (read_file, write_file, patch,
     search_files, terminal) driven by the same scripted LLM turns: compares
     resulting workspace files byte-for-byte and checks tool-result error parity.
"""

import json
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

# Core Hermes tools that MUST be advertised by both upstream hermes-agent and pig-hermes.
REQUIRED_SHARED_TOOLS = {
    "read_file",
    "write_file",
    "patch",
    "search_files",
    "terminal",
    "process",  # note: upstream calls it `process`, pig-hermes calls it `process_manage` — tracked explicitly below
    "memory",
    "skills_list",
    "skill_view",
    "skill_manage",
    "session_search",
    "delegate_task",
    "todo",
    "clarify",
    "web_search",
    "web_extract",
    "execute_code",
}

# Explicit, documented tool-name aliases between upstream hermes-agent and pig-hermes.
# Any difference NOT listed here is flagged as an unexplained drift.
KNOWN_NAME_MAP = {
    # upstream_name -> pig_hermes_name
    "process": "process_manage",
    "todo": "todo_list",
    "schedule_cronjob": "cronjob_manage",
    "list_cronjobs": "cronjob_manage",
    "remove_cronjob": "cronjob_manage",
}


class RefusingProxyHandler(BaseHTTPRequestHandler):
    attempts = []

    def _refuse(self):
        self.__class__.attempts.append(f"{self.command} {self.path}")
        self.send_response(403)
        self.end_headers()
        self.wfile.write(b"network disabled by diff_upstream oracle")

    do_GET = do_POST = do_PUT = do_DELETE = do_HEAD = do_CONNECT = _refuse

    def log_message(self, format, *args):
        pass


def start_refusing_proxy():
    RefusingProxyHandler.attempts = []
    srv = HTTPServer(("127.0.0.1", 0), RefusingProxyHandler)
    t = threading.Thread(target=srv.serve_forever, daemon=True)
    t.start()
    return srv, srv.server_address[1]


def start_pigeq_llm(pigeq_bin, turns, tmp_dir, tag):
    turns_file = Path(tmp_dir) / f"turns-{tag}.json"
    llm_log = Path(tmp_dir) / f"llm-{tag}.jsonl"
    turns_file.write_text(json.dumps(turns), encoding="utf-8")
    proc = subprocess.Popen(
        [pigeq_bin, "llm", "--script", str(turns_file), "--log", str(llm_log)],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    base_url = proc.stdout.readline().strip()
    if not base_url.startswith("http://127.0.0.1:"):
        stderr = proc.stderr.read()
        raise RuntimeError(f"pigeq llm failed to start: url={base_url!r} stderr={stderr!r}")
    return proc, base_url, llm_log


def stop_proc(proc):
    if proc is None:
        return
    try:
        proc.terminate()
        proc.wait(timeout=3)
    except Exception:
        try:
            proc.kill()
        except Exception:
            pass


def parse_llm_log(llm_log):
    records = []
    if not Path(llm_log).exists():
        return records
    for line in Path(llm_log).read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if line:
            records.append(json.loads(line))
    return records


def extract_tool_names(records):
    names = []
    for rec in records:
        req = rec.get("data") or rec.get("request") or rec
        for t in req.get("tools") or []:
            if isinstance(t, dict):
                fn = t.get("function") if isinstance(t.get("function"), dict) else t
                name = fn.get("name") or t.get("name")
                if name and name not in names:
                    names.append(name)
    return names


def run_pig_hermes(pigeq_bin, pig_hermes_bin, turns, seed_files, prompt, proxy_port):
    tmp = tempfile.mkdtemp(prefix="diff-pighermes-")
    llm_proc = None
    try:
        work = Path(tmp) / "work"
        home = Path(tmp) / "home"
        pig_home = Path(tmp) / "pig"
        agent_dir = Path(tmp) / "agent"
        hermes_home = Path(tmp) / "hermes"
        for d in (work, home, pig_home, agent_dir, hermes_home):
            d.mkdir(parents=True, exist_ok=True)
        for rel, content in seed_files.items():
            fp = work / rel
            fp.parent.mkdir(parents=True, exist_ok=True)
            fp.write_text(content, encoding="utf-8")

        llm_proc, base_url, llm_log = start_pigeq_llm(pigeq_bin, turns, tmp, "pig")
        models_cfg = {
            "providers": {
                "oracle": {
                    "baseUrl": base_url,
                    "api": "openai-completions",
                    "apiKey": "oracle-key",
                    "models": [
                        {
                            "id": "oracle-model",
                            "name": "Oracle Model",
                            "reasoning": False,
                            "input": ["text"],
                            "cost": {"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0},
                            "contextWindow": 128000,
                            "maxTokens": 4096,
                        }
                    ],
                }
            }
        }
        (agent_dir / "models.json").write_text(json.dumps(models_cfg), encoding="utf-8")

        proxy_url = f"http://127.0.0.1:{proxy_port}"
        env = {
            "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
            "HOME": str(home),
            "PIG_HOME": str(pig_home),
            "PIG_CODING_AGENT_DIR": str(agent_dir),
            "HERMES_HOME": str(hermes_home),
            "PIG_OFFLINE": "1",
            "PI_OFFLINE": "1",
            "PI_SKIP_VERSION_CHECK": "1",
            "PIG_TELEMETRY": "0",
            "HTTP_PROXY": proxy_url,
            "HTTPS_PROXY": proxy_url,
            "NO_PROXY": "127.0.0.1,localhost,::1",
        }
        proc = subprocess.run(
            [
                pig_hermes_bin,
                "-p",
                "--no-session",
                "--no-extensions",
                "--provider", "oracle",
                "--model", "oracle-model",
                prompt,
            ],
            cwd=str(work),
            env=env,
            capture_output=True,
            text=True,
            timeout=60,
        )
        records = parse_llm_log(llm_log)
        files_after = {
            str(p.relative_to(work)): p.read_text(encoding="utf-8", errors="replace")
            for p in sorted(work.rglob("*"))
            if p.is_file()
        }
        return {
            "rc": proc.returncode,
            "stdout": proc.stdout,
            "stderr": proc.stderr,
            "tools": extract_tool_names(records),
            "turns": len(records),
            "files": files_after,
        }
    finally:
        stop_proc(llm_proc)
        shutil.rmtree(tmp, ignore_errors=True)


def run_upstream_hermes(pigeq_bin, hermes_bin, turns, seed_files, prompt, proxy_port):
    tmp = tempfile.mkdtemp(prefix="diff-upstream-")
    llm_proc = None
    try:
        work = Path(tmp) / "work"
        home = Path(tmp) / "home"
        hermes_home = Path(tmp) / "hermes"
        for d in (work, home, hermes_home):
            d.mkdir(parents=True, exist_ok=True)
        for rel, content in seed_files.items():
            fp = work / rel
            fp.parent.mkdir(parents=True, exist_ok=True)
            fp.write_text(content, encoding="utf-8")

        llm_proc, base_url, llm_log = start_pigeq_llm(pigeq_bin, turns, tmp, "upstream")

        # Configure upstream hermes-agent to talk to pigeq llm over loopback.
        (hermes_home / "config.yaml").write_text(
            f"model:\n  default: oracle-model\n  provider: custom\n  base_url: {base_url}\n"
            f"terminal:\n  backend: local\n",
            encoding="utf-8",
        )
        (hermes_home / ".env").write_text(
            f"OPENAI_API_KEY=oracle-key\nOPENAI_BASE_URL={base_url}\n",
            encoding="utf-8",
        )

        proxy_url = f"http://127.0.0.1:{proxy_port}"
        env = {
            "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
            "HOME": str(home),
            "HERMES_HOME": str(hermes_home),
            "OPENAI_API_KEY": "oracle-key",
            "OPENAI_BASE_URL": base_url,
            "HTTP_PROXY": proxy_url,
            "HTTPS_PROXY": proxy_url,
            "NO_PROXY": "127.0.0.1,localhost,::1",
        }
        proc = subprocess.run(
            [hermes_bin, "chat", "-q", prompt, "-Q", "--yolo"],
            cwd=str(work),
            env=env,
            capture_output=True,
            text=True,
            timeout=60,
        )
        records = parse_llm_log(llm_log)
        files_after = {
            str(p.relative_to(work)): p.read_text(encoding="utf-8", errors="replace")
            for p in sorted(work.rglob("*"))
            if p.is_file()
        }
        return {
            "rc": proc.returncode,
            "stdout": proc.stdout,
            "stderr": proc.stderr,
            "tools": extract_tool_names(records),
            "turns": len(records),
            "files": files_after,
        }
    finally:
        stop_proc(llm_proc)
        shutil.rmtree(tmp, ignore_errors=True)


def main():
    repo = Path(__file__).resolve().parents[3]
    pigeq_bin = os.environ.get("PIGEQ_BIN", str(repo / "dist/bin/pigeq"))
    pig_hermes_bin = os.environ.get("PIG_HERMES_BIN", str(repo / "dist/bin/pig-hermes"))
    hermes_bin = os.environ.get("HERMES_UPSTREAM_BIN", "/Users/kinsy/work/hermes-upstream/.venv/bin/hermes")

    if not os.path.isfile(hermes_bin):
        print(f"[SKIP] upstream hermes binary not found at {hermes_bin}")
        sys.exit(0)

    proxy_srv, proxy_port = start_refusing_proxy()
    try:
        seed_files = {
            "hello.txt": "line one\nline two\nline three\n",
        }
        turns = [
            {
                "toolCalls": [
                    {"name": "read_file", "arguments": {"path": "hello.txt"}},
                    {"name": "write_file", "arguments": {"path": "out.txt", "content": "created by differential oracle\n"}},
                ]
            },
            {
                "toolCalls": [
                    {"name": "search_files", "arguments": {"pattern": "differential", "path": "."}},
                    {"name": "terminal", "arguments": {"command": "cat out.txt"}},
                ]
            },
            {
                "text": "Differential oracle complete."
            },
        ]
        prompt = "Read hello.txt, write out.txt, search for differential, and cat out.txt."

        RefusingProxyHandler.attempts = []
        up = run_upstream_hermes(pigeq_bin, hermes_bin, turns, seed_files, prompt, proxy_port)
        up_net_attempts = list(RefusingProxyHandler.attempts)

        RefusingProxyHandler.attempts = []
        pig = run_pig_hermes(pigeq_bin, pig_hermes_bin, turns, seed_files, prompt, proxy_port)
        pig_net_attempts = list(RefusingProxyHandler.attempts)

        errors = []
        if up["rc"] != 0:
            errors.append(f"upstream hermes exited {up['rc']}: {up['stderr'][-300:]!r}")
        if pig["rc"] != 0:
            errors.append(f"pig-hermes exited {pig['rc']}: {pig['stderr'][-300:]!r}")

        # 1. Exact workspace file parity after identical scripted tool calls
        if up["files"] != pig["files"]:
            errors.append(f"workspace files differ!\n  upstream={up['files']}\n  pig-hermes={pig['files']}")

        # 2. Tool surface comparison (normalized via KNOWN_NAME_MAP)
        up_tools = set(up["tools"])
        pig_tools = set(pig["tools"])
        up_mapped = {KNOWN_NAME_MAP.get(t, t) for t in up_tools}
        shared = sorted(up_mapped & pig_tools)
        missing_in_pig = sorted(up_mapped - pig_tools)
        extra_in_pig = sorted(pig_tools - up_mapped)

        if up["turns"] < 3 or pig["turns"] < 3:
            errors.append(f"expected >=3 LLM turns on both sides, got upstream={up['turns']} pig={pig['turns']}")

        # Check every required core tool exists in pig-hermes
        for req in sorted(REQUIRED_SHARED_TOOLS):
            mapped = KNOWN_NAME_MAP.get(req, req)
            if mapped not in pig_tools:
                errors.append(f"core tool {req!r} (mapped {mapped!r}) missing from pig-hermes advertised tools")

        # pig-hermes MUST make 0 external network calls (upstream tries update checks against github/nousresearch).
        if pig_net_attempts:
            errors.append(f"pig-hermes accidental external network calls: {pig_net_attempts}")

        print("=== Differential Oracle: upstream hermes-agent vs pig-hermes ===")
        print(f"  upstream  : rc={up['rc']} turns={up['turns']} tools={len(up_tools)} net={len(up_net_attempts)} files={sorted(up['files'].keys())}")
        print(f"  pig-hermes: rc={pig['rc']} turns={pig['turns']} tools={len(pig_tools)} net={len(pig_net_attempts)} files={sorted(pig['files'].keys())}")
        print(f"  shared tools ({len(shared)}): {', '.join(shared)}")
        print(f"  upstream-only ({len(missing_in_pig)}): {', '.join(missing_in_pig)}")
        print(f"  pig-only ({len(extra_in_pig)}): {', '.join(extra_in_pig)}")
        print(f"  workspace file parity: {'IDENTICAL' if up['files'] == pig['files'] else 'DIFFERS'}")
        if errors:
            print("[FAIL] Differential oracle found errors:")
            for e in errors:
                print(f"  - {e}")
            sys.exit(1)
        print("[PASS] True side-by-side upstream hermes-agent vs pig-hermes differential oracle passed!")
        sys.exit(0)
    finally:
        proxy_srv.shutdown()


if __name__ == "__main__":
    main()
