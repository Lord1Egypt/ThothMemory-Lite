-- ThothMemory Lite schema 4: runtime identity and session isolation.
-- A credential says who may write; it does not say which running agent is
-- writing. These tables record that second fact, so two agents that share a
-- credential, a checkout or a project cannot take over each other's session or
-- task claim. They are local operational state, like client_integrations: rows
-- are updated in place, hold no memory content, are never exported, and are
-- cleared when a backup is restored. Sessions written before this migration
-- have no binding row, and none is invented for them.
CREATE TABLE agent_instances(id TEXT NOT NULL PRIMARY KEY CHECK(length(id)=36), principal_id TEXT NOT NULL REFERENCES principals(id), client_name TEXT NOT NULL DEFAULT '' CHECK(length(client_name)<=200), project_id TEXT REFERENCES projects(id), checkout TEXT NOT NULL DEFAULT '' CHECK(length(checkout)<=4096), started_at TEXT NOT NULL, last_seen_at TEXT NOT NULL, ended_at TEXT) STRICT;
CREATE INDEX agent_instances_seen ON agent_instances(last_seen_at);
-- instance_id is the MCP server process that writes to the session (NULL until
-- one attaches); native_key identifies the client's own session as its
-- lifecycle hooks report it (a hash, never the raw identifier).
CREATE TABLE session_bindings(session_id TEXT NOT NULL PRIMARY KEY, project_id TEXT NOT NULL, instance_id TEXT REFERENCES agent_instances(id), native_key TEXT NOT NULL DEFAULT '' CHECK(length(native_key)<=100), checkout TEXT NOT NULL DEFAULT '' CHECK(length(checkout)<=4096), bound_at TEXT NOT NULL, last_seen_at TEXT NOT NULL, released_at TEXT, FOREIGN KEY(project_id,session_id) REFERENCES sessions(project_id,id)) STRICT;
CREATE INDEX session_bindings_project ON session_bindings(project_id,last_seen_at);
CREATE INDEX session_bindings_instance ON session_bindings(instance_id);
-- tasks.claimed_by names the credential; this names the running agent behind it.
CREATE TABLE task_claim_holders(task_id TEXT NOT NULL PRIMARY KEY, project_id TEXT NOT NULL, instance_id TEXT NOT NULL REFERENCES agent_instances(id), session_id TEXT, claimed_at TEXT NOT NULL, FOREIGN KEY(project_id,task_id) REFERENCES tasks(project_id,id), FOREIGN KEY(project_id,session_id) REFERENCES sessions(project_id,id)) STRICT;
CREATE INDEX task_claim_holders_instance ON task_claim_holders(instance_id);
CREATE TRIGGER session_project_immutable BEFORE UPDATE OF project_id ON sessions WHEN NEW.project_id<>OLD.project_id BEGIN SELECT RAISE(ABORT,'a session never changes project'); END;
CREATE TRIGGER session_binding_immutable BEFORE UPDATE OF session_id,project_id ON session_bindings WHEN NEW.session_id<>OLD.session_id OR NEW.project_id<>OLD.project_id BEGIN SELECT RAISE(ABORT,'a session never changes project'); END;
