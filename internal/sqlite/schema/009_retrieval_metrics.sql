-- ThothMemory Lite schema 9: optional local counters of tool calls.
-- Nothing is written here unless the owner runs `thoth-lite metrics on`. One
-- row per day, project and tool; no queries, content or identifiers of agents.
-- le_* count calls that took at most that many milliseconds.
CREATE TABLE retrieval_metrics(day TEXT NOT NULL CHECK(length(day)=10), project_id TEXT NOT NULL DEFAULT '', tool TEXT NOT NULL, calls INTEGER NOT NULL DEFAULT 0, refused INTEGER NOT NULL DEFAULT 0, failed INTEGER NOT NULL DEFAULT 0, results INTEGER NOT NULL DEFAULT 0, bytes INTEGER NOT NULL DEFAULT 0, omitted_bytes INTEGER NOT NULL DEFAULT 0, microseconds INTEGER NOT NULL DEFAULT 0, le_1 INTEGER NOT NULL DEFAULT 0, le_5 INTEGER NOT NULL DEFAULT 0, le_20 INTEGER NOT NULL DEFAULT 0, le_100 INTEGER NOT NULL DEFAULT 0, le_500 INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(day,project_id,tool)) STRICT;
