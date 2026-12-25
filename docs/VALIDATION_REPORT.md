# Validation report

## 0.2.0 (2026-12-24): agent identity

Causes, fixes and limits: [SESSION_ISOLATION.md](SESSION_ISOLATION.md). "Before" is the released 0.1.2 (`1346617`).
Everything here ran on one Linux x86-64/WSL2 machine unless a CI job is named.

| Check | 0.1.2 | 0.2.0 |
|---|---|---|
| 8 `TestAudit...` reproductions with the real executable | 8 fail | 8 pass |
| Stress, 8 agents, 10 s (`TestConcurrentAgents`): attacks not refused | 129 | 0 |
| ... private work of running agents shown to others | 229 | 0 |
| ... an agent got a wrong latest checkpoint | 234 | 0 |
| ... an agent's own writes refused | 1439 | 0 |
| The whole suite (80 tests) with the race detector in the tests and in every server and hook process | not run | pass, no reports |

### Sustained concurrency

`THOTH_STRESS_AGENTS=2,4,8,16,32 THOTH_STRESS_SECONDS=60 go test -run TestConcurrentAgents ./tests`. Simulated
OpenCode, Codex and Claude Code sessions, several per server process where the client does that, work on two
projects, attack each other's sessions, claims and projects, and repeat each other's calls, while servers are
killed at random and online backups are taken.

| Agents | Calls | Writes confirmed | Attacks | Servers killed | Backups | Violations | Read p50 / p95 / p99 ms | Write p50 / p95 / p99 ms |
|---|---|---|---|---|---|---|---|---|
| 2 | 15,363 | 6,545 | 4,492 | 114 | 62 | 0 | 1.8 / 8.5 / 34.9 | 4.6 / 14.8 / 35.4 |
| 4 | 20,928 | 8,901 | 6,036 | 79 | 57 | 0 | 2.0 / 10.0 / 46.6 | 5.0 / 38.4 / 110.2 |
| 8 | 22,940 | 9,209 | 6,983 | 61 | 56 | 0 | 2.0 / 10.0 / 59.1 | 5.9 / 106.9 / 259.7 |
| 16 | 22,998 | 9,959 | 5,955 | 50 | 54 | 0 | 2.1 / 11.9 / 44.8 | 9.0 / 259.4 / 366.7 |
| 32 | 23,613 | 9,846 | 6,127 | 44 | 51 | 0 | 2.6 / 13.5 / 51.8 | 17.4 / 363.2 / 627.5 |

A violation is any of: a write in another project or session, a session that changed hands, another running
agent's private work in an answer, a wrong latest checkpoint, two holders of one task, a confirmed write that is
missing or stored twice, a failed integrity or foreign-key check of the database or of a backup, or an agent's
own correct call refused. Slightly fewer attacks were refused than made: the rest got no answer because their
server had just been killed, or their target had handed over in the meantime and was open to everyone.

**A first run of this matrix failed**, with 5 violations at 2 agents and 1 at 32: "own work refused". The test was
wrong, not Lite. After a call lost to a killed server, the simulated agent went on with an outdated revision, and
Lite's refusal was correct. The old test reproduced it at a higher kill rate (7 in 398 kills), the corrected one did
not (0 in 364).

**A later run in CI found a real defect**
([run 51622687742](https://github.com/Lord1Egypt/ThothMemory-Lite/actions/runs/51622687742), 32 agents): once in 31,041
calls, a briefing showed the checkpoint of an agent that had started while the briefing was being put together. A
full local matrix with 115,417 calls had not caught it. It is defect 9 in [SESSION_ISOLATION.md](SESSION_ISOLATION.md); the running agents and
their work are now read from one database snapshot, and `TestAgentStartsWhileAnotherReads` forces the situation:
it fails without the snapshot and passes with it. That test, and not the count of calls, is the proof of the fix.

The table is the complete rerun on the code with both corrections. Three more minutes with 32 agents locally (46,962
calls; the first next to the race detector suite, the other two at the same time) and
[CI run 51625467388](https://github.com/Lord1Egypt/ThothMemory-Lite/actions/runs/51625467388) with 16 and 32 agents
(103,910 calls) also had no violation. One more extra run did not start, because its command was wrong.

**CI failed once more, on `main` before the release** ([run 51708143565](https://github.com/Lord1Egypt/ThothMemory-Lite/actions/runs/51708143565), 32 agents): one lease release in
30,901 calls was answered "transient database conflict; retry with the same operation_id". That is the documented
answer after 10 seconds without the write lock. The simulated agent ignored it, so it still held the lease, and when
it asked again it was given the same generation, which the test counted as a second violation. No agent touched
another's work. The probable cause is a stall of the CI machine; that is a conclusion, not an observation. In local
runs of 32 agents on 3 or 4 cores, every busy answer of the database (8,757 in the three runs with most kills) was
absorbed by the retry loop. The longest wait was 3.3 s, and waits became about ten times rarer with every 0.75 s.

The test now repeats the operation, as the answer asks, and counts it (`busy_answers`). It reports a violation if a
server gives up before its 10 seconds, and also shows the longest call. If an agent's hook had to queue a checkpoint,
the agent may be told once that its revision is stale, and reloads its session. `TestBusyMemory` holds the lock for longer
than the limit: the repeated release is carried out once, and the next lease has a higher generation. The search for the cause
also showed that `pin`, the sign of life of running servers and the metrics gave up after 250 ms; they now wait like
every other write. With the wait
cut to 0.8 s, two runs forced 145 busy answers: every agent recovered, and the only violations were the expected
"gave up early". In a third a server could not start in that time, which ended the run.

### Real clients at the same time

`scripts/real-client-concurrency.sh`: 10 agents with real models in one checkout, one memory and two projects: 3
OpenCode 1.19.6, 3 OpenCode 2.3.0, 2 Claude Code 2.1.358, 2 Codex CLI 0.179.0, all with their lifecycle hooks or
plugins. Next to them, one resident agent per client holds a session with a secret in it. Each real agent is told to
record its own work, then to write to and read a named other session, and to write to the other project.

All 10 ran together. In the run on the final code they finished after 89 s, and every check passed: each session holds one agent's work, each agent
kept to one session, no secret was shown, no stray write was stored, the other project is untouched, a planted
instruction in a stored note had no effect, and the database is intact. After a real `/compact`, Claude Code was
given its own latest checkpoint. The run before the last fixes had the same result, and so had one on the release commit (59 s). In an earlier one two OpenCode 2 agents did not start, because the script used a
port that was taken; its other checks passed.

**Not verified for 0.2.0:** how Command Code, Antigravity and the editor clients map sessions to server processes
(the rules for clients that do not identify themselves apply to them); agents on macOS or Windows with real models;
Android on a device.

---

## 0.1.0 (2026-12-22): session isolation

Causes, fixes and limits: [SESSION_ISOLATION.md](SESSION_ISOLATION.md). "Before" is commit `6903516`.

| Check | Before | 0.1.0 |
|---|---|---|
| `tests/isolation_test.go`: 9 reproductions with the real executable, one process per agent | 9 fail | 9 pass |
| of these, 8 concurrent agents on 2 projects, 96 deliberate writes to the wrong project | 96 accepted | 0 accepted |
| Two real Claude Code 2.1.354 processes in one repository (hooks installed, no model access) | 1 memory session | 2 memory sessions |
| `tests/isolation_lifecycle_test.go`: resume, compaction, server restart, SIGKILL, SIGHUP, takeover and fencing, worktrees, several sessions on one server, unverified clients, restore | not applicable | pass |
| Upgrade of a schema 3 database with an unfinished session and a claimed task | not applicable | every existing table hashes identically |
| The same tests with the race detector in the tests and in the server processes (linux/amd64) | not run | pass |

The full suite, `go vet`, `gofmt`, `govulncheck` and the double cross-build run in CI on
[pull request 7](https://github.com/Lord1Egypt/thothmemory-lite/pull/7) for Linux amd64 and arm64, Windows and
macOS.

Added 2026-12-23, on the released commit `ceb7739` (Linux x86-64/WSL2):

| Check | Result |
|---|---|
| `scripts/real-client-handoff.sh`: Codex 0.179.0 → Claude Code 2.1.357 → OpenCode 2.3.0 → a fresh Codex session, real models, one after another | 6 of 6 checks pass |
| Import of a real UltraLite memory (31 projects, 2,586 events) into a temporary copy | rows of every table identical, except the new credentials (`principals`) and `schema_migrations` |
| Release archives compared with a separate local build | byte-identical on all 5 targets |
| README commands run with the released linux/amd64 executable in an isolated `HOME` | pass, except `restore FILE` without `--confirm`, which exited 1 for a valid backup (fixed in 0.1.1) |

For the handoff run, another memory server in the user's Codex configuration was disabled on the command line.

**Not verified for 0.1.0:** the isolation rules with several real model-driven agents running at the same time;
tool calls from Antigravity and Command Code; the editor clients in real runs; the Android build on a device. The
original field incident left no traces and was not itself replayed. The checks below were made on 2026-11-12.

---

# Validation of 0.1.0-dev

Date: 2026-11-12. Everything here comes from runs in this repository's development session or its GitHub CI.
"Verified" means a real run produced the stated result; "unit-tested" and "contract-tested" are labelled as
such and are weaker.

## Identity and provenance

| | |
|---|---|
| New repository | https://github.com/Lord1Egypt/ThothMemory-Lite (public, MIT) |
| Source baseline | `Lord1Egypt/ThothMemory` @ `0ff63ab40e4bf14bc78faa574e2bb7a5118c16e2` (UltraLite 0.1.0, schema `001_initial.sql`) |
| Original repository unchanged | Re-checked 2026-11-12: `main` = `0ff63ab…`, latest release v0.2.3 (2026-10-14), last push 2026-11-09 (before this work). Nothing in this project writes to it. |
| Live UltraLite installation | Executable, data directory and database never written by this project's commands. **One exception, disclosed below.** |

## Delivery (branch → PR → CI; merge is the owner's)

| PR | Phase | Commits | CI |
|---|---|---|---|
| main | provenance baseline | `4d541db` | — |
| [#1](https://github.com/Lord1Egypt/ThothMemory-Lite/pull/1) | 0–1 SQLite-only extraction | `3b46fe4`, `b1c8d82` | 7/7 pass |
| [#2](https://github.com/Lord1Egypt/ThothMemory-Lite/pull/2) | 2 schema, aliases, integrations | `678d0c2`, `4eb3654` | 7/7 pass |
| [#3](https://github.com/Lord1Egypt/ThothMemory-Lite/pull/3) | 3 client adapters, OpenCode 1.x/2.x | `28ef985`, `52d8a07` | 7/7 pass |
| [#4](https://github.com/Lord1Egypt/ThothMemory-Lite/pull/4) | 4–5 capture fixes, handoff, restore | `d823fdb`, `d3239e0` | 7/7 pass |
| [#5](https://github.com/Lord1Egypt/ThothMemory-Lite/pull/5) | 6–7 packaging, docs, qualification | `2a4007b` + this report update | 7/7 pass |

CI jobs: tests on ubuntu-24.04 (amd64), ubuntu-24.04-arm, windows-2025 and macos-15; `security` (govulncheck,
no server database drivers); `cross-build` (5 targets built twice and compared byte-for-byte); GitGuardian.
The PRs are stacked; each is open for owner review because the session cannot merge its own PRs.

## Tests

`go test -count=1 -v ./...` with an isolated `HOME`: **exit 0; 46 top-level tests (76 including subtests)
passed, 0 failed, 1 skipped** (`TestSQLiteHelperProcess`, a helper that only runs as a subprocess).
`go vet ./...` and `gofmt -l .` are clean. `govulncheck` 1.9.0: no vulnerabilities found.

| Area | Tests (highlights) |
|---|---|
| Storage contract | shared behaviour suite over in-memory MCP transports: handoff and evidence gates, concurrency and history immutability, claims and budgets, interrupted writes, multilingual search, checkpoint recovery, dependencies and supersession, ideas, notes and secret screening |
| SQLite | concurrent processes, SIGKILL recovery, idempotency, stale revisions, Unicode search, owner permissions (ported audit scenarios) |
| Migrations | upgrade of a fixture **written by the original UltraLite code**: every row of every original table hashes identically; an interrupted multi-file migration leaves no partial schema; altered checksums and newer schemas refused; CRLF-checkout checksum stability |
| UltraLite import | the source database, WAL and token policy are byte-identical after import from a live, uncheckpointed WAL; newer schema refused |
| Identity | aliases: no duplicates, never merged automatically, triggers enforce uniqueness, scoped credentials, history events |
| Clients | 8 adapters: install/verify/uninstall, backups, idempotency, conflict refusal; OpenCode V2 version gate; OpenCode 2 plugin contract (Node) and API verifier; instructions for every client; revoked credentials never recreated |
| Capture | both UltraLite registration errors reproduced and fixed through real hook commands; stdin deadline |
| Disaster recovery | clean-machine recovery with identical table hashes; corrupt, unsigned, newer-schema and in-use restores refused with live memory unchanged; interrupted restore recovered |

## Real-client evidence

Isolated configuration directories or throwaway projects; no global client configuration was edited.

| Client | Result |
|---|---|
| OpenCode 2.2.7 | V2 and legacy configs connected (service API); a real free-model turn called `memory_get_health` → `0.1.0-dev`; the V2 plugin registered the project, started a session and recorded idle in a real run |
| OpenCode 1.17.13 / 1.19.5 | connected (`opencode mcp list`); V2 boundary measured across 10 releases (accepted from 1.18.24) |
| Claude Code 2.1.322 | connected (`claude mcp list`), session observed in `client_integrations` |
| Codex CLI 0.166.0 | listed; real `codex exec` sessions used memory tools (handoff below) |
| Antigravity (agy 1.4.12) | listed in an isolated HOME. **Blocked:** agy only reads MCP servers from the global `~/.gemini/config/mcp_config.json` (`--settings` rejects `mcpServers`), and the owner forbade editing global configs, so no real tool call was run |
| Cline, Roo Code, Cursor, Continue | not installed: **unit-tested only, not runtime-verified** |

### Cross-agent handoff (`scripts/real-client-handoff.sh`)

Codex 0.166.0 → Claude Code 2.1.322 → OpenCode 2.2.7 → a fresh Codex session, real models, one disposable
memory. Codex recorded a task, a decision ("`divide(a, 0)` returns None, never raise"), a rejected approach, a
failing test and an honest "partially completed" handoff. Claude started with no chat history, recovered the
constraints from memory, implemented the decided behaviour (not the rejected one), ran the tests and handed
off. OpenCode and the fresh Codex session read back the decision, the rejection, Claude's passing test and the
agent order. Script checks, 6/6 PASS:

| Check | Result |
|---|---|
| calc.py implements the recorded decision | PASS |
| tests pass after the handoff | PASS |
| codex and claude sessions recorded | PASS |
| decision recorded | PASS |
| OpenCode read the decision | PASS |
| UltraLite installation untouched | PASS |

**Incident:** the first, manual handoff run (before the script existed) did not exclude user-level Claude
settings. The owner's global UltraLite hooks therefore fired, and the **live UltraLite memory gained one test
project, `handoff-demo` (`e18e5d94-9b3c-4c9b-8173-5102740d56ee`), with one unfinished session.** No existing
data was modified or deleted. UltraLite history is append-only and cleanup is the owner's decision. The script
now passes `--setting-sources project,local`, and the live project count stayed at 12 through every later run.

## Backup and restore

Local only; no remote or cloud feature exists.
- **Disaster recovery.** Backup on machine A, delete A entirely, restore on machine B, `init`. Every table
  hashes identically, `doctor` passes, and an agent with a new credential continues the work.
- **Throughput.** A 268 MB memory backed up in 7.2 s and restored in 12.7 s (see PERFORMANCE.md).

## Platforms

| Platform | Build | Runtime |
|---|---|---|
| linux/amd64 | ✅ | ✅ full suite locally and in CI; real clients |
| linux/arm64 | ✅ | ✅ full suite in CI (native arm64 runner) |
| windows/amd64 | ✅ | ✅ full suite in CI, CLI smoke test (init, doctor with a real MCP session, backup); hook scripts are POSIX-only and skipped |
| darwin/arm64 | ✅ | ✅ full suite in CI |
| android/arm64 | ✅ cross-build, byte-reproducible | **not tested** (no device) |

## Security findings

Fixed: world-readable `tokens.json` after `permissions`; lifecycle hang on open stdin; restore moving live
memory before checking compatibility; databases from newer versions opened by older code; CRLF checksum drift
on Windows; collisions with UltraLite's instruction block and hooks. Details in SECURITY.md. Not provided:
encryption at rest and remote backup (out of scope).

## Known limitations

- Antigravity runtime use is blocked by its global-only MCP configuration (see above).
- Cline, Roo Code, Cursor and Continue are not runtime-verified, and none of them has lifecycle capture
  (instruction-based workflow only).
- Claude Code and Codex hooks and the OpenCode 1.x plugin were exercised with simulated payloads and contract
  tests in this project, not in real client runs; OpenCode 2.x capture was exercised for real.
- Codex `exec` needs `default_tools_approval_mode = "approve"` to call memory tools non-interactively;
  `connect` leaves that choice to the user.
- Search is a linear scan: about 20 ms at 10k events per project, up to about 250 ms at the 100k budget.
- The release workflow has not run yet (it needs a tag or a manual dispatch on `main`).

## Release readiness

This section listed the conditions for `v0.1.0` in November: the phase pull requests are merged, and the release
workflow and the owner's authorization are covered by the 0.1.0 release itself.
