# ADR 5: Agents tag, the owner pins

Status: accepted for 0.2.0 (2026-12-24).

## Problem

A briefing shows the newest records. An important old rule disappears behind a day of small decisions.

## Decision

- Records take up to 5 tags from a fixed list: critical, security, performance, architecture, testing, release,
  build, data, api, ux, operations. Free tags would differ between models and between days.
- `critical` moves a decision or issue to the front of a briefing, but only among the latest 40 and at most 3 at a
  time. It is the opinion of the agent that wrote it, and must not let that agent fill the briefing.
- Only the owner pins, with `thoth-lite pin PROJECT RECORD`: at most 10, always shown first, and never dropped
  for a size limit. There is no tool for it, so stored text cannot talk an agent into pinning it.
- `max_bytes` limits a briefing. The longest section gives up its last row first; one row of each section, the
  handoff, pins and running agents stay. The answer says how many rows and bytes were left out.
- Nothing is scored. The order is the same for the same data.

## Rejected

- *A numeric importance chosen by the model.* It is not comparable between agents and grows over time.
- *Embeddings.* They need a model and an index for what a tag and a substring search do here.
