# ADR 1: An agent is identified by its client program, not by what the model passes

Status: accepted for 0.2.0 (2026-12-24). Amends the isolation design of 0.1.0.

## Problem

0.1.0 made "one MCP server process" the unit of isolation. That is wrong for two clients:

- OpenCode serves all sessions of a directory over one MCP connection, and Codex can serve several threads
  over one. Their sessions were one agent to Lite. Only the `session_id` that the model chose told them apart.
- A server that found a session opened by a lifecycle hook attached to it if the credential and the checkout
  matched. With two windows in one checkout, that could be the other window's session.

An audit asked for an identity that does not depend on tool arguments, instructions, warnings or the model's
cooperation, and for refusal where there is none.

## What clients really send

Observed on the wire with a logging proxy between the client and Lite, with real clients, on 2026-12-24:

| Client | Identity the client program supplies |
|---|---|
| OpenCode 2.3.0 | `_meta["ai.opencode/sessionID"]` on every `tools/call` |
| Codex CLI 0.179.0 | `_meta.sessionId`, `_meta.threadId` and `_meta["x-codex-turn-metadata"]` on every `tools/call` |
| Claude Code 2.1.358 | nothing per call; the server's environment has `CLAUDE_CODE_SESSION_ID`, equal to the hooks' `session_id`, and both are started by the same `claude` process |
| OpenCode 1.19.6 | nothing; a plugin's `tool.execute.before` hook knows the session and may change the arguments |

A model cannot write `_meta`, an environment variable or a process ID.

## Decision

1. **One `Scope` per client session.** The server derives it from the request, before arguments are decoded.
   Sessions of one server process are separate agents with separate `agent_instances` rows. An idle one is
   dropped after an hour and recognized again by its key.
2. **OpenCode 1** gets a signed assertion. The plugin that `thoth-lite hooks opencode` generates overwrites the
   reserved argument `_thoth_session` with `v1 MAC CALL-ID SESSION-ID`, where the MAC is HMAC-SHA256 with the
   credential as key over the session, tool and call ID. The server verifies and removes it. A call ID is good
   once, so a model that copies a sibling's assertion gains nothing.
3. **Claude Code** is identified by its session ID and by its process (a hash of boot ID, process ID and start
   time). The process is needed because `/clear` starts a new conversation without restarting the server, and
   because one conversation can be resumed in two windows; it then belongs to the latest one.
4. **Fail closed.** A server that is known to be shared and is not told which session is calling refuses
   everything about sessions and task claims. Project knowledge can still be read, and decisions, issues and
   evidence recorded without a session.
5. **Nothing of a running session is shown to others**: `get_session` refuses it, and briefing, search and
   activity leave out its checkpoints, observations and notes.
6. **A client that does not say where it works** (editors) can write only in a project where it has its own open
   session.

## Alternatives rejected

- *Trust `session_id` and warn.* That is what the audit found to be insufficient.
- *A secret per memory session, passed by the model.* It ends up in transcripts, checkpoints and siblings'
  contexts, and it depends on the model.
- *One server process per session.* Lite does not decide how clients start servers.
- *MCP `Mcp-Session-Id`.* It identifies a transport, which is what is shared here, and does not exist for stdio.
- *Refusing OpenCode 1.* It would work without sessions, but the plugin hook makes full support possible.

## Consequences

- OpenCode 1 users must rerun `thoth-lite hooks opencode` once. Until then their sessions are refused with a
  message that says so.
- Identity comes from fields that clients may rename. The effect of a rename is refusal for OpenCode and one
  agent per server process for Codex, never access to another agent's work in OpenCode.
- `scripts/real-client-concurrency.sh` re-checks this with real clients and should be run when they change.
- It is still not a boundary against a hostile process of the same user, who can read the credential files.
