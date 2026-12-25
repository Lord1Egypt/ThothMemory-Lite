-- ThothMemory Lite schema 8: relations between records, controlled tags, pins.
-- Relations are claims by whoever recorded them, like the records themselves.
-- Both ends are real rows of one project; replacing a record stays with
-- records.supersedes. The writer keeps a relation from being stored twice; an
-- index does not, because merging two copies of a project may bring both.
CREATE TABLE memory_relations(id TEXT NOT NULL PRIMARY KEY CHECK(length(id)=36), project_id TEXT NOT NULL, relation TEXT NOT NULL CHECK(relation IN ('supports','contradicts','depends_on','resolves','validates')), from_record_id TEXT, from_evidence_id TEXT, to_record_id TEXT NOT NULL, principal_id TEXT NOT NULL REFERENCES principals(id), agent_id TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, CHECK((from_record_id IS NULL)<>(from_evidence_id IS NULL)), CHECK(from_record_id IS NULL OR from_record_id<>to_record_id), CHECK(from_evidence_id IS NULL OR relation IN ('supports','contradicts','validates')), FOREIGN KEY(project_id,from_record_id) REFERENCES records(project_id,id), FOREIGN KEY(project_id,from_evidence_id) REFERENCES evidence(project_id,id), FOREIGN KEY(project_id,to_record_id) REFERENCES records(project_id,id)) STRICT;
CREATE INDEX memory_relations_to ON memory_relations(to_record_id,relation);
CREATE INDEX memory_relations_from ON memory_relations(from_record_id);
CREATE INDEX memory_relations_evidence ON memory_relations(from_evidence_id);
CREATE TRIGGER immutable_memory_relations_update BEFORE UPDATE ON memory_relations BEGIN SELECT RAISE(ABORT,'history is append-only'); END;
CREATE TRIGGER immutable_memory_relations_delete BEFORE DELETE ON memory_relations BEGIN SELECT RAISE(ABORT,'history is append-only'); END;
CREATE TABLE record_tags(project_id TEXT NOT NULL, record_id TEXT NOT NULL, tag TEXT NOT NULL CHECK(tag IN ('critical','security','performance','architecture','testing','release','build','data','api','ux','operations')), PRIMARY KEY(record_id,tag), FOREIGN KEY(project_id,record_id) REFERENCES records(project_id,id)) STRICT;
CREATE INDEX record_tags_project ON record_tags(project_id,tag);
CREATE TRIGGER immutable_record_tags_update BEFORE UPDATE ON record_tags BEGIN SELECT RAISE(ABORT,'history is append-only'); END;
CREATE TRIGGER immutable_record_tags_delete BEFORE DELETE ON record_tags BEGIN SELECT RAISE(ABORT,'history is append-only'); END;
-- What the owner put at the top of every briefing of this installation.
CREATE TABLE record_pins(project_id TEXT NOT NULL, record_id TEXT NOT NULL PRIMARY KEY, pinned_at TEXT NOT NULL, FOREIGN KEY(project_id,record_id) REFERENCES records(project_id,id)) STRICT;
CREATE INDEX record_pins_project ON record_pins(project_id,pinned_at);
