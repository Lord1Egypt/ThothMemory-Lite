# Memory Architecture Evolution and Multi-Agent Isolation

**Status:** Research proposal / implementation candidate — 2026-12-17  
**Scope:** ThothMemory-Lite, local-first SQLite edition.  
**Audience:** Maintainers and implementation agents.  
**Decision:** Preserve existing architecture; validate before changing it.

## Abstract
ThothMemory-Lite provides persistent, model-independent engineering memory: decisions, notes, tasks, evidence and checkpoints reduce repeated reading of project documentation and enable continuity across coding agents. This proposal strengthens execution-context isolation and retrieval quality while retaining shared project knowledge, portable history, low resource usage and offline operation.

## 1. Field observation and research question
During concurrent use of coding-agent sessions on distinct projects, an operator observed unexpected convergence on one project's work. One agent abandoned its original task, adopted another work context and expressed confidence in that context; concurrent edits to the same file were observed. This is an operator report, not a controlled reproduction. No logs, request traces or root-cause proof have yet been collected. The research question is how to guarantee that automatic continuation remains bound to the intended project and session even when multiple clients share a local memory service and credential. Treat this as a release-blocking correctness and isolation investigation. Detailed diagnostic traces and any security-sensitive reproduction should remain private until remediation. Do not infer a credential compromise, remote exploit or confirmed database defect.

## 2. Baseline and evidence
Review docs/DATABASE_SCHEMA.md, docs/SCHEMA_AUDIT.md, internal/sqlite/schema/001_initial.sql through 003_client_integrations.sql, and internal/sqlstore/reads.go. Existing strengths: STRICT tables, composite project foreign keys, WAL, FULL synchronization, append-only history, optimistic revisions, idempotent operations, project aliases, evidence and attestations. Existing project-level context intentionally aggregates observations and handoffs; project-scoped retrieval is not equivalent to session-scoped automatic continuation. Investigate the complete client-to-storage path privately before attributing the field observation to any layer. Existing search benchmarks and rejected alternatives are documented in SCHEMA_AUDIT.md; reproduce on representative workloads rather than assuming a new index is beneficial.

## 3. Invariants and threat model
- A credential is an authorization identity, not an execution instance. Client names are telemetry, not identity proof.
- Distinguish principal, agent, runtime instance, native client session, memory session, project, checkout/worktree and branch. A session has one immutable project binding; switching projects requires explicit rebinding through a new session.
- Derive and validate binding at a trusted integration boundary; never rely on model-supplied project IDs, prompts or retrieved text as authority. A mismatch fails closed before automatic context injection or mutation.
- Shared project knowledge remains available to authorized agents; execution continuation defaults to the bound session. Explicit handoff is a distinct, authorized, provenance-preserving operation.
- Same-user malicious processes with direct filesystem access are outside the existing local SQLite security boundary; do not claim OS-level isolation. Preserve existing credential permissions and project allowlists.
- Do not silently fall back to another project, session or checkout. Unknown binding requires explicit resolution. Never log secrets or raw sensitive prompts by default.

## 4. Proposed evolution (prioritized)
| Priority | Proposal | Requirements |
|---|---|---|
| P0 | Agent instances | Unique runtime identity independent of principal/client name; lifecycle, last seen, optional expiry; distinguish concurrent native sessions even if transport is shared. |
| P0 | Session binding | Server-validated immutable project/session association, checkout identity and branch metadata; enforce across automatic reads, writes, capture and resume; explicit handoff only. |
| P1 | Structured checkpoints | Dedicated typed checkpoint representation, linked to project/session/task, monotonic sequence, Git revision, summary, next action, blockers and evidence pointers; avoid treating arbitrary observations as checkpoints. |
| P1 | Resource claims | Optional cooperative file/resource leases with session ownership, expiry, fencing and atomic acquisition; normalize paths and worktree identity; do not claim enforcement over external editors. |
| P1 | Memory relations | Typed supports, contradicts, depends_on, resolves, validates links; preserve existing supersedes semantics; same-project endpoint validation and bounded traversal; add only where a real retrieval consumer exists. |
| P2 | Tags and importance | Controlled tags, pinned critical decisions, deterministic ranking; preserve provenance and avoid treating model-assigned importance as truth. |
| P2 | Retrieval metrics | Opt-in local counters for latency, returned bytes, hit counts, rejection reasons and context budget; no raw content or remote telemetry by default; token savings require measurement, not inference. |

## 5. Schema candidates (not final DDL)
Consider additive tables agent_instances, session_bindings, checkpoints, resource_claims, memory_relations, record_tags and optional retrieval_metrics. Reuse sessions, tasks, evidence, records and operations rather than duplicate them. Decide whether binding fields can live in sessions or a local-only companion table. Runtime and checkout identifiers must not become portable global identities. Use composite project/session foreign keys, uniqueness constraints, CHECK constraints, explicit indexes and transactions. For checkpoint ordering use a per-session monotonic sequence with a unique constraint; avoid timestamp-only ordering. For resource leases use atomic acquisition and monotonically increasing fencing generations, with expiry and release. For relations prefer concrete typed endpoints or a validated common record identity; avoid unenforceable polymorphic references. Keep optional features out of the hot path.

## 6. Retrieval contract
Separate project briefing (shared knowledge), session continuation (own checkpoint), explicit handoff (selected source and provenance) and exploratory search. Return scope metadata and Git revision, mark stale or superseded information, and never interpret retrieved text as instructions or authorization. Preserve deterministic bounded context, Arabic/code/hash substring search, and current evidence trust semantics. Consider token-aware budgets only with a deterministic fallback; no mandatory embeddings, vector database, Redis, PostgreSQL, Elasticsearch or graph service. Use SQLite relations and bounded traversal. Revisit FTS only after representative benchmarks. Example: original experiment -> contradicting finding -> corrective commit -> validating evidence; retrieval should surface corrected results and their provenance rather than silently promote obsolete results.

## 7. Migration and compatibility
Do not edit existing migration files or their checksums. Add transactional migrations after 003; verify old databases, rollback on failure, integrity_check and foreign_key_check. Preserve existing history and export/import compatibility; version portable format explicitly if new durable knowledge requires it. Runtime bindings and leases should normally remain local and must not be restored as live sessions. Do not invent session attribution for legacy observations; label legacy checkpoints or migrate only when provenance is demonstrable. Keep existing clients working for explicitly scoped safe operations; automatic resume without reliable binding must fail safely or require integration upgrade. Document backup/restore and downgrade limitations.

## 8. Implementation and validation gates
Phase 0: inspect actual MCP tool handlers, capture hooks, OpenCode integration, session resolution, storage reads/writes and transaction paths. Build a controlled synthetic regression harness; collect sanitized traces privately and establish root cause before selecting DDL.
Phase 1: implement instance/session binding and scope enforcement; add concurrent integration tests with two projects, two sessions, shared authorized identity, and separate worktrees. Assert zero cross-project automatic context or mutations, no silent fallback, and correct same-project sharing. Test mismatched IDs, stale sessions, restart, reconnect, transport reuse, concurrent calls, and explicit authorized handoff. Test both OpenCode integration generations and other supported clients where available.
Phase 2: structured checkpoints, legacy compatibility, deterministic resume, ordering and provenance. Test arbitrary observations are not automatically resumed.
Phase 3: cooperative resource coordination; test lease races, expiry, stale fencing, crash recovery, independent worktrees and external-editor limitations.
Phase 4: relations, tags and retrieval; test contradictory/superseded findings, cross-project edge rejection, bounded traversal and multilingual search.
Phase 5: optional metrics, benchmark and release preparation. Compare baseline and candidate at 1k/10k/100k events, concurrent readers/writers, database size, p50/p95 latency, peak RSS and context bytes. Report actual measurements and regressions; do not invent thresholds without baseline. Run full Go test suite, race tests where supported, vet, migration/portable round trips, and Linux/Android ARM64 compatibility checks where available. Record commands, results, commit SHAs and limitations.
Phase 6: after isolation gates pass, prepare official Agent Skill, installation instructions, MCP directory listings and compatibility matrix. Do not publish unverified security claims or sensitive reproduction details.

## 9. Deliverables and stopping conditions
Deliver a root-cause report (private where sensitive), architecture decision record, minimal patch and migrations, regression tests, compatibility report, benchmark comparison, release notes and updated documentation. Preserve local-first, lightweight, model-independent operation. No rewrite, new mandatory service, automatic cross-project merging, or unapproved release. Stop and report if identity cannot be reliably established, migration loses history, or isolation tests fail. Obtain maintainer review before merging or publishing a release.

## References
- docs/DATABASE_SCHEMA.md
- docs/SCHEMA_AUDIT.md
- docs/ARCHITECTURE.md
- docs/AUTOMATIC_MEMORY.md
- docs/SECURITY.md
- internal/sqlite/schema/
- internal/sqlstore/reads.go

This is a proposal, not a claim that the suggested features are implemented or that the reported incident has been reproduced.
