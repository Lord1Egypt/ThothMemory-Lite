# Session isolation

Several agents can use one memory at the same time: different clients, several windows of one client,
different projects, or one project from several checkouts. This page says what kept going wrong when they
did, what 0.1.0 changes, and what it does not cover.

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

## Rules

- **Project.** `claude`, `codex`, `opencode` and `commandcode` start one server per session in the session's
  directory. That directory's Git identity (the `origin` remote, then `git config thoth-lite.project`) is read
  once at start, before any tool call, and nothing the model says changes it. Calls that name another project
  are refused before anything is read or written. `memory_search` is the exception: a deliberate lookup by
  project ID.
- **Session.** A session belongs to one running agent and never changes project (also enforced by a database
  trigger). Another agent can continue it only after its owner has gone, by using its ID.
- **Task claim.** While its holder is running, no other agent can claim, update or release the task.
- **Shared knowledge stays shared.** Decisions, issues, ideas, evidence, tasks and finished handoffs of a
  project are visible to every agent authorized for it.
- **Refusals** start with `isolation:`, say what to do instead, and are never queued or retried.

An agent counts as running until its server process exits, which is recorded at once, including when the
terminal is closed. After a crash of the server itself or a power loss it counts as running for 15 more
minutes. A client with hooks gets its session back immediately when it is resumed, because its own session ID
proves it is the same client.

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

- This is coordination between well-behaved agents of one user, not a security boundary. A process of the same
  user can read the credential files and the database.
- Lite cannot stop two agents from editing the same file. It gives a task to one agent at a time and warns an
  agent that another one is running in the same checkout. Use one `git worktree` per agent.
- OpenCode serves all its sessions over one server process. Lite keeps their sessions apart, but if a model
  passes a sibling session's ID, the server cannot tell. Plugins installed by 0.1.0-dev do not report the
  session at all: rerun `thoth-lite hooks opencode`.
- `pkg/memorycore` callers are trusted to name their own project and session.

## The proposal, item by item

| Item | Status in 0.1.0 |
|---|---|
| P0 agent instances | Done: `agent_instances` |
| P0 session binding | Done: `session_bindings`, enforced in reads, writes, capture and resume |
| P1 structured checkpoints | Partly: `memory_get_session` returns a session's own latest checkpoint. No separate table |
| P1 resource claims | Partly: task claims have one running holder. No file or path leases |
| P1 memory relations | Not done: not needed to stop the interference |
| P2 tags and importance | Not done |
| P2 retrieval metrics | Not done |
