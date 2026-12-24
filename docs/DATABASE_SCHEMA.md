# Database schema

One SQLite file (`memory.db`) in the data directory. Migrations are embedded in the executable
(`internal/sqlite/schema/`) and applied on open. The rationale for every table is in
[SCHEMA_AUDIT.md](SCHEMA_AUDIT.md).

| Migration | Adds |
|---|---|
| `001_initial.sql` | The UltraLite 0.1.0 schema, unchanged: `principals`, `projects`, `agents`, `sessions`, `tasks`, `task_dependencies`, `evidence`, `attestations`, `events`, `records`, `operations`, `imports`, append-only triggers |
| `002_project_aliases.sql` | `project_aliases` and identity-uniqueness triggers |
| `003_client_integrations.sql` | `client_integrations` |
| `004_session_isolation.sql` | `agent_instances`, `session_bindings`, `task_claim_holders`, and a trigger that keeps a session in its project |
| `005_native_sessions.sql` | `session_bindings.client_process` and an index for finding a client session's open session |
| `006_checkpoints.sql` | `checkpoints`, `checkpoint_tasks`, `checkpoint_evidence` (append-only) |
| `007_resource_leases.sql` | `resource_leases`, `resource_fences` |
| `008_relations_tags.sql` | `memory_relations`, `record_tags` (append-only), `record_pins` |
| `009_retrieval_metrics.sql` | `retrieval_metrics` |

## Connection settings

Every connection uses `foreign_keys=ON`, `journal_mode=WAL` (readers never block the writer),
`synchronous=FULL` (each commit is fsynced), `trusted_schema=OFF`, `busy_timeout=250 ms` per attempt with
application retries up to 10 s (`THOTH_SQLITE_BUSY_MS`), and `BEGIN IMMEDIATE` for writes. At most 4
connections per process. Files are created owner-only (0600; the directory is 0700).

## Tables added by Lite

### `project_aliases`

| Column | Type | Notes |
|---|---|---|
| `identity` | TEXT PK | canonical identity (`host/path` or `local:<uuid>`), 1–1000 chars |
| `project_id` | TEXT | FK `projects(id)` |
| `principal_id` | TEXT | FK `principals(id)`: who linked it (the local owner) |
| `created_at` | TEXT | UTC |

Triggers: an alias may not equal any `projects.repository`; a project may not be created with, or changed
to, a repository that is an alias; alias rows cannot be updated.

### `client_integrations`

| Column | Type | Notes |
|---|---|---|
| `principal_id` | TEXT | FK `principals(id)`; with `client_name`, the primary key |
| `client_name` | TEXT | client's self-reported MCP implementation name |
| `client_version` | TEXT | self-reported version (≤100 chars) |
| `transport` | TEXT | `stdio` or `in-process` |
| `first_seen_at`, `last_handshake_at` | TEXT | UTC |
| `last_operation_at` | TEXT NULL | last successful tool call, written when the session ends |
| `handshakes` | INTEGER | sessions that identified this client |

Self-reported names and versions are data, not proof; they show that a client completed an MCP session
with this memory.

### Tables of 0.2.0

| Table | Key | Holds | Exported |
|---|---|---|---|
| `checkpoints` | `record_id` | the structured part of a checkpoint record: session, `sequence` (unique per session), kind, `next_action`, `blockers` | yes |
| `checkpoint_tasks`, `checkpoint_evidence` | record and task or evidence | what a checkpoint is about | yes |
| `resource_leases` | project and canonical resource name | kind, label, owning session, `generation`, expiry | no, cleared by a restore |
| `resource_fences` | `project_id` | the last generation given out; a trigger lets it only grow | no, kept by a restore |
| `memory_relations` | `id` | relation, from a record or evidence, to a record | yes |
| `record_tags` | record and tag | tags from a fixed list, checked by the database | yes |
| `record_pins` | `record_id` | what the owner pinned on this installation | no |
| `retrieval_metrics` | day, project and tool | counters, only while metrics are on; 90 days | no |

Every reference includes the project, so a row cannot point into another one. Portable exports are version 2 when a
project has rows in an exported table of 0.2.0, and otherwise version 1, which older releases can read. Lite reads both.

### `agent_instances`, `session_bindings`, `task_claim_holders`

Runtime state of [session isolation](SESSION_ISOLATION.md): which running agent is behind a credential. These
rows are updated in place, hold no memory content, are not part of portable exports, and are cleared when a
backup is restored. After 30 days, rows of finished sessions, claims and agents nothing refers to are removed.

| Table | Key | Holds |
|---|---|---|
| `agent_instances` | `id` (one per client session on an MCP server process) | credential, self-reported client name, bound project, checkout, `last_seen_at`, `ended_at` |
| `session_bindings` | `session_id` | the owning `instance_id`, `native_key` (hash of the client's own session ID), `client_process` (hash that identifies the running client program), checkout, `last_seen_at`, `released_at` |
| `task_claim_holders` | `task_id` | the `instance_id` and session holding the claim that `tasks.claimed_by` records per credential |

A process is written to `agent_instances` with its first write, not when it starts, so read-only use writes
nothing here. While it has written something, it refreshes `last_seen_at` every 5 minutes.
