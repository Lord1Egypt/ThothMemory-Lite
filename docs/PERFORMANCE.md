# Performance

## 0.2.0 against earlier versions (2026-12-24)

`6903516` is the last version without session isolation. All three were built the same way (`CGO_ENABLED=0 -trimpath
-ldflags="-s -w"`, each with the Go its `go.mod` names: 1.26.11, then 1.26.12) and measured on the machine described
below, in three rounds that alternate between them.
`scripts/bench-compare.py` starts real servers and talks MCP to them, as a client does. Times are p50 / p95 / p99.

| | `6903516` | 0.1.2 | 0.2.0 |
|---|---|---|---|
| Executable, linux/amd64 | 13.53 MB | 13.68 MB | 13.86 MB |
| Cold start (`version`), ms | 5.41 / 8.36 / 13.3 | 4.88 / 5.97 / 7.19 | 4.61 / 5.71 / 5.87 |
| Start, handshake and first call, ms | 15.9 / 22.1 / 26.3 | 24.3 / 33.6 / 34.3 | 24.5 / 29.7 / 30.4 |
| Memory of an idle server / its peak | 14.7 / 23.4 MB | 16.2 / 23.7 MB | 16.6 / 24.7 MB |
| CPU per call | 3.0 ms | 3.1 ms | 3.4 ms |
| Database and WAL growth per write | 12.3 KB | 12.2 KB | 13.0 KB |
| `append_event`, ms | 3.64 / 8.33 / 10.4 | 4.12 / 6.13 / 8.05 | 3.81 / 5.65 / 7.20 |
| `record_decision`, ms | 4.00 / 8.13 / 10.5 | 4.56 / 6.25 / 8.84 | 4.24 / 5.86 / 9.19 |
| `checkpoint_session`, ms | 4.17 / 9.37 / 11.6 | 4.52 / 7.19 / 9.68 | 4.63 / 7.05 / 9.39 |
| `get_project_context`, ms | 2.10 / 3.47 / 4.23 | 2.25 / 3.44 / 3.97 | 2.92 / 4.23 / 4.68 |
| `search`, ms | 5.55 / 7.31 / 9.63 | 5.63 / 7.05 / 7.90 | 6.35 / 8.22 / 10.2 |
| `get_session`, ms | n/a | 1.09 / 1.93 / 2.18 | 1.26 / 2.53 / 3.03 |

Several agents at once, each with its own server, writing and reading without a pause:

| | `6903516` | 0.1.2 | 0.2.0 |
|---|---|---|---|
| 1 agent: calls per second | 302 | 283 | 256 |
| 1 agent: write, ms | 3.82 / 7.48 / 9.48 | 4.05 / 5.43 / 7.70 | 4.14 / 5.82 / 8.12 |
| 1 agent: read, ms | 2.14 / 3.44 / 4.52 | 2.41 / 3.67 / 4.45 | 2.96 / 4.59 / 6.22 |
| 1 agent: memory of all servers (RSS / PSS) | 23 / 23 MB | 23 / 23 MB | 24 / 23 MB |
| 8 agents: calls per second | 554 | 476 | 363 |
| 8 agents: write, ms | 6.32 / 133.2 / 266.5 | 6.84 / 184.3 / 281.5 | 9.26 / 234.3 / 283.2 |
| 8 agents: read, ms | 2.60 / 4.01 / 4.70 | 3.24 / 5.02 / 6.17 | 4.55 / 8.29 / 11.1 |
| 8 agents: memory of all servers (RSS / PSS) | 165 / 86 MB | 168 / 87 MB | 172 / 89 MB |
| 32 agents: calls per second | 454 | 378 | 366 |
| 32 agents: write, ms | 44.8 / 514.4 / 800.8 | 58.4 / 556.8 / 978.2 | 59.1 / 535.2 / 902.1 |
| 32 agents: read, ms | 3.40 / 5.19 / 6.37 | 4.82 / 7.35 / 9.41 | 6.62 / 13.4 / 18.4 |
| 32 agents: memory of all servers (RSS / PSS) | 647 / 294 MB | 659 / 297 MB | 676 / 310 MB |

Search, p50 in ms (`thoth-bench`, three projects of the given size):

| Events per project | Query | `6903516` | 0.1.2 | 0.2.0 |
|---|---|---|---|---|
| 1,000 | exact id | 0.24 | 0.25 | 0.33 |
| 1,000 | english word | 2.05 | 2.13 | 2.24 |
| 1,000 | arabic word | 2.18 | 2.22 | 2.31 |
| 1,000 | no match | 1.45 | 2.56 | 1.48 |
| 10,000 | exact id | 0.23 | 0.25 | 0.33 |
| 10,000 | english word | 19.5 | 19.6 | 20.3 |
| 10,000 | arabic word | 20.2 | 20.2 | 21.2 |
| 10,000 | no match | 15.0 | 15.7 | 14.8 |
| 100,000 | exact id | 0.25 | 0.29 | 0.41 |
| 100,000 | english word | 195.3 | 198.1 | 214.9 |
| 100,000 | arabic word | 199.1 | 198.0 | 200.7 |
| 100,000 | no match | 147.9 | 147.8 | 152.3 |

| 100,000 events per project (281 MB), median of 3 | `6903516` | 0.1.2 | 0.2.0 |
|---|---|---|---|
| Backup | 5.0 s | 5.1 s | 5.0 s |
| Restore | 7.3 s | 7.1 s | 7.5 s |

Search was measured before the last fixes, which do not touch how it searches. The machine is a laptop under WSL2, and
runs differ: an earlier run, before the last fix, gave 0.1.2 529 and 0.2.0 496 calls per second with 8 agents.

### What got slower, and why

- **Briefing: about 0.7 ms more than 0.1.2** (2.25 to 2.92 ms). It now also looks up pins, critical records, tags,
  relations, checkpoint structure and leases. It was 1.1 ms more at first; one ranking query took 0.44 ms of that and
  was replaced.
- **`get_session`: about 0.2 ms more**, for the structure of the checkpoint.
- **Search by exact ID: about 0.1 ms more**, because it returns related records.
- **Server start: about 8 ms more than `6903516`, unchanged since 0.1.2.** The server finds out which checkout it
  serves, which runs Git, before it answers.
- **8 agents** looked 24% slower than 0.1.2 in the table. Six more alternating rounds gave 400 calls per second for 0.1.2
  and 389 for 0.2.0, so most of that was noise.
- **The write-ahead log grows larger under constant load.** A briefing reads from one snapshot
  ([why](SESSION_ISOLATION.md)), and SQLite cannot start the log over while one is open. With 8 agents that never
  pause it levelled off at 49 MB, and at 29 MB without the snapshot. With half a second between their steps it was 4.6 and
  4.5 MB. It is removed when the last server closes.

### Context

What an agent has to read, in real tokens: the input tokens Claude Haiku reported for each text, less those of an empty
request, on 2026-12-24. The memory holds 40 records with text from this documentation. Other models count differently.

| Text | Bytes | Tokens |
|---|---|---|
| Tool list, 0.1.2 (27 tools) | 19,399 | 8,034 |
| Tool list, 0.2.0 (30 tools) | 21,505 | 8,528 |
| Briefing | 23,637 | 10,405 |
| Briefing, `max_bytes` 16000 | 15,625 | 6,981 |
| Briefing, `max_bytes` 8000 | 7,831 | 3,500 |
| Briefing, `max_bytes` 4000 | 3,919 | 1,810 |
| `get_session`, to continue after a compaction | 1,287 | 602 |

So 0.2.0 costs every agent 494 tokens more for its tools. `max_bytes` 8000 saves 6,905 tokens on this briefing by leaving
out the oldest rows, which the answer says. Nothing is saved unless an agent asks for it.

### Growth of the runtime tables

One row per agent and per session it opened: 42 of each after 42 sessions. Claims and leases leave no row behind when they
are released. After 30 days the rows of finished sessions and of agents nobody refers to are removed
(`TestRuntimeRowsAreRemovedAfterAMonth`). A session that is never finished keeps its row, so that it can be resumed.


## 0.1.0-dev against UltraLite (2026-11-12)

Measured on 2026-11-12 on one machine, the same as above: Intel Core i7-9750H (6 cores/12 threads), Linux
6.18 under WSL2, ext4, Go 1.26.11, `CGO_ENABLED=0 -trimpath -ldflags="-s -w"`. "UltraLite" is the original
`cmd/thothmemory-ultralite` at `0ff63ab`, built the same way on the same machine. Reproduce with
`cmd/thoth-bench` and the commands below. Expect different absolute numbers on other hardware.

## Executable and process

| Metric | Lite | UltraLite | How |
|---|---|---|---|
| Binary size (linux/amd64) | 13.51 MB | 13.25 MB | `stat` |
| Cross-built sizes (linux/arm64, windows/amd64, darwin/arm64, android/arm64) | 12.6 / 13.4 / 12.6 / 13.7 MB | n/a | CI `cross-build` job |
| Cold start (`version`, 30 runs) | p50 4.4 ms, p95 7.6 ms | p50 4.3 ms, p95 5.2 ms | `subprocess.run` timing |
| MCP stdio handshake + `memory_get_health` (`doctor`, 3 runs) | 14–16 ms | 10–11 ms | `doctor` output |
| Server memory during a session (50 tool calls) | VmHWM 18.6 MB | VmHWM 18.3 MB | `/proc/PID/status` |

The handshake is about 5 ms slower than UltraLite's because Lite durably records each client handshake in
`client_integrations` (an fsynced write). That cost buys the observed-session evidence used by
`integrations doctor`.

## Memory operations (`thoth-bench -mode ops -reps 200 -writers 4`)

Each write is one transaction with `synchronous=FULL` (fsync before the call returns).

| Operation | p50 | p95 | max |
|---|---|---|---|
| `append_event` | 2.1 ms | 6.0 ms | 16.2 ms |
| `record_decision` | 3.0 ms | 7.1 ms | 16.9 ms |
| `get_project_context` (briefing) | 0.54 ms | 0.65 ms | 1.4 ms |
| 4 concurrent writers, 800 writes | 527 writes/s sustained (each writer has its own connection pool; SQLite serializes writers, WAL lets readers continue) | | |

### Cost of session isolation (2026-12-22)

`6903516` and 0.1.0 on the same 4-core Linux x86-64 cloud machine, Go 1.27.5, `-reps 300 -writers 4`, two runs
each. Its disk confirms writes much faster than the one above, so compare only within this table.

| Operation (p50) | `6903516` | 0.1.0, no scope | 0.1.0, as an agent's server |
|---|---|---|---|
| `append_event` | 0.53 / 0.52 ms | 0.62 / 0.54 ms | 0.84 / 0.92 ms (on its own session) |
| `get_project_context` | 0.56 / 0.67 ms | 0.76 / 0.47 ms | 0.77 / 0.58 ms |
| 4 concurrent writers | 1719 / 1761 writes/s | 1806 / 1814 writes/s | not measured |

An agent's write costs about 0.3 to 0.4 ms more, in the same transaction and with the same single fsync. The
briefing shows no difference beyond noise.

## Search (`thoth-bench -events N`, 3 projects, Arabic/English/code text, limit 20)

| Events per project (+10% records) | Database | Typical query p50 | Exact ID |
|---|---|---|---|
| 1,000 | <1 MB | 2–3 ms | 0.3 ms |
| 10,000 | 28 MB | 18–25 ms | 0.2 ms |
| 100,000 (the default per-project budget) | 280 MB | 150–245 ms | 0.3 ms |

The FTS5 trigram alternative and why it was not adopted are in [SCHEMA_AUDIT.md](SCHEMA_AUDIT.md#4-search-fts5-evaluated-and-not-adopted).

## Growth, backup and restore

| Metric | Value |
|---|---|
| Database growth | about 2.6 KB per event plus record at the benchmark's text sizes (28 MB per 11,000 rows; 280 MB per 110,000) |
| Backup of a 268 MB memory (`VACUUM INTO`, integrity check, SHA-256) | 7.2 s (about 37 MB/s) |
| Restore of the same backup (SHA-256, integrity, compatibility, staged copy, migrate, check, swap) | 12.7 s (about 21 MB/s) |
| Backup of the 1.6 MB ops benchmark memory | 33 ms |

## Commands

```bash
go build -o /tmp/tb ./cmd/thoth-bench
/tmp/tb -dir "$(mktemp -d)" -events 100000 -reps 7        # search at scale
/tmp/tb -dir "$(mktemp -d)" -mode ops -reps 200 -writers 4 # operations
scripts/bench-compare.py "$(mktemp -d)" old=PATH new=PATH    # versions against each other, over MCP
```
