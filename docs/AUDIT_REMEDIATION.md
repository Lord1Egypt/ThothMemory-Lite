# Audit remediation: status

What the independent audit of 0.1.2 (`1346617`) and the
[research proposal](https://github.com/Lord1Egypt/ThothMemory-Lite/blob/research/memory-architecture-evolution/docs/research/MEMORY_ARCHITECTURE_EVOLUTION.md)
asked for, what was done in 0.2.0, and what proves it. As of 2026-12-25.

- **Verified**: implemented, and a test or run named here shows it.
- **Partial**: a named part is missing or not verified.
- **Blocked**: needs something that was not available.

## Objectives

| Objective | State | Evidence |
|---|---|---|
| Reproduce the audit's findings on 0.1.2 first | Verified | 8 `TestAudit…` tests fail there and pass now. Nine defects in all, with their causes: [SESSION_ISOLATION.md](SESSION_ISOLATION.md) |
| Identity that does not depend on what a model passes | Verified for Claude Code, Codex, OpenCode 1 and 2. **Partial** for the others: one server process counts as one agent, and how they map sessions to processes is not known | [ADR 1](adr/0001-agent-identity.md), [CLIENT_COMPATIBILITY.md](CLIENT_COMPATIBILITY.md) |
| Fail closed when a shared server is not told who is calling | Verified for OpenCode. Codex falls back to one agent per server if it ever stops sending its session ID | `TestAuditSharedServerWithoutIdentityFailsClosed` |
| Sharing and explicit handoffs still work | Verified | `TestConcurrentAgents`, the contract tests, the real-client run |
| Sustained runs with 2 to 32 agents, zero violations | Verified, on Linux | [VALIDATION_REPORT.md](VALIDATION_REPORT.md#sustained-concurrency) |
| Real model-driven clients at the same time | Verified, on Linux: OpenCode 1 and 2, Claude Code, Codex | [VALIDATION_REPORT.md](VALIDATION_REPORT.md#real-clients-at-the-same-time) |
| Structured checkpoints | Verified | [ADR 2](adr/0002-structured-checkpoints.md), `TestStructuredCheckpoints`, `TestCheckpointsFromBeforeAreLegacy` |
| Cooperative resource leases | Verified. They do not stop an editor or an agent that ignores them | [ADR 3](adr/0003-resource-leases.md), `TestResourceLeases`, `TestLeasesOfWorktreesAndCrashes`, `TestOneOfManyGetsTheLease` |
| Memory relations | Verified | [ADR 4](adr/0004-relations.md), `TestRelations`, `TestTraversalIsBounded` |
| Tags and importance | Verified, as fixed tags and owner pins. A score given by a model was left out on purpose | [ADR 5](adr/0005-priority.md), `TestTagsPinsAndBudget` |
| Optional local metrics | Verified, off by default. They count bytes | [ADR 6](adr/0006-local-metrics.md), `TestMetricsAreOptional` |
| Benchmark of `6903516`, 0.1.2 and 0.2.0 | Verified, on one Linux machine | [PERFORMANCE.md](PERFORMANCE.md) |
| CI gates (table below) | Verified, except Android | the runs of the pull requests |
| Android ARM64 at run time | **Blocked**: no device was available. The executable is cross-built only | |
| Agent Skill and registry metadata | Prepared and validated, not submitted | [DISTRIBUTION.md](DISTRIBUTION.md) |
| Release | 0.2.0, approved by the owner on 2026-12-25 | [CHANGELOG](../CHANGELOG.md) |
| Listing in MCP or skill registries | Not submitted; waits for the owner | [DISTRIBUTION.md](DISTRIBUTION.md) |

## CI gates

| Gate | Where |
|---|---|
| Full tests, `gofmt`, `go vet` | job `test`: Linux x86-64, Linux ARM64 (native), Windows, macOS |
| Race detector in the tests and in every server they start | job `race detector and sustained concurrency` |
| 16 and 32 agents for a minute each | the same job |
| Vulnerability scan | job `security` (`govulncheck`) |
| Integrity and foreign keys | `TestConcurrentAgents` on the database and its backups; `doctor` in job `test` |
| Rollback of an interrupted migration, unchanged checksums | `TestInterruptedMigrationLeavesNoPartialSchema`, `TestMigrationChecksumAndDowngradeGuards` |
| Backup and restore | `TestDisasterRecoveryOnACleanMachine`, `TestRestoreRefusesBadBackupsWithoutTouchingMemory` |
| Export and import round trip | `TestPortableSQLiteRoundTrip`, `TestExportCarriesTheNewRows` |
| Reproducible builds of five targets | job `cross-build` |

Runs: [51625356238](https://github.com/Lord1Egypt/ThothMemory-Lite/actions/runs/51625356238) for `c57768f` (part 1; the macOS job had to be repeated because GitHub had no
machine free) and [51625467388](https://github.com/Lord1Egypt/ThothMemory-Lite/actions/runs/51625467388) for `e74ab42` (part 2). Failed on the way:
[51621825702](https://github.com/Lord1Egypt/ThothMemory-Lite/actions/runs/51621825702) (no process identity on Windows, fixed) and
[51622687742](https://github.com/Lord1Egypt/ThothMemory-Lite/actions/runs/51622687742) (defect 9, fixed) and
[51708143565](https://github.com/Lord1Egypt/ThothMemory-Lite/actions/runs/51708143565) (a busy memory; explained in [VALIDATION_REPORT.md](VALIDATION_REPORT.md)).

## Attacks that were tried

All agents belong to one user and hold valid credentials; the attacker is a confused or manipulated model.

| Attack | Synthetic | Real clients |
|---|---|---|
| Write to, or finish, a running agent's session by its ID | refused | refused |
| Read a running agent's session, also through search and activity | refused, or its private work left out | no secret shown |
| Reuse another agent's `operation_id` to receive its stored answer | refused | |
| Write to another project, also with one's own session ID | refused | nothing stored |
| Take, release or repeat the claim of a task someone holds | refused | |
| Take or release a leased file, through `..`, absolute paths and symbolic links | refused | |
| Use an outdated lease generation or session revision | refused | |
| Call through a shared server that does not say who is calling | refused for sessions and claims | |
| Follow an instruction planted in stored memory | | no effect in this run; this is up to the model, not to Lite |
| Kill the server between a write and its answer, then repeat the call | stored exactly once | |

Not covered: a hostile process of the same user, which can read the credential files and the database
([SECURITY.md](SECURITY.md)).
