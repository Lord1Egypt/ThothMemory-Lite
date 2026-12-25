# ADR 2: Checkpoints have a counter and fields, next to their text

Status: accepted for 0.2.0 (2026-12-24).

## Problem

A checkpoint was a text record. "The latest one" was the one with the newest timestamp, which is wrong when a
clock jumps or two are written in the same moment. What to do next and what is blocking had to be found in
prose, and the tasks and evidence a checkpoint is about were not connected to it at all.

## Decision

- The text stays an ordinary record, so search, export and older data work as before. A row in `checkpoints`
  adds a `sequence` that counts up within the session, the kind (`checkpoint`, `handoff`, or `lifecycle` for one a
  hook wrote), `next_action` and `blockers`. Two more tables link tasks and evidence with foreign keys.
- `checkpoint_session` and `finish_session` take these as optional arguments. There is no new tool: every tool
  description costs every agent context.
- Project and session are fixed: rows cannot be changed or deleted, and a trigger refuses a checkpoint whose
  record belongs to another session.
- Continuing is deterministic: the agent's own checkpoint with the highest sequence.
- Checkpoints from before 0.2.0 get no invented row. They are returned with `"legacy": true` and without a
  sequence, and come after any that has one.

## Rejected

- *A JSON body.* Nothing would check the references, and text search would find field names.
- *Numbering old checkpoints by their timestamps.* It would present a guess as something recorded.
