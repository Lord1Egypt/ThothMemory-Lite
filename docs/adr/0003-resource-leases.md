# ADR 3: Resource leases are cooperative, owned by a session, and numbered

Status: accepted for 0.2.0 (2026-12-24).

## Problem

Lite kept agents out of each other's sessions and tasks, but two agents in one checkout could still edit the
same file. All it could do was warn that somebody else was there.

## Decision

- `acquire_lease` and `release_lease` for a `file`, a `directory` (covers everything below it) or a `logical`
  name such as "release notes". One transaction decides, so exactly one of many callers gets it.
- A lease belongs to a session. It counts while it has not expired (30 minutes by default, at most 240), its
  session is open and its agent is running. A crashed agent's lease is therefore free as soon as the agent no
  longer counts as running, at most 15 minutes later. Finishing the session releases all its leases.
- Each new lease has a **generation** larger than any before it in the project. Whoever comes back after its
  lease ended and names the old generation is refused and told to look at the current state first.
- Files are compared by absolute path with symbolic links resolved, so the same file in two worktrees is two
  resources, as it is on disk. Case is ignored on macOS and Windows. A relative path must stay in the checkout; a
  client that does not say where it works has to give absolute paths.
- Leases are runtime state: not exported, and cleared by a restore. The generation counter is kept and starts from
  the clock, so that it also grows after an older backup was restored.
- `running_sessions` in a briefing shows what others have leased.

## What this does not do

**It locks nothing on disk.** An editor, a script, or an agent that does not ask can change a leased file. The
generation protects the lease table and tells a late agent that it is late; a file system does not check it.

## Rejected

- *Lock files or `flock`.* They would also be cooperative, leave litter after a crash, and write into the
  user's repository.
- *Leasing automatically on every edit through hooks.* Only some clients have such hooks, and it would block
  people's agents in cases nobody asked about.
