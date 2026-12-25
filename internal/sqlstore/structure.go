package sqlstore

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/Lord1Egypt/ThothMemory-Lite/internal/memory"
)

// notSuperseded is true while the record with alias r has no replacement.
func notSuperseded(r string) string {
	return "NOT EXISTS(SELECT 1 FROM records n WHERE n.supersedes=" + r + ".id)"
}

// unresolved is true for records nothing current claims to have resolved.
const unresolved = "(r.kind<>'issue' OR NOT EXISTS(SELECT 1 FROM memory_relations m LEFT JOIN records f ON f.id=m.from_record_id WHERE m.to_record_id=r.id AND m.relation='resolves' AND NOT EXISTS(SELECT 1 FROM records n WHERE n.supersedes=f.id)))"

// currentWork selects decisions and issues that still hold, newest first.
var currentWork = "SELECT " + prefixed("r", memory.RecordColumns) + " FROM records r WHERE r.project_id=? AND r.kind IN ('decision','issue') AND " + notSuperseded("r") + " AND " + unresolved + " ORDER BY r.created_at DESC,r.id LIMIT 8"

// criticalWork selects those tagged critical by their author, if they are among
// the project's latest 40. More than three would let one agent fill the briefing.
var criticalWork = "SELECT " + prefixed("r", memory.RecordColumns) + " FROM record_tags t JOIN records r ON r.id=t.record_id WHERE t.project_id=? AND t.tag='critical' AND r.kind IN ('decision','issue') AND " + notSuperseded("r") + " AND " + unresolved +
	" AND r.created_at>=COALESCE((SELECT created_at FROM records WHERE project_id=? AND kind IN ('decision','issue') ORDER BY created_at DESC LIMIT 1 OFFSET 39),'') ORDER BY r.created_at DESC,r.id LIMIT 3"

// lead puts the rows of first before those of rest that it does not hold.
func lead(first, rest []memory.Row, limit int) []memory.Row {
	if len(first) == 0 {
		return rest
	}
	_, have := ids(first)
	for _, r := range rest {
		if len(first) < limit && have[text(r["id"])] == nil {
			first = append(first, r)
		}
	}
	return first
}

func (t tx) InsertCheckpoint(ctx context.Context, c memory.CheckpointInput) (int64, error) {
	var n int64
	if e := t.QueryRowContext(ctx, "SELECT COALESCE(MAX(sequence),0)+1 FROM checkpoints WHERE session_id=?", c.Session).Scan(&n); e != nil {
		return 0, t.s.D.Wrap(e)
	}
	blockers := []byte("[]")
	if len(c.Blockers) > 0 {
		blockers, _ = json.Marshal(c.Blockers)
	}
	if _, e := t.exec(ctx, "INSERT INTO checkpoints(record_id,project_id,session_id,sequence,kind,next_action,blockers) VALUES(?,?,?,?,?,?,?)", c.Record, c.Project, c.Session, n, c.Kind, c.NextAction, string(blockers)); e != nil {
		return 0, e
	}
	for _, id := range c.Tasks {
		if _, e := t.exec(ctx, "INSERT INTO checkpoint_tasks(project_id,record_id,task_id) VALUES(?,?,?)", c.Project, c.Record, id); e != nil {
			return 0, e
		}
	}
	for _, id := range c.Evidence {
		if _, e := t.exec(ctx, "INSERT INTO checkpoint_evidence(project_id,record_id,evidence_id) VALUES(?,?,?)", c.Project, c.Record, id); e != nil {
			return 0, e
		}
	}
	return n, nil
}

func (t tx) InsertTags(ctx context.Context, project, record string, tags []string) error {
	for _, tag := range tags {
		if _, e := t.exec(ctx, "INSERT INTO record_tags(project_id,record_id,tag) VALUES(?,?,?)", project, record, tag); e != nil {
			return e
		}
	}
	return nil
}

func (t tx) Has(ctx context.Context, table, project, id string) (bool, error) {
	switch table {
	case "records", "evidence", "tasks":
		return t.exists(ctx, "SELECT 1 FROM "+table+" WHERE project_id=? AND id=?", project, id)
	}
	panic("unknown table " + table)
}

func (t tx) InsertRelation(ctx context.Context, r memory.RelationInput) (memory.Row, error) {
	const columns = "id,project_id,relation,COALESCE(from_record_id,from_evidence_id) AS from_id,to_record_id AS to_id,principal_id,agent_id,created_at"
	old, e := t.s.rows(ctx, t.Tx, "SELECT "+columns+" FROM memory_relations WHERE project_id=? AND to_record_id=? AND relation=? AND COALESCE(from_record_id,from_evidence_id)=? LIMIT 1", r.Project, r.To, r.Relation, r.FromRecord+r.FromEvidence)
	if e != nil {
		return nil, e
	}
	if len(old) > 0 {
		old[0]["duplicate"] = true
		return old[0], nil
	}
	id := memory.NewID()
	if _, e = t.exec(ctx, "INSERT INTO memory_relations(id,project_id,relation,from_record_id,from_evidence_id,to_record_id,principal_id,agent_id,created_at) VALUES(?,?,?,?,?,?,?,?,?)",
		id, r.Project, r.Relation, nullable(r.FromRecord), nullable(r.FromEvidence), r.To, r.Principal, r.Agent, t.ts()); e != nil {
		return nil, e
	}
	return t.s.one(ctx, t.Tx, "SELECT "+columns+" FROM memory_relations WHERE id=?", id)
}

func (s *Store) leases(ctx context.Context, q queryer, now time.Time, project string) ([]memory.Lease, error) {
	c := s.cutoff(now)
	// A session without a runtime owner on record was written by a trusted
	// local caller; only its lease's own time limit applies.
	r, e := s.rows(ctx, q, "SELECT l.resource,l.kind,l.label,l.session_id,l.generation,l.expires_at,s.agent_id,(l.expires_at>? AND s.finished_at IS NULL AND (b.session_id IS NULL OR "+ownerLive+")) AS live"+
		" FROM resource_leases l JOIN sessions s ON s.id=l.session_id LEFT JOIN session_bindings b ON b.session_id=l.session_id LEFT JOIN agent_instances i ON i.id=b.instance_id WHERE l.project_id=? ORDER BY l.generation", s.D.Time(now), c, c, project)
	if e != nil {
		return nil, e
	}
	out := make([]memory.Lease, len(r))
	for n, row := range r {
		generation, _ := row["generation"].(float64)
		out[n] = memory.Lease{Resource: text(row["resource"]), Kind: text(row["kind"]), Label: text(row["label"]), Session: text(row["session_id"]), Agent: text(row["agent_id"]), Generation: int64(generation), Expires: text(row["expires_at"]), Held: truthy(row["live"])}
	}
	return out, nil
}

func (t tx) Leases(ctx context.Context, project string) ([]memory.Lease, error) {
	return t.s.leases(ctx, t.Tx, t.now, project)
}

func (t tx) SaveLease(ctx context.Context, project string, l memory.Lease, expires time.Time) (string, error) {
	_, e := t.exec(ctx, "INSERT INTO resource_leases(project_id,resource,kind,label,session_id,generation,acquired_at,expires_at) VALUES(?,?,?,?,?,?,?,?)"+
		" ON CONFLICT(project_id,resource) DO UPDATE SET kind=excluded.kind,label=excluded.label,generation=excluded.generation,expires_at=excluded.expires_at WHERE session_id=excluded.session_id",
		project, l.Resource, l.Kind, l.Label, l.Session, l.Generation, t.ts(), t.s.D.Time(expires))
	return memory.Timestamp(expires), e
}

func (t tx) DropLease(ctx context.Context, project, resource string) error {
	_, e := t.exec(ctx, "DELETE FROM resource_leases WHERE project_id=? AND resource=?", project, resource)
	return e
}

func (t tx) DropLeasesOf(ctx context.Context, project, session string) error {
	_, e := t.exec(ctx, "DELETE FROM resource_leases WHERE project_id=? AND session_id=?", project, session)
	return e
}

// NextFence starts from the clock, so that generations also keep growing
// after an older backup was restored.
func (t tx) NextFence(ctx context.Context, project string) (int64, error) {
	var n int64
	e := t.QueryRowContext(ctx, "INSERT INTO resource_fences(project_id,generation) VALUES(?,?) ON CONFLICT(project_id) DO UPDATE SET generation=MAX(resource_fences.generation+1,excluded.generation) RETURNING generation", project, t.now.Unix()).Scan(&n)
	return n, t.s.D.Wrap(e)
}

// ids lists the rows' IDs and finds rows by ID; a pinned record can be in a
// briefing twice.
func ids(rows []memory.Row) ([]string, map[string][]memory.Row) {
	list, by := []string{}, map[string][]memory.Row{}
	for _, r := range rows {
		id := text(r["id"])
		if by[id] == nil {
			list = append(list, id)
		}
		by[id] = append(by[id], r)
	}
	return list, by
}

// structured adds what schema 6 knows about checkpoints and handoffs. Older
// ones are marked legacy: their place in the session was never recorded.
func (s *Store) structured(ctx context.Context, rows []memory.Row) error {
	if len(rows) == 0 {
		return nil
	}
	list, by := ids(rows)
	found, e := s.rows(ctx, s.q(), "SELECT record_id,sequence,kind,next_action,blockers,"+
		"(SELECT json_group_array(task_id) FROM checkpoint_tasks t WHERE t.record_id=c.record_id) AS task_ids,"+
		"(SELECT json_group_array(evidence_id) FROM checkpoint_evidence v WHERE v.record_id=c.record_id) AS evidence_ids"+
		" FROM checkpoints c WHERE record_id IN ("+in(len(list))+")", anyArgs(list)...)
	if e != nil {
		return e
	}
	for _, c := range found {
		for _, r := range by[text(c["record_id"])] {
			r["sequence"], r["checkpoint_kind"] = c["sequence"], c["kind"]
			if c["next_action"] != "" {
				r["next_action"] = c["next_action"]
			}
			for _, k := range []string{"blockers", "task_ids", "evidence_ids"} {
				if v, _ := c[k].([]any); len(v) > 0 {
					r[k] = v
				}
			}
		}
	}
	for _, r := range rows {
		if r["sequence"] == nil && r["session_id"] != nil && (r["kind"] == "handoff" || r["title"] == memory.CheckpointTitle || r["title"] == memory.LifecycleTitle) {
			r["legacy"] = true
		}
	}
	return nil
}

// annotate adds the tags of records and whether a current record says that it
// resolves or contradicts them. Only what applies is added.
func (s *Store) annotate(ctx context.Context, project string, hide []string, rows []memory.Row) error {
	if len(rows) == 0 {
		return nil
	}
	list, by := ids(rows)
	tags, e := s.rows(ctx, s.q(), "SELECT record_id,tag FROM record_tags WHERE record_id IN ("+in(len(list))+") ORDER BY tag", anyArgs(list)...)
	if e != nil {
		return e
	}
	for _, t := range tags {
		for _, r := range by[text(t["record_id"])] {
			have, _ := r["tags"].([]string)
			r["tags"] = append(have, text(t["tag"]))
		}
	}
	hidden, args := withoutNotesOf(hide, "f.", "f.kind")
	flags, e := s.rows(ctx, s.q(), "SELECT DISTINCT m.to_record_id AS id,m.relation FROM memory_relations m LEFT JOIN records f ON f.id=m.from_record_id WHERE m.project_id=? AND m.relation IN ('contradicts','resolves') AND m.to_record_id IN ("+in(len(list))+") AND "+notSuperseded("f")+hidden, append(append([]any{project}, anyArgs(list)...), args...)...)
	if e != nil {
		return e
	}
	for _, f := range flags {
		for _, r := range by[text(f["id"])] {
			if f["relation"] == "resolves" {
				r["resolved"] = true
			} else {
				r["contradicted"] = true
			}
		}
	}
	return nil
}

func (s *Store) Edges(ctx context.Context, project string, list, hide []string) ([]memory.Edge, error) {
	at := "IN (" + in(len(list)) + ")"
	hidden := func(alias string) (string, []any) { return withoutNotesOf(hide, alias+".", alias+".kind") }
	f, fa := hidden("f")
	g, ga := hidden("g")
	args := []any{project}
	args = append(append(append(args, anyArgs(list)...), anyArgs(list)...), anyArgs(list)...)
	args = append(append(append(args, fa...), ga...), project)
	args = append(append(append(append(args, anyArgs(list)...), anyArgs(list)...), fa...), ga...)
	r, e := s.rows(ctx, s.q(), "SELECT m.relation AS relation,COALESCE(m.from_record_id,m.from_evidence_id) AS from_id,m.to_record_id AS to_id,m.created_at AS created_at FROM memory_relations m JOIN records g ON g.id=m.to_record_id LEFT JOIN records f ON f.id=m.from_record_id"+
		" WHERE m.project_id=? AND (m.to_record_id "+at+" OR m.from_record_id "+at+" OR m.from_evidence_id "+at+")"+f+g+
		" UNION ALL SELECT 'supersedes',f.id,g.id,f.created_at FROM records f JOIN records g ON g.id=f.supersedes WHERE f.project_id=? AND (f.id "+at+" OR g.id "+at+")"+f+g+
		" ORDER BY created_at DESC,from_id,to_id,relation LIMIT 200", args...)
	if e != nil {
		return nil, e
	}
	out := make([]memory.Edge, len(r))
	for i, x := range r {
		out[i] = memory.Edge{Relation: text(x["relation"]), From: text(x["from_id"]), To: text(x["to_id"])}
	}
	return out, nil
}

func (s *Store) Titles(ctx context.Context, project string, list []string) ([]memory.Row, error) {
	args := append(append(append([]any{project}, anyArgs(list)...), project), anyArgs(list)...)
	return s.rows(ctx, s.q(), "SELECT r.id,r.kind,SUBSTR(r.title,1,200) AS title,EXISTS(SELECT 1 FROM records n WHERE n.supersedes=r.id) AS superseded FROM records r WHERE r.project_id=? AND r.id IN ("+in(len(list))+")"+
		" UNION ALL SELECT id,'evidence',outcome||': '||SUBSTR(locator,1,200),0 FROM evidence WHERE project_id=? AND id IN ("+in(len(list))+")", args...)
}

// Pin puts a record at the top of every briefing, or takes it off. It is the
// owner's tool: agents can only tag their own records.
func (s *Store) Pin(ctx context.Context, project, record string, on bool) error {
	t, e := s.DB.BeginTx(ctx, s.D.WriteTx)
	if e != nil {
		return s.D.Wrap(e)
	}
	defer t.Rollback()
	if !on {
		r, e := t.ExecContext(ctx, "DELETE FROM record_pins WHERE project_id=? AND record_id=?", project, record)
		if e != nil {
			return s.D.Wrap(e)
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return errNotPinned
		}
		return s.D.Wrap(t.Commit())
	}
	var known bool
	var pins int
	if e = t.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM records WHERE project_id=? AND id=?),(SELECT COUNT(*) FROM record_pins WHERE project_id=? AND record_id<>?)", project, record, project, record).Scan(&known, &pins); e != nil {
		return s.D.Wrap(e)
	}
	if !known {
		return errNoRecord
	}
	if pins >= memory.MaxPins {
		return errTooManyPins
	}
	if _, e = t.ExecContext(ctx, "INSERT INTO record_pins(project_id,record_id,pinned_at) VALUES(?,?,?) ON CONFLICT(record_id) DO NOTHING", project, record, s.now()); e != nil {
		return s.D.Wrap(e)
	}
	return s.D.Wrap(t.Commit())
}

// Metric is a set of counters of one tool, see schema 9.
type Metric struct {
	Project, Tool                                                 string
	Calls, Refused, Failed, Results, Bytes, Omitted, Microseconds int64
	// Within counts the calls that took at most 1, 5, 20, 100 and 500 ms.
	Within [5]int64
}

const metricColumns = "calls,refused,failed,results,bytes,omitted_bytes,microseconds,le_1,le_5,le_20,le_100,le_500"

// AddMetrics adds counters to today's rows and drops those older than 90 days.
func (s *Store) AddMetrics(ctx context.Context, list []Metric) error {
	t, e := s.DB.BeginTx(ctx, s.D.WriteTx)
	if e != nil {
		return s.D.Wrap(e)
	}
	defer t.Rollback()
	now := time.Now().UTC()
	names := strings.Split(metricColumns, ",")
	add := make([]string, len(names))
	for i, n := range names {
		add[i] = n + "=" + n + "+excluded." + n
	}
	for _, m := range list {
		if _, e = t.ExecContext(ctx, "INSERT INTO retrieval_metrics(day,project_id,tool,"+metricColumns+") VALUES("+in(3+len(names))+") ON CONFLICT(day,project_id,tool) DO UPDATE SET "+strings.Join(add, ","),
			now.Format("2006-01-02"), m.Project, m.Tool, m.Calls, m.Refused, m.Failed, m.Results, m.Bytes, m.Omitted, m.Microseconds, m.Within[0], m.Within[1], m.Within[2], m.Within[3], m.Within[4]); e != nil {
			return s.D.Wrap(e)
		}
	}
	if _, e = t.ExecContext(ctx, "DELETE FROM retrieval_metrics WHERE day<?", now.AddDate(0, 0, -90).Format("2006-01-02")); e != nil {
		return s.D.Wrap(e)
	}
	return s.D.Wrap(t.Commit())
}

// Metrics sums the counters since day by tool.
func (s *Store) Metrics(ctx context.Context, since string) ([]memory.Row, error) {
	names := strings.Split(metricColumns, ",")
	for i, n := range names {
		names[i] = "SUM(" + n + ") AS " + n
	}
	return s.rows(ctx, s.q(), "SELECT tool,"+strings.Join(names, ",")+" FROM retrieval_metrics WHERE day>=? GROUP BY tool ORDER BY SUM(bytes) DESC,tool", since)
}

func (s *Store) ResetMetrics(ctx context.Context) error {
	_, e := s.DB.ExecContext(ctx, "DELETE FROM retrieval_metrics")
	return s.D.Wrap(e)
}
