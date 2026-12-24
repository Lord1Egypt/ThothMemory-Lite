# Session isolation

Several agents can use one memory at the same time: different clients, several windows of one client,
different projects, or one project from several checkouts. This page says what kept going wrong when they
did, how it was fixed, and what is not covered.

## What was reported, and what caused it

An operator saw agents on distinct projects converge on one project's work, and two agents edit the same file
([proposal of 2026-12-17](https://github.com/Lord1Egypt/thothmemory-lite/blob/research/memory-architecture-evolution/docs/research/MEMORY_ARCHITECTURE_EVOLUTION.md)).
There were no traces of that incident, so it cannot be proven which cause produced it. What can be proven is
that commit `6903516` had eight independent defects, each of which produces that behaviour. Every one is
reproduced by a `TestRepro…` test in `tests/isolation_test.go` that drives the real executable; all nine tests
fail on `6903516` and pass now.

| # | Defect in `6903516` | Effect | Fix |
|---|---|---|---|
| 1 | Hook state was stored per project and client name; the client's own session ID in the hook payload was ignored | A second Claude Code or Codex window in a project was told it had "resumed" the first one's session and to keep using it | State is keyed by the client's session |
| 2 | Hooks took the project from their working directory at every event. Claude Code runs hooks wherever the agent last changed directory to | After `cd ../other`, an agent's events went to the other project, and after compaction it was handed **the other project's briefing** | A client session keeps the checkout it started in |
| 3 | The MCP server did not know which project it served; any `project_id` from the model was accepted | A wrong ID silently read and wrote another project (96 of 96 stray writes accepted in the concurrency test) | The server is bound to the checkout it is started in; other IDs are refused |
| 4 | An `operation_id` reused by another agent of the same client replayed the stored answer of `start_session` | Two agents that both chose `start-1` received **the same session** | Only the agent that opened a session gets it back |
| 5 | A session could be written by any agent with the same credential | One agent could checkpoint or finish another's session | A session has one running owner |
| 6 | A task claim named the credential, not the agent | Two windows of one client both held one task, and edited the same files | A claim has one running holder |
| 7 | Briefings showed running sessions as unfinished work with their latest checkpoint and user request, and the protocol said "a crashed agent left them" | A new agent adopted work that was in progress | Running agents are listed as such; their notes and checkpoints stay out of other agents' briefings |
| 8 | The retry queue was replayed by whichever client ran next, with that client's credential | Queued writes were rejected and lost | Each client replays its own writes as the session that queued them |

Defect 1 was also reproduced with two real Claude Code 2.1.354 processes in one repository: one shared memory
session with `6903516`, two separate ones now.

## What an independent audit of 0.1.2 found

The audit named three weaknesses and warned that there could be more. All were reproduced on 0.1.2 (`1346617`)
before anything was changed; the tests named here fail there. Five more defects turned up on the way.

| # | Defect in 0.1.2 | Effect | Test |
|---|---|---|---|
| 1 | One server process was one agent, but OpenCode and Codex serve several sessions over one | A session could checkpoint, finish and annotate a sibling's session by passing its ID, and was given it when both chose the same `operation_id` | `TestAuditSiblingWritesToAnotherSession`, `TestAuditSiblingsReuseAnOperationID` |
| 2 | `get_session` returned a running session of another agent, with a warning | Its checkpoint could be taken for one's own, above all after a compaction | `TestAuditSiblingReadsAnotherSessionsWork`, `TestAuditAnotherProcessReadsARunningSession` |
| 3 | A server attached to any session that a hook had just opened in its checkout | With two windows starting together, one took the other's session and locked its owner out | `TestAuditServerAttachesToAnotherWindowsSession` |
| 4 | A client that does not report its checkout could write to whatever project the model named | Writes in a wrong project | `TestAuditUnverifiedClientWritesWhereItHasNoSession` |
| 5 | *Not in the audit:* `search` and `get_recent_activity` showed the checkpoints of running sessions | The same as 2, by another way | `TestAuditSiblingReadsAnotherSessionsWork` |
| 6 | *Not in the audit:* a repeated `claim_task` got the stored answer "claimed", whoever asked | Two agents believed they held one task, also on separate servers | `TestAuditReplayedClaimMakesTwoHolders` |
| 7 | *Not in the audit:* after a crash the claim still belonged to the dead server process | The same session was locked out of its own task for up to 15 minutes | `TestClaimSurvivesACrash` |
| 8 | *Not in the audit:* the hook that runs before a compaction stored its remark as the latest checkpoint | `get_session`, which agents are told to call afterwards, returned that remark and not their progress | `TestCompactionKeepsTheAgentsCheckpoint` |
| 9 | *Not in the audit:* a briefing listed the running agents and read their work in separate steps | The checkpoint of an agent that started in between was shown to others. `TestConcurrentAgents` hit this once in 31,000 calls, in CI | `TestAgentStartsWhileAnotherReads` |

The design is in [ADR 1](adr/0001-agent-identity.md). `TestConcurrentAgents` runs honest and hostile agents of
three kinds of client together, kills servers and takes backups meanwhile, and compares the database with a
ledger of what every agent was told; results are in [VALIDATION_REPORT.md](VALIDATION_REPORT.md).

## Rules

- **Project.** `claude`, `codex`, `opencode` and `commandcode` start their server in the session's directory.
  That directory's Git identity (the `origin` remote, then `git config thoth-lite.project`) is read once at
  start, before any tool call, and nothing the model says changes it. Calls that name another project are
  refused before anything is read or written. `memory_search` is the exception: a deliberate lookup by project
  ID.
- **Agent.** An agent is one session of a client, named by the client program: by request metadata (OpenCode 2,
  Codex), by a signed statement of the Lite plugin (OpenCode 1), or by the server's environment and parent
  process (Claude Code). Other clients start one server per session, and that process is the agent.
- **Session.** A session belongs to one running agent and never changes project (also enforced by a database
  trigger). While that agent runs, no other can write to it, finish it or read its checkpoints. Another agent
  can continue it only after its owner has gone, by using its ID.
- **Task claim.** While its holder is running, no other agent can claim, update or release the task. The claim
  follows the session it was made in through crashes and restarts.
- **Shared knowledge stays shared.** Decisions, issues, ideas, evidence, tasks and finished handoffs of a
  project are visible to every agent authorized for it as soon as they are recorded.
- **Unknown callers.** When OpenCode does not say which session is calling, everything about sessions and claims
  is refused. This happens with OpenCode 1 until `thoth-lite hooks opencode` has been run with this version.
- **Refusals** start with `isolation:`, say what to do instead, and are never queued or retried.

An agent counts as running until its server process exits, which is recorded at once, including when the
terminal is closed. A session on a shared server also stops counting after an hour without a call, because the
client does not report that it was closed. After a crash of the server itself or a power loss an agent counts as
running for 15 more minutes. A client whose session is resumed gets it back immediately, because its own session
ID proves it is the same client. A conversation resumed in a second window belongs to that window from then on.

## Clients whose directory says nothing

Editor extensions (Cline, Roo Code, Cursor, Continue) and Antigravity may start servers in the editor's
directory, which can belong to another window, so Lite does not trust it. For them, and for a directory that is
not an identifiable checkout, the project is *unverified*: the agent names it, and once it has an open session,
writes to a different project are refused until it opens a session there. To pin such a client, or to override
the default, edit the server's arguments in the client's configuration:

| Argument | Effect |
|---|---|
| `--project-dir DIR` | bind to the checkout at DIR |
| `--bind cwd` | trust the working directory, for any client |
| `--bind none` | never bind: one agent works across several repositories on purpose |

## Limits

- This is coordination between agents of one user, not a security boundary. It holds against confused agents and
  against models that were talked into misbehaving, because neither can change what the client program reports.
  A process of the same user can read the credential files and the database.
- Lite cannot stop two agents from editing the same file. It gives a task or a [resource lease](adr/0003-resource-leases.md)
  to one agent at a time and warns an agent that another one is running in the same checkout, but it does not lock
  files. Use one `git worktree` per agent.
- A server that Codex shares between threads tells them apart only as long as Codex sends its session ID with
  each call. If a version stops doing so, they become one agent, as in 0.1.2. OpenCode calls are refused instead.
- Subagents that a client runs inside one session are that session. Lite cannot tell them apart.
- Lifecycle events that carry no session ID (possible with OpenCode) open no memory session.
- An OpenCode configuration with an explicit `cwd` shares one server between directories. Lite then serves the
  project of that `cwd` and refuses to open sessions there for a session known to belong elsewhere. Remove `cwd`.
- Process identity is read from `/proc` on Linux and Android, from `ps` on macOS and from the process list on
  Windows. If the system refuses, only the session ID is used, and `/clear` in Claude Code needs a restart of the
  client to get its new session.
- Agents started with 0.1.2 or older keep its rules until they are restarted.
- `pkg/memorycore` callers are trusted to name their own project and session.

## The proposal, item by item

| Item | Status |
|---|---|
| P0 agent instances | Done in 0.1.0 per server process, since 0.2.0 per client session |
| P0 session binding | Done in 0.1.0 per server process, since 0.2.0 per client session |
| P1 structured checkpoints | Done in 0.2.0: [ADR 2](adr/0002-structured-checkpoints.md) |
| P1 resource claims | Done in 0.2.0, cooperative: [ADR 3](adr/0003-resource-leases.md) |
| P1 memory relations | Done in 0.2.0: [ADR 4](adr/0004-relations.md) |
| P2 tags and importance | Done in 0.2.0 as fixed tags and owner pins, without a score: [ADR 5](adr/0005-priority.md) |
| P2 retrieval metrics | Done in 0.2.0, off by default: [ADR 6](adr/0006-local-metrics.md). They count bytes, not tokens |
