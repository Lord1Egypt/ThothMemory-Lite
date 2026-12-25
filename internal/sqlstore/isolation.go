package sqlstore

import (
	"context"
	"errors"
	"time"

	"github.com/Lord1Egypt/ThothMemory-Lite/internal/memory"
)

// ownerLive is true while a session's runtime owner is presumed to be running:
// its MCP server process, or, before one attaches, the client whose hook
// opened the session. It takes the cutoff time twice.
const ownerLive = "(b.released_at IS NULL AND ((b.instance_id IS NULL AND b.last_seen_at>=?) OR (i.ended_at IS NULL AND i.last_seen_at>=?)))"

// keepRuntime is how long rows about agents that are gone are kept.
const keepRuntime = 30 * 24 * time.Hour

func (s *Store) cutoff(now time.Time) any { return s.D.Time(now.Add(-memory.LiveWindow)) }

func truthy(v any) bool { f, _ := v.(float64); return f != 0 }

func text(v any) string { t, _ := v.(string); return t }

func binding(r memory.Row) memory.Binding {
	return memory.Binding{Instance: text(r["instance_id"]), NativeKey: text(r["native_key"]), Process: text(r["client_process"]), Checkout: text(r["checkout"]), Live: truthy(r["live"])}
}

// bindingColumns takes the cutoff time twice.
const bindingColumns = "b.instance_id,b.native_key,b.client_process,b.checkout," + ownerLive + " AS live"

func (s *Store) sessionBinding(ctx context.Context, q queryer, now time.Time, project, session string) (memory.Binding, bool, error) {
	c := s.cutoff(now)
	r, e := s.rows(ctx, q, "SELECT "+bindingColumns+" FROM session_bindings b LEFT JOIN agent_instances i ON i.id=b.instance_id WHERE b.project_id=? AND b.session_id=?", c, c, project, session)
	if e != nil || len(r) == 0 {
		return memory.Binding{}, false, e
	}
	return binding(r[0]), true, nil
}

func (t tx) SessionBinding(ctx context.Context, project, session string) (memory.Binding, bool, error) {
	return t.s.sessionBinding(ctx, t.Tx, t.now, project, session)
}

func (t tx) TouchInstance(ctx context.Context, i memory.InstanceInput) error {
	if i.ID == "" {
		return nil
	}
	now := t.ts()
	n, e := t.exec(ctx, "UPDATE agent_instances SET last_seen_at=?,ended_at=NULL,project_id=COALESCE(project_id,?),client_name=? WHERE id=? AND principal_id=?", now, nullable(i.Project), i.Client, i.ID, i.Principal)
	if e != nil || n == 1 {
		return e
	}
	// A new process: also drop runtime rows nobody can need any more. Sessions,
	// tasks and history are never touched.
	old := t.s.D.Time(t.now.Add(-keepRuntime))
	for _, q := range []string{
		"DELETE FROM session_bindings WHERE last_seen_at<? AND EXISTS(SELECT 1 FROM sessions s WHERE s.id=session_bindings.session_id AND s.finished_at IS NOT NULL)",
		"DELETE FROM task_claim_holders WHERE claimed_at<?",
		"DELETE FROM agent_instances WHERE last_seen_at<? AND NOT EXISTS(SELECT 1 FROM session_bindings b WHERE b.instance_id=agent_instances.id) AND NOT EXISTS(SELECT 1 FROM task_claim_holders h WHERE h.instance_id=agent_instances.id)",
	} {
		if _, e = t.exec(ctx, q, old); e != nil {
			return e
		}
	}
	_, e = t.exec(ctx, "INSERT INTO agent_instances(id,principal_id,client_name,project_id,checkout,started_at,last_seen_at) VALUES(?,?,?,?,?,?,?)", i.ID, i.Principal, i.Client, nullable(i.Project), i.Checkout, now, now)
	return e
}

func (t tx) BindSession(ctx context.Context, project, session string, i memory.InstanceInput, takeover bool) error {
	now := t.ts()
	// A hook reports on its session without displacing the attached server.
	_, e := t.exec(ctx, "INSERT INTO session_bindings(session_id,project_id,instance_id,native_key,client_process,checkout,bound_at,last_seen_at) VALUES(?,?,?,?,?,?,?,?)"+
		" ON CONFLICT(session_id) DO UPDATE SET last_seen_at=excluded.last_seen_at,released_at=NULL,"+
		"bound_at=CASE WHEN excluded.instance_id IS NULL OR excluded.instance_id IS session_bindings.instance_id THEN session_bindings.bound_at ELSE excluded.bound_at END,"+
		"instance_id=COALESCE(excluded.instance_id,session_bindings.instance_id),"+
		"native_key=CASE WHEN ? THEN excluded.native_key ELSE session_bindings.native_key END,"+
		"client_process=CASE WHEN ? OR session_bindings.client_process='' THEN excluded.client_process ELSE session_bindings.client_process END,"+
		"checkout=CASE WHEN ? OR session_bindings.checkout='' THEN excluded.checkout ELSE session_bindings.checkout END",
		session, project, nullable(i.ID), i.NativeKey, i.Process, i.Checkout, now, now, takeover, takeover, takeover)
	return e
}

func (t tx) NativeElsewhere(ctx context.Context, project, principal, native string) (bool, error) {
	return t.exists(ctx, "SELECT 1 FROM session_bindings b JOIN sessions s ON s.id=b.session_id WHERE b.native_key=? AND b.project_id<>? AND s.principal_id=? AND s.finished_at IS NULL", native, project, principal)
}

// ClaimHolder follows the session a task was claimed in: when that session
// moved to another instance (its client restarted, or its work was resumed
// after a crash), so did the claim.
func (t tx) ClaimHolder(ctx context.Context, project, task string) (memory.ClaimHolder, bool, error) {
	r, e := t.s.rows(ctx, t.Tx, "SELECT i.id AS instance_id,h.session_id,(i.ended_at IS NULL AND i.last_seen_at>=?) AS live,s.id IS NOT NULL AS session_open"+
		" FROM task_claim_holders h JOIN tasks t ON t.id=h.task_id LEFT JOIN sessions s ON s.id=h.session_id AND s.finished_at IS NULL LEFT JOIN session_bindings b ON b.session_id=s.id"+
		" JOIN agent_instances i ON i.id=COALESCE(b.instance_id,h.instance_id) AND i.principal_id=t.claimed_by"+
		" WHERE h.project_id=? AND h.task_id=? AND t.claim_expires_at>=?", t.s.cutoff(t.now), project, task, t.ts())
	if e != nil || len(r) == 0 {
		return memory.ClaimHolder{}, false, e
	}
	return memory.ClaimHolder{Instance: text(r[0]["instance_id"]), Session: text(r[0]["session_id"]), Live: truthy(r[0]["live"]), SessionOpen: truthy(r[0]["session_open"])}, true, nil
}

func (t tx) SetClaimHolder(ctx context.Context, project, task, instance, session string) error {
	if _, e := t.exec(ctx, "DELETE FROM task_claim_holders WHERE project_id=? AND task_id=?", project, task); e != nil || instance == "" {
		return e
	}
	_, e := t.exec(ctx, "INSERT INTO task_claim_holders(task_id,project_id,instance_id,session_id,claimed_at) VALUES(?,?,?,?,?)", task, project, instance, nullable(session), t.ts())
	return e
}

// SessionStates lists the runtime owners of unfinished sessions: every running
// one, because callers rely on it to keep agents apart, and the latest others.
func (s *Store) SessionStates(ctx context.Context, project string) ([]memory.SessionState, error) {
	now := time.Now()
	c := s.cutoff(now)
	r, e := s.rows(ctx, s.q(), "SELECT * FROM (SELECT o.*,ROW_NUMBER() OVER (ORDER BY live DESC,seen_at DESC,id) AS n FROM (SELECT s.id,s.agent_id,s.branch,MAX(b.last_seen_at,COALESCE(i.last_seen_at,'')) AS seen_at,"+bindingColumns+
		" FROM session_bindings b JOIN sessions s ON s.id=b.session_id LEFT JOIN agent_instances i ON i.id=b.instance_id"+
		" WHERE b.project_id=? AND s.finished_at IS NULL) o) WHERE live OR n<=50 ORDER BY n", c, c, project)
	if e != nil || len(r) == 0 {
		return nil, e
	}
	claims, e := s.rows(ctx, s.q(), "SELECT h.task_id,h.session_id FROM task_claim_holders h JOIN tasks t ON t.id=h.task_id WHERE h.project_id=? AND h.session_id IS NOT NULL AND t.claimed_by IS NOT NULL AND t.claim_expires_at>=? ORDER BY h.task_id", project, s.D.Time(now))
	if e != nil {
		return nil, e
	}
	leases, e := s.leases(ctx, s.q(), now, project)
	if e != nil {
		return nil, e
	}
	out := make([]memory.SessionState, len(r))
	for n, row := range r {
		out[n] = memory.SessionState{Session: text(row["id"]), Agent: text(row["agent_id"]), Branch: text(row["branch"]), LastSeen: text(row["seen_at"]), Binding: binding(row), Tasks: []string{}}
		for _, h := range claims {
			if h["session_id"] == row["id"] {
				out[n].Tasks = append(out[n].Tasks, text(h["task_id"]))
			}
		}
		for _, l := range leases {
			if l.Held && l.Session == row["id"] {
				out[n].Leases = append(out[n].Leases, memory.Row{"resource": l.Label, "resource_kind": l.Kind, "generation": l.Generation, "expires_at": l.Expires})
			}
		}
	}
	return out, nil
}

const sessionStatus = ",CASE WHEN finished_at IS NULL THEN 'incomplete' ELSE 'finished' END AS status"

// Session returns one session and the latest checkpoint it wrote itself.
// ownCheckpoint is true for what an agent wrote itself. Until 0.1.2 the hooks'
// records had the same title; those are told by their fixed first words.
const ownCheckpoint = "(title='" + memory.CheckpointTitle + "' AND body NOT LIKE 'Client is about to compact its context at %' AND body NOT LIKE 'Client compacted its context at %' AND body NOT LIKE 'Client session ended at %')"

func first(rows []memory.Row) memory.Row {
	if len(rows) == 0 {
		return nil
	}
	return rows[0]
}

func (s *Store) Session(ctx context.Context, project, session string) (memory.Row, memory.Row, error) {
	r, e := s.rows(ctx, s.q(), "SELECT "+memory.SessionColumns+sessionStatus+" FROM sessions WHERE project_id=? AND id=?", project, session)
	if e != nil || len(r) == 0 {
		return nil, nil, e
	}
	c, e := s.rows(ctx, s.q(), "SELECT "+memory.RecordColumns+" FROM records WHERE id=(SELECT record_id FROM checkpoints WHERE session_id=? AND kind<>'lifecycle' ORDER BY sequence DESC LIMIT 1)", session)
	if e != nil || len(c) > 0 {
		return r[0], first(c), errors.Join(e, s.structured(ctx, c))
	}
	// Only checkpoints from before schema 6, or only what hooks wrote.
	c, e = s.rows(ctx, s.q(), "SELECT "+memory.RecordColumns+" FROM records WHERE project_id=? AND session_id=? AND title IN ('"+memory.CheckpointTitle+"','"+memory.LifecycleTitle+"') ORDER BY "+ownCheckpoint+" DESC,(SELECT c.sequence FROM checkpoints c WHERE c.record_id=records.id) DESC,created_at DESC,id LIMIT 1", project, session)
	if e != nil || len(c) == 0 {
		return r[0], nil, e
	}
	return r[0], c[0], s.structured(ctx, c)
}

// OwnSession returns the session if it is unfinished and the client session
// native opened it, or nil. With restarted, the client says its previous run
// is over, so the server that run used no longer owns the session and process
// is the client program now. A conversation resumed in a second window belongs
// to that window: the first one's hooks get nil.
func (s *Store) OwnSession(ctx context.Context, project, session, principal, native, process string, restarted bool) (memory.Row, error) {
	b, found, e := s.sessionBinding(ctx, s.DB, time.Now(), project, session)
	if e != nil || !found || native == "" || b.NativeKey != native {
		return nil, e
	}
	if !restarted && b.Live && b.Process != "" && process != "" && b.Process != process {
		return nil, nil
	}
	r, e := s.rows(ctx, s.q(), "SELECT "+memory.SessionColumns+sessionStatus+" FROM sessions WHERE project_id=? AND id=? AND principal_id=? AND finished_at IS NULL", project, session, principal)
	if e != nil || len(r) == 0 {
		return nil, e
	}
	if restarted || !b.Live {
		if _, e = s.DB.ExecContext(ctx, "UPDATE session_bindings SET instance_id=NULL,released_at=NULL,client_process=?,last_seen_at=? WHERE session_id=? AND native_key=?", process, s.now(), session, native); e != nil {
			return r[0], s.D.Wrap(e)
		}
	}
	return r[0], nil
}

// ReleaseSession records that the client session native has ended, leaving its
// session unfinished for whoever resumes it.
func (s *Store) ReleaseSession(ctx context.Context, project, session, native string) error {
	now := s.now()
	_, e := s.DB.ExecContext(ctx, "UPDATE session_bindings SET released_at=?,last_seen_at=? WHERE project_id=? AND session_id=? AND native_key=? AND native_key<>''", now, now, project, session, native)
	return s.D.Wrap(e)
}

// SeenInstance records a sign of life of a server process between writes.
func (s *Store) SeenInstance(ctx context.Context, instance string) error {
	_, e := s.DB.ExecContext(ctx, "UPDATE agent_instances SET last_seen_at=? WHERE id=? AND ended_at IS NULL", s.now(), instance)
	return s.D.Wrap(e)
}

// EndInstance records that a server process exited: its sessions and claims no
// longer belong to a running agent.
func (s *Store) EndInstance(ctx context.Context, instance string) error {
	now := s.now()
	_, e := s.DB.ExecContext(ctx, "UPDATE agent_instances SET ended_at=?,last_seen_at=? WHERE id=?", now, now, instance)
	return s.D.Wrap(e)
}

// ForgetRuntime clears every runtime row. A restored backup describes agents
// of another time or machine; none of them is running.
func (s *Store) ForgetRuntime(ctx context.Context) error {
	t, e := s.DB.BeginTx(ctx, s.D.WriteTx)
	if e != nil {
		return s.D.Wrap(e)
	}
	defer t.Rollback()
	for _, table := range []string{"resource_leases", "task_claim_holders", "session_bindings", "agent_instances"} {
		if _, e = t.ExecContext(ctx, "DELETE FROM "+table); e != nil {
			return s.D.Wrap(e)
		}
	}
	return s.D.Wrap(t.Commit())
}
