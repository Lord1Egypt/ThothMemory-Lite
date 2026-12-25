package tests

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Tests of what was added after the audit: structured checkpoints, resource
// leases, relations, tags, pins, briefing budgets and local metrics.

// data is the answer of a successful call, decoded.
func (n native) data(tool string, args map[string]any) any {
	n.t.Helper()
	var v struct{ Data any }
	if e := json.Unmarshal([]byte(n.ok(tool, args)), &v); e != nil {
		n.t.Fatal(e)
	}
	return v.Data
}

func (n native) row(tool string, args map[string]any) map[string]any {
	n.t.Helper()
	m, ok := n.data(tool, args).(map[string]any)
	if !ok {
		n.t.Fatalf("%s did not return an object", tool)
	}
	return m
}

func (n native) fails(tool string, args map[string]any, want string) {
	n.t.Helper()
	if out, failed := n.call(tool, args); !failed || !strings.Contains(out, want) {
		n.t.Errorf("%s: want an error with %q, got %.300s", tool, want, out)
	}
}

// beta is an agent in a second project.
func (w world) beta() (project string, agent native) {
	w.t.Helper()
	dir, _ := w.checkout("beta")
	agent = native{w.t, w.server("claude", dir), nil}
	return w.register(agent.cs, "beta"), agent
}

// tryExec changes the database directly, as only a defect or an owner could.
func (w world) tryExec(statements ...string) error {
	w.t.Helper()
	db := openRaw(w.t, w.home)
	defer db.Close()
	for _, q := range statements {
		if _, e := db.Exec(q); e != nil {
			return e
		}
	}
	return nil
}

func (w world) edit(statements ...string) {
	w.t.Helper()
	if e := w.tryExec(statements...); e != nil {
		w.t.Fatal(e)
	}
}

func emptyMemory(t *testing.T) world {
	t.Helper()
	w := world{t, filepath.Join(t.TempDir(), "memory")}
	if out, e := run(t, w.home, nil, "init"); e != nil {
		t.Fatal(out)
	}
	return w
}

func with(m map[string]any, kv ...any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

func (n native) record(project, kind, op, title string, kv ...any) string {
	n.t.Helper()
	return n.row("record_"+kind, with(map[string]any{"project_id": project, "operation_id": op, "title": title, "body": "body of " + title}, kv...))["id"].(string)
}

func TestStructuredCheckpoints(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	a := native{t, w.server("claude", dir), nil}
	p := w.register(a.cs, "alpha")
	other, foreign := w.beta()
	s := a.start(p, "start-of-a", head)
	task := a.row("create_task", map[string]any{"project_id": p, "operation_id": "make-task-1", "title": "Parser"})["id"].(string)
	proof := a.row("record_test_result", map[string]any{"project_id": p, "operation_id": "test-result-1", "locator": "go test", "git_revision": head, "outcome": "pass", "body": "ok"})["id"].(string)

	first := a.row("checkpoint_session", with(progress(p, s, "checkpoint-1", head, 1, "one"), "next_action", "write the lexer", "blockers", []string{"no grammar yet"}, "task_ids", []string{task, strings.ToUpper(task)}, "evidence_ids", []string{proof}))
	if first["checkpoint_sequence"] != 1.0 {
		t.Errorf("first sequence is %v", first["checkpoint_sequence"])
	}
	// The clock is wrong for the first checkpoint; the order must not depend on it.
	w.edit("DROP TRIGGER immutable_records_update", "UPDATE records SET created_at='2099-01-01T00:00:00.000000Z' WHERE title='Session checkpoint'")
	if n := a.row("checkpoint_session", with(progress(p, s, "checkpoint-2", head, 2, "two"), "next_action", "write the parser"))["checkpoint_sequence"]; n != 2.0 {
		t.Errorf("second sequence is %v", n)
	}
	// Repeating a call must not make a new checkpoint.
	a.ok("checkpoint_session", with(progress(p, s, "checkpoint-2", head, 2, "two"), "next_action", "write the parser"))
	c := a.row("get_session", map[string]any{"project_id": p, "session_id": s})["latest_checkpoint"].(map[string]any)
	if c["body"] != "two" || c["sequence"] != 2.0 || c["next_action"] != "write the parser" || c["blockers"] != nil {
		t.Errorf("latest checkpoint: %v", c)
	}
	// References must exist in this project, and a refused checkpoint leaves nothing.
	for what, id := range map[string]string{"unknown": "11111111-2222-3333-4444-555555555555", "foreign": foreign.row("create_task", map[string]any{"project_id": other, "operation_id": "make-task-2", "title": "Foreign"})["id"].(string)} {
		if out, failed := a.call("checkpoint_session", with(progress(p, s, "bad-reference-"+what, head, 3, "bad"), "task_ids", []string{id})); !failed {
			t.Errorf("%s task accepted: %s", what, out)
		}
	}
	if n := w.sql("SELECT COUNT(*) FROM records WHERE body='bad'"); n != 0 {
		t.Error("a refused checkpoint left a record")
	}
	a.fails("checkpoint_session", with(progress(p, s, "secret-blocker", head, 3, "x"), "blockers", []string{"needs password=" + strings.Repeat("a1", 14)}), "credential")
	a.ok("finish_session", with(progress(p, s, "finish-of-a", head, 3, "done"), "next_action", "release", "task_ids", []string{task}, "evidence_ids", []string{proof}))
	h := a.data("get_latest_handoff", map[string]any{"project_id": p}).([]any)[0].(map[string]any)
	if h["sequence"] != 3.0 || h["next_action"] != "release" || flat(t, h["task_ids"]) != flat(t, []string{task}) || flat(t, h["evidence_ids"]) != flat(t, []string{proof}) {
		t.Errorf("handoff: %v", h)
	}
	if e := w.tryExec("UPDATE checkpoints SET next_action='x'"); e == nil {
		t.Error("a stored checkpoint could be changed")
	}
	if e := w.tryExec("INSERT INTO checkpoints(record_id,project_id,session_id,sequence,kind) SELECT r.id,r.project_id,(SELECT id FROM sessions WHERE id<>r.session_id LIMIT 1),9,'checkpoint' FROM records r WHERE body='one'"); e == nil {
		t.Error("a checkpoint could be attached to another session")
	}
}

func TestCheckpointsFromBeforeAreLegacy(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	a := native{t, w.server("claude", dir), nil}
	p := w.register(a.cs, "alpha")
	s := a.start(p, "start-of-a", head)
	a.ok("checkpoint_session", progress(p, s, "checkpoint-1", head, 1, "old"))
	w.edit("DROP TRIGGER immutable_checkpoints_delete", "DELETE FROM checkpoints") // as 0.1.2 would have left it
	c := a.row("get_session", map[string]any{"project_id": p, "session_id": s})["latest_checkpoint"].(map[string]any)
	if c["legacy"] != true || c["sequence"] != nil || c["body"] != "old" {
		t.Errorf("legacy checkpoint: %v", c)
	}
	a.ok("checkpoint_session", progress(p, s, "checkpoint-2", head, 2, "new"))
	c = a.row("get_session", map[string]any{"project_id": p, "session_id": s})["latest_checkpoint"].(map[string]any)
	if c["legacy"] != nil || c["sequence"] != 1.0 || c["body"] != "new" {
		t.Errorf("checkpoint after a legacy one: %v", c)
	}
}

func lease(project, session, op, resource string, kv ...any) map[string]any {
	return with(map[string]any{"project_id": project, "session_id": session, "operation_id": op, "resource": resource}, kv...)
}

func TestResourceLeases(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	a, b := native{t, w.server("claude", dir), nil}, native{t, w.server("codex", dir), mcp.Meta{"sessionId": "thread-b"}}
	p := w.register(a.cs, "alpha")
	sa, sb := a.start(p, "start-of-a", head), b.start(p, "start-of-b", head)

	l := a.row("acquire_lease", lease(p, sa, "lease-of-a-1", "src/parser.go"))
	b.refused("a leased file", "acquire_lease", lease(p, sb, "lease-of-b-1", "./src/../src/parser.go"))
	b.refused("a leased file by its absolute path", "acquire_lease", lease(p, sb, "lease-of-b-2", filepath.Join(dir, "src", "parser.go")))
	b.refused("a directory with a leased file", "acquire_lease", lease(p, sb, "lease-of-b-3", "src", "resource_kind", "directory"))
	b.ok("acquire_lease", lease(p, sb, "lease-of-b-4", "src/parser.go.bak"))
	b.ok("acquire_lease", lease(p, sb, "lease-of-b-5", "docs", "resource_kind", "directory"))
	a.refused("a file in a leased directory", "acquire_lease", lease(p, sa, "lease-of-a-2", "docs/deep/x.md"))
	if e := os.Symlink(filepath.Join(dir), filepath.Join(filepath.Dir(dir), "link")); e == nil {
		b.refused("a leased file through a symbolic link", "acquire_lease", lease(p, sb, "lease-of-b-6", filepath.Join(filepath.Dir(dir), "link", "src", "parser.go")))
	}
	a.fails("acquire_lease", lease(p, sa, "lease-of-a-3", "../elsewhere.go"), "stay inside your checkout")
	a.ok("acquire_lease", lease(p, sa, "lease-of-a-4", "Release Notes", "resource_kind", "logical"))
	b.refused("a logical resource", "acquire_lease", lease(p, sb, "lease-of-b-7", "release notes", "resource_kind", "logical"))
	b.refused("another session's name", "acquire_lease", lease(p, sa, "lease-of-b-8", "new.go"))
	if out := b.ok("get_project_context", map[string]any{"project_id": p}); !strings.Contains(out, `"resource":"src/parser.go"`) {
		t.Error("a briefing does not show what a running agent has leased")
	}
	b.refused("another session's lease", "release_lease", map[string]any{"project_id": p, "session_id": sb, "operation_id": "release-by-b", "generation": l["generation"]})

	// Renewing keeps the generation; a new lease always gets a larger one.
	if r := a.row("acquire_lease", lease(p, sa, "lease-of-a-5", "src/parser.go", "generation", l["generation"], "minutes", 60)); r["renewed"] != true || r["generation"] != l["generation"] {
		t.Errorf("renewal: %v", r)
	}
	a.ok("release_lease", map[string]any{"project_id": p, "session_id": sa, "operation_id": "release-by-a", "generation": l["generation"]})
	l2 := b.row("acquire_lease", lease(p, sb, "lease-of-b-9", "src/parser.go"))
	if l2["generation"].(float64) <= l["generation"].(float64) {
		t.Errorf("generation went from %v to %v", l["generation"], l2["generation"])
	}
	a.refused("an old generation", "acquire_lease", lease(p, sa, "lease-of-a-6", "src/other.go", "generation", l["generation"]))
	// The stored answer to an old call must not say "yours" any more.
	a.refused("a repeated old call", "acquire_lease", lease(p, sa, "lease-of-a-1", "src/parser.go"))

	// An expired lease is free, and its old holder cannot simply go on.
	w.edit("UPDATE resource_leases SET expires_at='2020-01-01T00:00:00.000000Z' WHERE label='src/parser.go'")
	b.refused("an expired lease", "acquire_lease", lease(p, sb, "lease-of-b-10", "src/parser.go", "generation", l2["generation"]))
	a.ok("acquire_lease", lease(p, sa, "lease-of-a-7", "src/parser.go"))
	a.ok("finish_session", progress(p, sa, "finish-of-a", head, 1, "done"))
	b.ok("acquire_lease", lease(p, sb, "lease-of-b-11", "src/parser.go"))
}

func TestLeasesOfWorktreesAndCrashes(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	tree := filepath.Join(t.TempDir(), "tree")
	w.git(dir, "worktree", "add", "-q", tree)
	cs, process := w.serverProcess("claude", dir)
	a, b := native{t, cs, nil}, native{t, w.server("codex", tree), mcp.Meta{"sessionId": "thread-b"}}
	p := w.register(a.cs, "alpha")
	sa, sb := a.start(p, "start-of-a", head), b.start(p, "start-of-b", head)
	old := a.row("acquire_lease", lease(p, sa, "lease-of-a-1", "main.txt"))
	b.ok("acquire_lease", lease(p, sb, "lease-of-b-1", "main.txt")) // another file, in another worktree
	b.refused("the other worktree's file", "acquire_lease", lease(p, sb, "lease-of-b-2", filepath.Join(dir, "main.txt")))

	_ = process.Process.Kill()
	_, _ = process.Process.Wait()
	b.refused("a lease of a server that just died", "acquire_lease", lease(p, sb, "lease-of-b-3", filepath.Join(dir, "main.txt")))
	w.edit("UPDATE agent_instances SET last_seen_at='2020-01-01T00:00:00.000000Z' WHERE client_name LIKE '%claude%' OR checkout LIKE '%alpha'", "UPDATE session_bindings SET last_seen_at='2020-01-01T00:00:00.000000Z' WHERE session_id='"+sa+"'")
	taken := b.row("acquire_lease", lease(p, sb, "lease-of-b-4", filepath.Join(dir, "main.txt")))
	// The crashed agent comes back in its old session.
	a2 := native{t, w.server("claude", dir), nil}
	a2.refused("a lease taken over after a crash", "acquire_lease", lease(p, sa, "lease-of-a-2", "main.txt", "generation", old["generation"]))
	if taken["generation"].(float64) <= old["generation"].(float64) {
		t.Error("the generation did not grow")
	}
}

func TestOneOfManyGetsTheLease(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	server := w.server("opencode", dir)
	p := w.register(server, "alpha")
	const n = 12
	agents, sessions := make([]native, n), make([]string, n)
	for i := range agents {
		agents[i] = openCode(t, server, fmt.Sprint("ses_", i))
		sessions[i] = agents[i].start(p, fmt.Sprint("start-of-", i), head)
	}
	for round := 0; round < 5; round++ {
		var wg sync.WaitGroup
		got := make([]bool, n)
		for i := range agents {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, failed := agents[i].call("acquire_lease", lease(p, sessions[i], fmt.Sprintf("race-%d-%d", round, i), fmt.Sprintf("file-%d.go", round)))
				got[i] = !failed
			}()
		}
		wg.Wait()
		holders := 0
		for _, ok := range got {
			if ok {
				holders++
			}
		}
		if holders != 1 {
			t.Errorf("round %d: %d agents got the same lease", round, holders)
		}
	}
}

func TestRelations(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	server := w.server("opencode", dir)
	a, b := openCode(t, server, "ses_a"), openCode(t, server, "ses_b")
	p := w.register(server, "alpha")
	other, beta := w.beta()
	sa := a.start(p, "start-of-a", head)
	b.start(p, "start-of-b", head)
	issue := a.record(p, "issue", "issue-0001", "Crash on empty input")
	fix := a.record(p, "decision", "decision-0001", "Reject empty input")
	base := a.record(p, "decision", "decision-0002", "Validate at the border")
	note := a.record(p, "note", "note-00001", "PRIVATE working note", "session_id", sa)
	proof := a.row("record_test_result", map[string]any{"project_id": p, "operation_id": "test-result-1", "locator": "go test", "git_revision": head, "outcome": "fail", "body": "no"})["id"].(string)
	link := func(op, relation, from, to string) map[string]any {
		return map[string]any{"project_id": p, "operation_id": op, "relation": relation, "from_id": from, "to_id": to}
	}
	if !strings.Contains(a.ok("get_project_context", map[string]any{"project_id": p}), issue) {
		t.Error("an open issue is missing from the briefing")
	}
	first := a.row("link_records", link("link-000001", "resolves", fix, issue))
	if again := a.row("link_records", link("link-000002", "resolves", fix, issue)); again["id"] != first["id"] {
		t.Error("the same relation was stored twice")
	}
	a.ok("link_records", link("link-000003", "depends_on", fix, base))
	a.ok("link_records", link("link-000004", "depends_on", base, fix)) // a cycle must not hang a reader
	a.ok("link_records", link("link-000005", "contradicts", proof, fix))
	a.ok("link_records", link("link-000006", "supports", note, base))
	if strings.Contains(a.ok("get_project_context", map[string]any{"project_id": p}), issue) {
		t.Error("a resolved issue is still in the briefing")
	}
	near := func(n native, id string) string {
		return flat(t, n.data("search", map[string]any{"project_id": p, "exact_id": id}))
	}
	if out := near(a, issue); !strings.Contains(out, `"resolved":true`) || !strings.Contains(out, base) || !strings.Contains(out, proof) || !strings.Contains(out, note) || !strings.Contains(out, `"depth":3`) {
		t.Errorf("related records: %s", out)
	}
	if out := near(b, issue); strings.Contains(out, note) || strings.Contains(out, "PRIVATE") || !strings.Contains(out, base) {
		t.Errorf("a sibling sees: %s", out)
	}
	if out := near(a, fix); !strings.Contains(out, `"contradicted":true`) {
		t.Errorf("contradiction not flagged: %s", out)
	}
	// The issue is open again when what resolved it is replaced.
	a.record(p, "decision", "decision-0003", "Accept empty input", "supersedes", fix)
	if !strings.Contains(a.ok("get_project_context", map[string]any{"project_id": p}), issue) {
		t.Error("the issue did not reopen after its resolution was superseded")
	}
	foreign := beta.record(other, "decision", "foreign-0001", "Foreign")
	for what, l := range map[string]map[string]any{
		"itself": link("bad-link-01", "supports", fix, fix), "from another project": link("bad-link-02", "supports", foreign, fix), "to another project": link("bad-link-03", "supports", fix, foreign),
		"a decision resolved": link("bad-link-04", "resolves", issue, fix), "evidence that resolves": link("bad-link-05", "resolves", proof, issue), "to evidence": link("bad-link-06", "supports", fix, proof), "an invented relation": link("bad-link-07", "blocks", fix, base),
	} {
		if out, failed := a.call("link_records", l); !failed {
			t.Errorf("%s was accepted: %s", what, out)
		}
	}
	if e := w.tryExec("INSERT INTO memory_relations(id,project_id,relation,from_record_id,to_record_id,principal_id,created_at) SELECT '11111111-2222-3333-4444-555555555555','" + p + "','supports','" + foreign + "','" + fix + "',principal_id,created_at FROM records LIMIT 1"); e == nil {
		t.Error("the database accepts a relation between projects")
	}
}

func TestTraversalIsBounded(t *testing.T) {
	w := newWorld(t)
	dir, _ := w.checkout("alpha")
	a := native{t, w.server("claude", dir), nil}
	p := w.register(a.cs, "alpha")
	hub := a.record(p, "decision", "decision-hub", "Hub")
	for i := 0; i < 70; i++ {
		id := a.record(p, "observation", fmt.Sprintf("observation-%d", i), fmt.Sprint("Spoke ", i))
		a.ok("link_records", map[string]any{"project_id": p, "operation_id": fmt.Sprintf("link-spoke-%d", i), "relation": "supports", "from_id": id, "to_id": hub})
	}
	r := a.data("search", map[string]any{"project_id": p, "exact_id": hub}).([]any)[0].(map[string]any)
	if n := len(r["related"].([]any)); n != 50 {
		t.Errorf("%d related records, want the limit of 50", n)
	}
}

func TestTagsPinsAndBudget(t *testing.T) {
	w := newWorld(t)
	dir, _ := w.checkout("alpha")
	a := native{t, w.server("claude", dir), nil}
	p := w.register(a.cs, "alpha")
	pinned := a.record(p, "note", "note-00001", "OWNER RULE")
	for i := 0; i < 5; i++ {
		a.record(p, "issue", fmt.Sprintf("critical-%d", i), fmt.Sprint("Loud ", i), "tags", []string{"critical", "security"})
	}
	for i := 0; i < 12; i++ {
		a.record(p, "decision", fmt.Sprintf("decision-%d", i), fmt.Sprint("Plain ", i, strings.Repeat(" word", 90)))
		a.record(p, "note", fmt.Sprintf("later-note-%d", i), fmt.Sprint("Later ", i))
	}
	brief := func(kv ...any) map[string]any {
		return a.row("get_project_context", with(map[string]any{"project_id": p}, kv...))
	}
	// current lists the briefing's decisions and issues and counts the critical ones, which come first.
	current := func() (titles []string, loud int) {
		for i, r := range brief()["decisions_and_issues"].([]any) {
			titles = append(titles, r.(map[string]any)["title"].(string))
			if strings.HasPrefix(titles[i], "Loud") {
				loud++
				if i > 2 {
					t.Error("critical records are not first")
				}
			}
		}
		if len(titles) != 8 || len(slices.Compact(slices.Sorted(slices.Values(titles)))) != 8 {
			t.Errorf("want 8 different decisions and issues, got %q", titles)
		}
		return titles, loud
	}
	if titles, loud := current(); loud != 3 {
		t.Errorf("want 3 critical records, got %q", titles)
	}
	if found := a.data("search", map[string]any{"project_id": p, "tag": "security"}).([]any); len(found) != 5 || flat(t, found[0].(map[string]any)["tags"]) != `["critical","security"]` {
		t.Errorf("search by tag: %v", found)
	}
	if out, failed := a.call("record_note", map[string]any{"project_id": p, "operation_id": "invented-tag", "title": "t", "body": "b", "tags": []string{"urgent!!"}}); !failed {
		t.Errorf("an invented tag was accepted: %s", out)
	}

	if out, e := run(t, w.home, nil, "pin", p, pinned); e != nil {
		t.Fatal(out)
	}
	if out := flat(t, brief()["pinned"]); !strings.Contains(out, "OWNER RULE") {
		t.Errorf("pinned: %s", out)
	}
	if _, e := run(t, w.home, nil, "pin", p, p); e == nil {
		t.Error("pinned something that is no record")
	}

	full := len(flat(t, brief()))
	small := brief("max_bytes", 6000)
	if n := len(flat(t, small)); n > 6000 || full < 8000 {
		t.Errorf("briefing is %d bytes with a limit of 6000 (%d without)", n, full)
	}
	if out := flat(t, small); !strings.Contains(out, "OWNER RULE") || small["omitted_rows"] == nil || small["omitted_bytes"].(float64) < 1 {
		t.Errorf("a short briefing lost the pin or does not say what is missing: %v", small["omitted_rows"])
	}
	if out, e := run(t, w.home, nil, "unpin", p, pinned); e != nil {
		t.Fatal(out)
	}
	if out := flat(t, brief()["pinned"]); out != "[]" {
		t.Errorf("still pinned: %s", out)
	}

	// The newest critical record is listed once, and forty newer ones retire them.
	a.record(p, "issue", "critical-9", "Loud 9", "tags", []string{"critical"})
	if titles, loud := current(); loud != 3 || titles[0] != "Loud 9" {
		t.Errorf("want Loud 9 first of three, got %q", titles)
	}
	for i := 0; i < 40; i++ {
		a.record(p, "decision", fmt.Sprintf("newer-decision-%d", i), fmt.Sprint("Newer ", i))
	}
	if titles, loud := current(); loud != 0 {
		t.Errorf("critical records outlived their forty places: %q", titles)
	}
}

func TestMetricsAreOptional(t *testing.T) {
	w := newWorld(t)
	dir, _ := w.checkout("alpha")
	use := func() string {
		cs, _ := w.serverProcess("claude", dir)
		a := native{t, cs, nil}
		p := w.register(cs, "alpha")
		a.ok("search", map[string]any{"project_id": p, "query": "UNIQUEWORD"})
		a.fails("get_session", map[string]any{"project_id": p, "session_id": p}, "")
		_ = cs.Close()
		return p
	}
	use()
	if n := w.sql("SELECT COUNT(*) FROM retrieval_metrics"); n != 0 {
		t.Fatal("metrics were stored without consent")
	}
	if out, e := run(t, w.home, nil, "metrics", "on"); e != nil {
		t.Fatal(out)
	}
	p := use()
	if n := w.sql("SELECT calls FROM retrieval_metrics WHERE tool='search' AND project_id=?", p); n != 1 {
		t.Errorf("%d searches counted", n)
	}
	if n := w.sql("SELECT refused FROM retrieval_metrics WHERE tool='get_session'"); n != 1 {
		t.Errorf("%d refusals counted", n)
	}
	out, e := run(t, w.home, nil, "metrics")
	if e != nil || !strings.Contains(out, "search") || strings.Contains(out, "UNIQUEWORD") {
		t.Errorf("metrics: %v %s", e, out)
	}
	if out, e := run(t, w.home, nil, "metrics", "reset"); e != nil || w.sql("SELECT COUNT(*) FROM retrieval_metrics") != 0 {
		t.Error("reset:", out)
	}
}

func TestExportCarriesTheNewRows(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	a := native{t, w.server("claude", dir), nil}
	p := w.register(a.cs, "alpha")
	id := a.record(p, "decision", "decision-0001", "Plain")
	old, e := run(t, w.home, nil, "export", p)
	if e != nil || !strings.Contains(old, `"format_version": 1`) || strings.Contains(old, "memory_relations") {
		t.Fatalf("a project without new rows must stay readable by older releases: %v %.300s", e, old)
	}
	s := a.start(p, "start-of-a", head)
	tagged := a.record(p, "issue", "issue-00001", "Tagged", "tags", []string{"release"})
	a.ok("link_records", map[string]any{"project_id": p, "operation_id": "link-000001", "relation": "resolves", "from_id": id, "to_id": tagged})
	a.ok("acquire_lease", lease(p, s, "lease-of-a-1", "main.txt"))
	a.ok("checkpoint_session", with(progress(p, s, "checkpoint-1", head, 1, "one"), "next_action", "go on", "blockers", []string{"none, really"}))
	doc, e := run(t, w.home, nil, "export", p)
	if e != nil || !strings.Contains(doc, `"format_version": 2`) || strings.Contains(doc, "resource_leases") {
		t.Fatalf("export: %v", e)
	}
	plain, e := run(t, w.home, nil, "export", p, "--format", "1")
	if e != nil || !strings.Contains(plain, `"format_version": 1`) || strings.Contains(plain, "record_tags") {
		t.Fatalf("export in format 1: %v", e)
	}
	if out, e := run(t, emptyMemory(t).home, []byte(plain), "import"); e != nil {
		t.Fatal(out)
	}
	target := emptyMemory(t)
	for _, d := range []string{old, doc, doc} { // the older state first, then the new one, twice
		if out, e := run(t, target.home, []byte(d), "import"); e != nil {
			t.Fatal(out)
		}
	}
	back, e := run(t, target.home, nil, "export", p)
	if e != nil {
		t.Fatal(back)
	}
	sum := func(s string) string { return regexpFind(t, s, `"payload_sha256": "([0-9a-f]+)"`)[1] }
	if sum(back) != sum(doc) {
		t.Error("the round trip changed the project")
	}
	if out, e := run(t, emptyMemory(t).home, []byte(strings.Replace(doc, "go on", "go off", 1)), "import"); e == nil {
		t.Errorf("a modified export was accepted: %s", out)
	}
}

// TestBusyMemory holds the write lock as a stalled disk would. Short waits go
// unnoticed; after a long one the agent is told to repeat the same operation,
// which is then carried out once.
func TestBusyMemory(t *testing.T) {
	t.Setenv("THOTH_SQLITE_BUSY_MS", "2000") // rules out newWorld, which makes a test parallel
	w := world{t, filepath.Join(t.TempDir(), "memory")}
	if out, e := run(t, w.home, nil, "init"); e != nil {
		t.Fatal(out)
	}
	dir, head := w.checkout("alpha")
	a := native{t, w.server("claude", dir), nil}
	p := w.register(a.cs, "alpha")
	session := a.start(p, "busy-start-1", head)
	record := a.record(p, "note", "busy-note-1", "Owner rule")

	unlock := lockMemory(t, w.home)
	time.AfterFunc(time.Second, unlock)
	if out, e := run(t, w.home, nil, "pin", p, record); e != nil {
		t.Errorf("pin did not wait for a busy memory: %s", out)
	}

	lease := func(op string) float64 {
		return a.row("acquire_lease", map[string]any{"project_id": p, "session_id": session, "operation_id": op, "resource": "a.go"})["generation"].(float64)
	}
	first := lease("busy-lease-1")
	release := map[string]any{"project_id": p, "session_id": session, "operation_id": "busy-release-1", "generation": first}
	unlock = lockMemory(t, w.home)
	out, failed := a.call("release_lease", release)
	unlock()
	if !failed || !strings.Contains(out, busyAnswer) {
		t.Fatalf("got %s", out)
	}
	for range 2 { // the repetition of a finished operation changes nothing
		if out = a.ok("release_lease", release); !strings.Contains(out, `"released":true`) {
			t.Fatalf("got %s", out)
		}
	}
	if second := lease("busy-lease-2"); second <= first {
		t.Errorf("generation %v after %v", second, first)
	}
}
