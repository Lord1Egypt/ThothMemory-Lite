-- ThothMemory Lite schema 5: the client process behind a session.
-- One agent_instances row is now one client session, also when a client serves
-- several of them over one MCP server process. client_process identifies the
-- client program whose hook opened the session (a hash of its process ID and
-- start time), so the MCP server that same program started, and no other, can
-- attach to it. Existing rows have none, and none is invented for them.
ALTER TABLE session_bindings ADD COLUMN client_process TEXT NOT NULL DEFAULT '' CHECK(length(client_process)<=100);
CREATE INDEX session_bindings_native ON session_bindings(native_key) WHERE native_key<>'';
