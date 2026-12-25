# ADR 4: Five typed relations, walked with fixed limits

Status: accepted for 0.2.0 (2026-12-24).

## Problem

`supersedes` could say that a record replaces another of its kind. It could not say that a decision settles an
issue, so settled issues stayed in every briefing until someone superseded them with another issue.

## Decision

- One tool, `link_records`: `supports`, `contradicts`, `depends_on`, `resolves`, `validates`. From a record or, for
  `supports`, `contradicts` and `validates`, from evidence; always to a record. `supersedes` stays where it is.
- Both ends are foreign keys that include the project, so the database itself refuses a link between projects.
- Relations are used, not only stored: an issue that a current record `resolves` leaves the briefing and the
  count of open issues, and returns if that record is superseded. Contradicted records are flagged. A search by
  `exact_id` returns what is related.
- That walk goes at most 3 steps and 50 records, visits each once, and reads at most 200 relations a step. A cycle
  cannot make it run on.
- Working notes of another running session do not appear at either end.
- `validates` is the author's claim. It is not an attestation and does not unlock a task state.

## Rejected

- *A graph database or query language.* Nothing here needs more than a few steps.
- *Letting any two things be linked.* Tasks have dependencies, records have evidence; a second way to say the same
  would have to be kept consistent with the first.
