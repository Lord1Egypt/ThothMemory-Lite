-- ThothMemory Lite schema 6: structured checkpoints.
-- The text of a checkpoint or handoff stays in records. This adds what a
-- continuing agent needs in a form that needs no interpretation: its place in
-- the session (a counter, because clocks can jump), the next action, blockers
-- and the tasks and evidence it is about. Checkpoints written before this
-- migration have no row here and none is invented: they are read as legacy.
CREATE TABLE checkpoints(record_id TEXT NOT NULL PRIMARY KEY, project_id TEXT NOT NULL, session_id TEXT NOT NULL, sequence INTEGER NOT NULL CHECK(sequence>=1), kind TEXT NOT NULL CHECK(kind IN ('checkpoint','handoff','lifecycle')), next_action TEXT NOT NULL DEFAULT '' CHECK(length(next_action)<=1000), blockers TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(blockers) AND json_type(blockers)='array'), UNIQUE(session_id,sequence), UNIQUE(project_id,record_id), FOREIGN KEY(project_id,record_id) REFERENCES records(project_id,id), FOREIGN KEY(project_id,session_id) REFERENCES sessions(project_id,id)) STRICT;
CREATE TABLE checkpoint_tasks(project_id TEXT NOT NULL, record_id TEXT NOT NULL, task_id TEXT NOT NULL, PRIMARY KEY(record_id,task_id), FOREIGN KEY(project_id,record_id) REFERENCES checkpoints(project_id,record_id), FOREIGN KEY(project_id,task_id) REFERENCES tasks(project_id,id)) STRICT;
CREATE TABLE checkpoint_evidence(project_id TEXT NOT NULL, record_id TEXT NOT NULL, evidence_id TEXT NOT NULL, PRIMARY KEY(record_id,evidence_id), FOREIGN KEY(project_id,record_id) REFERENCES checkpoints(project_id,record_id), FOREIGN KEY(project_id,evidence_id) REFERENCES evidence(project_id,id)) STRICT;
CREATE TRIGGER checkpoint_session_matches BEFORE INSERT ON checkpoints WHEN NOT EXISTS(SELECT 1 FROM records r WHERE r.id=NEW.record_id AND r.session_id=NEW.session_id) BEGIN SELECT RAISE(ABORT,'a checkpoint belongs to the session of its record'); END;
CREATE TRIGGER immutable_checkpoints_update BEFORE UPDATE ON checkpoints BEGIN SELECT RAISE(ABORT,'history is append-only'); END;
CREATE TRIGGER immutable_checkpoints_delete BEFORE DELETE ON checkpoints BEGIN SELECT RAISE(ABORT,'history is append-only'); END;
CREATE TRIGGER immutable_checkpoint_tasks_update BEFORE UPDATE ON checkpoint_tasks BEGIN SELECT RAISE(ABORT,'history is append-only'); END;
CREATE TRIGGER immutable_checkpoint_tasks_delete BEFORE DELETE ON checkpoint_tasks BEGIN SELECT RAISE(ABORT,'history is append-only'); END;
CREATE TRIGGER immutable_checkpoint_evidence_update BEFORE UPDATE ON checkpoint_evidence BEGIN SELECT RAISE(ABORT,'history is append-only'); END;
CREATE TRIGGER immutable_checkpoint_evidence_delete BEFORE DELETE ON checkpoint_evidence BEGIN SELECT RAISE(ABORT,'history is append-only'); END;
