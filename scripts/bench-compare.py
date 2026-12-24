#!/usr/bin/env python3
"""Compares thoth-lite executables over MCP stdio, the way clients use them.

Usage: scripts/bench-compare.py SCRATCH_DIR NAME=EXECUTABLE [NAME=EXECUTABLE ...]

Every round measures all executables one after another, so that a slow moment
of the machine does not fall on one of them only. Needs Linux (/proc) and git.
Everything happens in SCRATCH_DIR, with its own HOME. Prints JSON.
"""
import json, os, statistics, subprocess, sys, tempfile, threading, time

ROUNDS, OPS, AGENTS, BURST = 3, 150, [1, 8, 32], 4.0
CLK = os.sysconf("SC_CLK_TCK")


def pct(v):
    v = sorted(v)
    return [round(v[min(len(v) - 1, int(len(v) * p))], 2) for p in (.5, .95, .99)]


class Server:
    def __init__(self, exe, data, checkout, env):
        self.p = subprocess.Popen([exe, "--data", data, "mcp-stdio", "--token-file", data + "/.secrets/claude_token"],
                                  cwd=checkout, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
        self.n = 0
        self.rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "bench", "version": "1"}})
        self.p.stdin.write(b'{"jsonrpc":"2.0","method":"notifications/initialized"}\n')
        self.p.stdin.flush()

    def rpc(self, method, params):
        self.n += 1
        self.p.stdin.write(json.dumps({"jsonrpc": "2.0", "id": self.n, "method": method, "params": params}).encode() + b"\n")
        self.p.stdin.flush()
        while True:
            m = json.loads(self.p.stdout.readline())
            if m.get("id") == self.n:
                if "error" in m:
                    raise RuntimeError(m["error"])
                return m["result"]

    def call(self, tool, **args):
        t = time.perf_counter()
        r = self.rpc("tools/call", {"name": "memory_" + tool, "arguments": args})
        ms = (time.perf_counter() - t) * 1000
        text = r["content"][0]["text"]
        if r.get("isError"):
            raise RuntimeError(tool + ": " + text)
        return json.loads(text)["data"], ms, len(text)

    def stat(self):
        s = dict(l.split(":", 1) for l in open(f"/proc/{self.p.pid}/status"))
        f = open(f"/proc/{self.p.pid}/stat").read().rsplit(")", 1)[1].split()
        pss = sum(int(l.split()[1]) for l in open(f"/proc/{self.p.pid}/smaps_rollup") if l.startswith("Pss:"))
        return {"rss_mb": int(s["VmRSS"].split()[0]) / 1024, "peak_mb": int(s["VmHWM"].split()[0]) / 1024, "pss_mb": pss / 1024, "cpu_s": (int(f[11]) + int(f[12])) / CLK}

    def close(self):
        self.p.stdin.close()
        self.p.wait(10)


def size(data):
    return sum(os.path.getsize(f"{data}/{f}") for f in ("memory.db", "memory.db-wal") if os.path.exists(f"{data}/{f}"))


def round_of(exe, dir, checkout, head, env):
    out, data = {}, dir + "/memory"
    run = lambda *a: subprocess.run([exe, "--data", data, *a], env=env, cwd=checkout, check=True, capture_output=True)
    run("init")
    cold = []
    for _ in range(20):
        t = time.perf_counter(); run("version"); cold.append((time.perf_counter() - t) * 1000)
    out["cold_start_ms"] = cold
    start = []
    for _ in range(10):
        t = time.perf_counter(); s = Server(exe, data, checkout, env); s.call("get_health"); start.append((time.perf_counter() - t) * 1000); s.close()
    out["handshake_and_first_call_ms"] = start

    s = Server(exe, data, checkout, env)
    tools = s.rpc("tools/list", {})["tools"]
    out["tool_list_bytes"], out["tools"] = len(json.dumps(tools, separators=(",", ":"))), len(tools)
    has_session = any(t["name"] == "memory_get_session" for t in tools)  # since 0.1.0
    out["idle_rss_mb"] = s.stat()["rss_mb"]
    project = s.call("create_project", name="bench", repository="https://github.com/bench/bench.git")[0]["id"]
    mine = s.call("start_session", project_id=project, operation_id="bench-start", agent="bench", git_revision=head)[0]["id"]
    before, cpu = size(data), s.stat()["cpu_s"]
    w = {k: [] for k in ("append_event", "record_decision", "checkpoint_session")}
    body = "benchmark text of a realistic length for one step of work on a parser, with the reason and the next step. " * 2
    for i in range(OPS):
        w["append_event"].append(s.call("append_event", project_id=project, session_id=mine, operation_id=f"bench-event-{i}", body=body)[1])
        w["record_decision"].append(s.call("record_decision", project_id=project, session_id=mine, operation_id=f"bench-decision-{i}", title=f"Decision {i}", body=body)[1])
        w["checkpoint_session"].append(s.call("checkpoint_session", project_id=project, session_id=mine, operation_id=f"bench-check-{i}", expected_revision=i + 1, git_revision=head, body=body)[1])
    out["bytes_per_write"] = [(size(data) - before) / (3 * OPS)]
    r = {k: [] for k in ("get_project_context", "search", "get_session")}
    for i in range(OPS):
        _, ms, n = s.call("get_project_context", project_id=project, git_revision=head); r["get_project_context"].append(ms); out["briefing_bytes"] = n
        r["search"].append(s.call("search", project_id=project, query="parser", limit=20)[1])
        if has_session:
            r["get_session"].append(s.call("get_session", project_id=project, session_id=mine)[1])
    st = s.stat()
    out["cpu_ms_per_call"] = [(st["cpu_s"] - cpu) * 1000 / ((6 if has_session else 5) * OPS)]
    out["peak_rss_mb"] = st["peak_mb"]
    out["write_ms"], out["read_ms"] = w, r
    s.close()

    out["concurrent"] = {}
    for n in AGENTS:
        servers = [Server(exe, data, checkout, env) for _ in range(n)]
        lat, errors, stop = [], [], time.perf_counter() + BURST

        def agent(k, sv):
            try:
                me = sv.call("start_session", project_id=project, operation_id=f"start-{n}-{k}", agent="bench", git_revision=head)[0]["id"]
                i = 0
                while time.perf_counter() < stop:
                    i += 1
                    lat.append(("w", sv.call("append_event", project_id=project, session_id=me, operation_id=f"burst-{n}-{k}-{i}", body=body)[1]))
                    lat.append(("r", sv.call("get_project_context", project_id=project)[1]))
            except Exception as e:
                errors.append(str(e))
        threads = [threading.Thread(target=agent, args=x) for x in enumerate(servers)]
        [t.start() for t in threads]; [t.join() for t in threads]
        stats = [x.stat() for x in servers]
        out["concurrent"][n] = {"calls_per_s": len(lat) / BURST, "errors": errors[:3], "write_ms": [v for k, v in lat if k == "w"], "read_ms": [v for k, v in lat if k == "r"],
                                "rss_total_mb": sum(x["rss_mb"] for x in stats), "pss_total_mb": sum(x["pss_mb"] for x in stats)}
        [x.close() for x in servers]
    import sqlite3
    db = sqlite3.connect(f"file:{data}/memory.db?mode=ro", uri=True)
    out["runtime_rows"] = {t: db.execute(f"SELECT COUNT(*) FROM {t}").fetchone()[0] for (t,) in db.execute("SELECT name FROM sqlite_master WHERE type='table'") if t in ("agent_instances", "session_bindings", "task_claim_holders", "resource_leases")}
    db.close()
    return out


def merge(rounds):
    first = rounds[0]
    if isinstance(first, dict):
        return {k: merge([r[k] for r in rounds]) for k in first}
    if isinstance(first, list):
        v = [x for r in rounds for x in r]
        if not v or isinstance(v[0], str):
            return v
        return {"p50_p95_p99": pct(v), "n": len(v)} if len(v) > 5 else round(statistics.mean(v), 2)
    return round(statistics.median(rounds), 2)


def main():
    scratch, exes = os.path.abspath(sys.argv[1]), dict(a.split("=", 1) for a in sys.argv[2:])
    os.makedirs(scratch, exist_ok=True)
    home = tempfile.mkdtemp(dir=scratch)
    env = {k: v for k, v in os.environ.items() if not k.startswith(("THOTH", "CLAUDE"))} | {"HOME": home, "XDG_DATA_HOME": home + "/d", "XDG_CONFIG_HOME": home + "/c"}
    checkout = home + "/checkout"
    git = lambda *a: subprocess.run(["git", "-c", "user.name=b", "-c", "user.email=b@example.invalid", "-C", checkout, *a], check=True, capture_output=True, text=True, env=env).stdout.strip()
    os.makedirs(checkout); git("init", "-q"); git("remote", "add", "origin", "https://github.com/bench/bench.git"); git("commit", "-q", "--allow-empty", "-m", "x")
    head, rounds = git("rev-parse", "HEAD"), {n: [] for n in exes}
    for i in range(ROUNDS):
        for name in (list(exes) if i % 2 == 0 else list(exes)[::-1]):
            d = f"{home}/{name}-{i}"; os.makedirs(d)
            rounds[name].append(round_of(os.path.abspath(exes[name]), d, checkout, head, env))
    print(json.dumps({n: {"binary_bytes": os.path.getsize(exes[n]), **merge(r)} for n, r in rounds.items()}, indent=1))


main()
