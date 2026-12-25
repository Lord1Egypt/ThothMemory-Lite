-- ThothMemory Lite schema 7: cooperative resource leases.
-- A lease tells other agents that a session is working on a file, a directory
-- or a named resource. It does not lock anything outside this database. Like
-- the tables of schema 4 this is runtime state: local, replaced in place,
-- never exported, and cleared when a backup is restored.
-- resource is what conflicts are judged by: the canonical absolute path, so
-- the same file in two worktrees is two resources, or 'logical:' and a name.
CREATE TABLE resource_leases(project_id TEXT NOT NULL, resource TEXT NOT NULL CHECK(length(resource) BETWEEN 1 AND 4200), kind TEXT NOT NULL CHECK(kind IN ('file','directory','logical')), label TEXT NOT NULL CHECK(length(label) BETWEEN 1 AND 4200), session_id TEXT NOT NULL, generation INTEGER NOT NULL CHECK(generation>=1), acquired_at TEXT NOT NULL, expires_at TEXT NOT NULL, PRIMARY KEY(project_id,resource), UNIQUE(project_id,generation), FOREIGN KEY(project_id,session_id) REFERENCES sessions(project_id,id)) STRICT;
CREATE INDEX resource_leases_session ON resource_leases(session_id);
-- The last fencing generation given out in a project. It only grows, also
-- after leases are gone, so an old holder is always recognizable.
CREATE TABLE resource_fences(project_id TEXT NOT NULL PRIMARY KEY REFERENCES projects(id), generation INTEGER NOT NULL CHECK(generation>=1)) STRICT;
CREATE TRIGGER resource_fence_grows BEFORE UPDATE ON resource_fences WHEN NEW.generation<=OLD.generation BEGIN SELECT RAISE(ABORT,'a fencing generation only grows'); END;
