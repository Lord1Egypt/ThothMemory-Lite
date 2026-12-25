# ADR 6: Metrics are off, local, and only counters

Status: accepted for 0.2.0 (2026-12-24).

## Problem

Nobody could tell which tools fill an agent's context or are refused often without a proxy in between.

## Decision

- Off by default. `thoth-lite metrics on` creates a marker file in the data directory; agents that start later
  count. `metrics show` prints the last 30 days, `metrics reset` deletes all.
- Per day, project and tool: calls, refusals, failures, results, bytes returned, bytes left out of briefings, time,
  and how many calls took at most 1, 5, 20, 100 and 500 ms. No text, queries, names or session IDs.
- A server adds up in memory and writes with its heartbeat and when it exits, so a call costs no extra write. A
  killed server loses at most 5 minutes of counts.
- Rows older than 90 days are deleted. Nothing is ever sent.
- Sizes are bytes. Lite does not know the client's tokenizer and does not present a guess as a measurement.
