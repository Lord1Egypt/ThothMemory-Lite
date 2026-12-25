# Changelog

## 0.2.0 (2026-12-25)

### Agents are identified by their client, not by what the model passes

An independent audit of 0.1.2 found that agents sharing one MCP server process were kept apart only by the
session ID the model chose. [docs/SESSION_ISOLATION.md](docs/SESSION_ISOLATION.md) lists the nine defects found
with the tests that reproduce them, and [ADR 1](docs/adr/0001-agent-identity.md) explains the design.

- Every session of OpenCode, Codex and Claude Code is its own agent, also over a shared server.
- A running session can no longer be read, written or finished by another agent. `memory_search` and
  `memory_get_recent_activity` no longer show its checkpoints, observations and notes.
- A repeated `memory_claim_task` is confirmed only to the agent that holds the task. A claim survives a crash of
  its agent's server.
- After a compaction `memory_get_session` returns the agent's own last checkpoint, not the hook's remark.

### Added
- **Structured checkpoints.** `memory_checkpoint_session` and `memory_finish_session` take `next_action`, `blockers`,
  `task_ids` and `evidence_ids`. Checkpoints are counted per session, so the latest one no longer depends on the
  clock. Older checkpoints are returned as `legacy`.
- **Resource leases.** `memory_acquire_lease` and `memory_release_lease` for files, directories and named resources.
  They are agreements between agents and do not lock files on disk.
- **Relations.** `memory_link_records`: supports, contradicts, depends_on, resolves, validates. A resolved issue
  leaves the briefing; a search by `exact_id` returns related records.
- **Tags** from a fixed list on records, `tag` in `memory_search`, and `thoth-lite pin` for what the owner wants at the
  top of every briefing.
- **`max_bytes`** for `memory_get_project_context`; the answer says what was left out.
- **`thoth-lite metrics`**: optional local counters of tool calls. Off by default.
- **An Agent Skill**, [skills/thothmemory-lite](skills/thothmemory-lite/SKILL.md), and metadata for the MCP registry.
- Portable export format 2 for projects that use these. Projects that do not are still exported as format 1.

[docs/adr](docs/adr) has the reasons and the limits of each.

### Fixed
- The sign of life of a running server gave up after 250 ms when other agents kept the memory busy. It now waits up to
  10 seconds, like every other write.

### You need to
- **OpenCode 1:** run `thoth-lite hooks opencode` again and restart OpenCode. Until then calls about sessions and
  task claims are refused.
- **Cursor, Cline, Roo Code, Continue, Antigravity:** agents must open a session in a project before they write to
  it. The agent protocol already told them to.
- Restart running agents after replacing the executable. The first start adds schemas 5 to 9; 0.1.2 cannot open the
  memory afterwards, so take a backup first if you may want to go back.
- Optional: run `thoth-lite instructions` again for the agent protocol v4, which explains leases and relations.

## 0.1.2 (2026-12-23)

### Fixed
- Lifecycle hooks installed at user scope failed on every event in a folder that is not a Git checkout, or has
  no commit yet. They now do nothing there. A checkout that Git refuses to read, or a missing Git, is still
  reported, now with Git's own reason.
- `thoth-lite hooks claude|codex` added a second set of hooks when the user had put a shell guard in front of the
  installed ones. It now recognises them.

The database schema and the agent protocol have not changed since 0.1.0. Installed hooks need no change: replace
the executable and restart your agents. A guard of your own, such as `git rev-parse ... || exit 0;`, is no longer
needed. Without it, a session's events are also recorded while the agent is in a folder outside Git.

## 0.1.1 (2026-12-23)

### Fixed
- `thoth-lite restore FILE` without `--confirm` reported a valid backup as an error and exited with status 1. It
  now says the backup is verified and exits 0; a bad backup still fails. Unknown arguments, such as a mistyped
  `--confirm`, are refused, so a script cannot mistake a verification for a restore.
- `integrations doctor` reported Claude Code as `failed` in a folder Claude Code does not trust yet. Claude Code
  does not check servers there, so the result is now `not-run`, with Claude Code's own reason.

### Documentation
- SECURITY lists the `commandcode` credential.
- VALIDATION_REPORT and CLIENT_COMPATIBILITY include the real-client run of 2026-12-23.

The database schema and the agent protocol are the same as in 0.1.0: replace the executable and restart your
agents.

## 0.1.0 (2026-12-22)

First release.

### Agents no longer interfere with each other

Concurrent agents could be moved onto each other's project, session or task. Eight causes were reproduced and
fixed; [docs/SESSION_ISOLATION.md](docs/SESSION_ISOLATION.md) lists them with their tests and the limits.

- Every MCP server process is bound to the project of the checkout it starts in (`claude`, `codex`, `opencode`,
  `commandcode`); calls naming another project are refused. `mcp-stdio` accepts `--bind auto|cwd|none` and
  `--project-dir DIR`.
- A session has one running owner and a task claim one running holder, even when agents share a credential.
  Reusing another agent's `operation_id` no longer returns its session.
- Lifecycle hooks follow the client's own session: two windows no longer share one, `cd` into another
  repository no longer moves an agent there, and queued writes are replayed only by the client that wrote them.
- Briefings list `running_sessions` and leave out running agents' notes and checkpoints.
- New read tool `memory_get_session`; agent protocol v3; schema `004_session_isolation.sql`.
- A server whose terminal is closed (SIGHUP) now shuts down cleanly.

**If you used 0.1.0-dev:** back up, replace the executable, rerun `thoth-lite instructions` (and `thoth-lite
hooks opencode` if you use it), then restart your agents. The database is upgraded on first open and cannot be
opened by 0.1.0-dev afterwards. An agent that works across several repositories on purpose needs `--bind none`.

### Added
- Command Code client (`thoth-lite connect commandcode`): user-scope registration in
  `~/.commandcode/mcp.json` with its own `commandcode` credential, protocol in `AGENTS.md` /
  `~/.commandcode/AGENTS.md`, `integrations doctor` check through `commandcode mcp list`.
- `thoth-lite projects init-local` (checkouts without a remote) and any-event project registration in capture.
- Staged, verified restore with rollback; disaster-recovery tests; `scripts/real-client-handoff.sh`.
- Release workflow (draft releases only), benchmark `ops` mode, and documentation: ARCHITECTURE, SECURITY,
  PERFORMANCE, AUTOMATIC_MEMORY, DISASTER_RECOVERY, CLIENT_COMPATIBILITY, RELEASE_CHECKLIST, VALIDATION_REPORT.
- Client adapters for eight clients with plan/apply/backup/uninstall/verify: `connect`, `disconnect`,
  `integrations list|capabilities|doctor`. OpenCode: version-aware V2 configuration (accepted from 1.18.24,
  measured), OpenCode 2 plugin API, OpenCode 2 service-API verification.
- Per-client credentials (antigravity, cline, roo, cursor, continue added); revoked credentials are never
  recreated.
- Agent protocol v2 (`THOTH_LITE_AGENT_PROTOCOL.md`): mandatory record-every-step triggers and checkpoint
  cadence; installed for all eight clients in their native instruction files.

### Fixed
- Two configuration changes in quick succession could fail on Windows with "The file exists", because their
  backups got the same name.
- `permissions` no longer makes `tokens.json` world-readable (0644 leftover from the Docker edition).
- Lifecycle capture could hang an agent turn when the launcher left stdin open (OpenCode plugins); stdin is
  now closed by the plugins and read with a deadline.
- Lite's instruction block and hooks no longer collide with UltraLite's when both are installed.
- Schema `002_project_aliases.sql`: identity aliases so a project registered as `local:<uuid>` can later be
  reached by its Git remote without a duplicate project; owner-only `thoth-lite projects link|unlink|aliases`;
  read tool `memory_resolve_project`.
- Schema `003_client_integrations.sql`: records which MCP clients really connected (self-reported name and
  version, handshakes, last successful call), for both `initialize` and `server/discover` clients.
- Databases written by a newer `thoth-lite` are refused instead of opened; altered migrations are refused.
- `cmd/thoth-bench` (development tool) and documented search measurements; FTS5 evaluated and not adopted.
- Upgrade fixture written by the original UltraLite 0.1.0 code (`tests/testdata/ultralite-0.1.0.db`).
- `thoth-lite import-ultralite [--from DIR | --file DB]`: read-only snapshot of UltraLite memory into a new
  Lite data directory, with integrity, foreign-key and schema-compatibility checks and new credentials.
- CI on Linux amd64/arm64, Windows and macOS; govulncheck; reproducible cross-builds for
  linux/amd64, linux/arm64, windows/amd64, darwin/arm64 and android/arm64.

### Changed
- Extracted from ThothMemory UltraLite (`0ff63ab`) as a standalone module; executable renamed to
  `thoth-lite`; default data directory is `~/.local/share/thoth-lite` (`THOTH_LITE_HOME`), separate from
  UltraLite's.
- The shared behaviour suite now drives the MCP layer over in-memory transports instead of HTTP.
- Go 1.26.12, which fixes GO-2026-7049, GO-2026-7051 and GO-2026-7052 in the standard library.

### Removed
- PostgreSQL and MariaDB backends, the HTTP service and dashboard, Docker/Compose packaging and their
  dependencies.
