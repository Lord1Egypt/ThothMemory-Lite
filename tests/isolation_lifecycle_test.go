package tests

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/Lord1Egypt/ThothMemory-Lite/internal/sqlite"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Isolation must not cost continuity: an agent keeps its own session across
// compaction, restarts and crashes, and hands over deliberately.

func (w world) exec(query string, args ...any) {
	w.t.Helper()
	db := openRaw(w.t, w.home)
	defer db.Close()
	if _, e := db.Exec(query, args...); e != nil {
		w.t.Fatal(e)
	}
}

func (w world) start(c *mcp.ClientSession, project, head, op string) string {
	w.t.Helper()
	return id(invoke(w.t, c, "start_session", map[string]any{"project_id": project, "operation_id": op, "agent": "agent", "git_revision": head}, false))
}

func checkpointArgs(project, session, head, op string, revision int) map[string]any {
	return map[string]any{"project_id": project, "session_id": session, "operation_id": op, "expected_revision": revision, "git_revision": head, "body": "checkpoint " + op}
}

func TestClientSessionKeepsItsMemorySession(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	in := map[string]any{"session_id": "native-1", "cwd": dir, "source": "startup"}
	sess := sessionID(t, w.mustHook("claude", "start", dir, in))
	p := w.project("alpha")
	c := w.server("claude", dir)
	invoke(t, c, "checkpoint_session", checkpointArgs(p, sess, head, "checkpoint-1", 1), false)

	in["source"] = "compact" // same client, same server process
	if got := sessionID(t, w.mustHook("claude", "start", dir, in)); got != sess {
		t.Fatal("compaction changed the session")
	}
	invoke(t, c, "checkpoint_session", checkpointArgs(p, sess, head, "checkpoint-2", 2), false)

	// The server process is replaced (a reconnect) while the client runs on.
	c.Close()
	c = w.server("claude", dir)
	invoke(t, c, "checkpoint_session", checkpointArgs(p, sess, head, "checkpoint-3", 3), false)
	w.mustHook("claude", "checkpoint", dir, in)
	if n := w.sql("SELECT COUNT(*) FROM records WHERE session_id=? AND body LIKE 'Client is about to compact%'", sess); n != 1 {
		t.Fatal("the client's own hook lost its session after a reconnect")
	}

	// The client exits and is resumed later with the same identity.
	w.mustHook("claude", "end", dir, in)
	c.Close()
	in["source"] = "resume"
	out := w.mustHook("claude", "start", dir, in)
	if sessionID(t, out) != sess || !strings.Contains(out, "resumed") {
		t.Fatal("a resumed client did not get its session back")
	}
	c = w.server("claude", dir)
	own := invoke(t, c, "get_session", map[string]any{"project_id": p, "session_id": sess}, false).(map[string]any)
	revision := int(own["session"].(map[string]any)["revision"].(float64))
	if own["latest_checkpoint"] == nil {
		t.Fatal("get_session lost the session's checkpoint", own)
	}
	invoke(t, c, "finish_session", checkpointArgs(p, sess, head, "finish-1", revision), false)
	// A finished session is not reopened.
	if got := sessionID(t, w.mustHook("claude", "start", dir, in)); got == sess {
		t.Fatal("a finished session was resumed")
	}
	if n := w.sql("SELECT COUNT(*) FROM projects"); n != 1 {
		t.Fatal("projects", n)
	}
}

func TestResumeAfterServerWasKilled(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	in := map[string]any{"session_id": "native-1", "cwd": dir, "source": "startup"}
	sess := sessionID(t, w.mustHook("claude", "start", dir, in))
	p := w.project("alpha")
	c, cmd := w.serverProcess("claude", dir)
	invoke(t, c, "checkpoint_session", checkpointArgs(p, sess, head, "checkpoint-1", 1), false)
	_ = cmd.Process.Kill() // no goodbye: the memory still believes it is running
	gone(t, cmd)
	other := w.server("codex", dir)
	if tryTool(t, other, "checkpoint_session", checkpointArgs(p, sess, head, "stolen-1", 2)) == "" {
		t.Fatal("another client's credential wrote to the session")
	}
	// The same client comes back at once: its hook proves who it is.
	in["source"] = "resume"
	if got := sessionID(t, w.mustHook("claude", "start", dir, in)); got != sess {
		t.Fatal("crashed client did not get its session back")
	}
	invoke(t, w.server("claude", dir), "checkpoint_session", checkpointArgs(p, sess, head, "checkpoint-2", 2), false)
}

// A client without hooks has no identity beyond its process. After a crash its
// session can be taken over deliberately, and the old process, should it come
// back, is fenced off.
func TestTakeoverFencesTheOldAgent(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	old, next := w.server("codex", dir), w.server("codex", dir)
	p := w.register(old, "alpha")
	sess := w.start(old, p, head, "start-old")
	task := id(invoke(t, old, "create_task", map[string]any{"project_id": p, "operation_id": "create-task", "title": "Shared task"}, false))
	invoke(t, old, "claim_task", map[string]any{"project_id": p, "task_id": task, "session_id": sess, "operation_id": "claim-old", "expected_revision": 1}, false)
	invoke(t, next, "checkpoint_session", checkpointArgs(p, sess, head, "too-early", 1), true)
	w.exec("UPDATE agent_instances SET last_seen_at='2020-01-01T00:00:00.000000Z'") // silent for longer than the window
	invoke(t, next, "checkpoint_session", checkpointArgs(p, sess, head, "takeover", 1), false)
	invoke(t, next, "claim_task", map[string]any{"project_id": p, "task_id": task, "session_id": sess, "operation_id": "claim-next", "expected_revision": 2}, false)
	invoke(t, old, "checkpoint_session", checkpointArgs(p, sess, head, "stale-old", 2), true)
	invoke(t, old, "update_task", map[string]any{"project_id": p, "task_id": task, "operation_id": "stale-task", "expected_revision": 3, "state": "implemented"}, true)
	invoke(t, next, "checkpoint_session", checkpointArgs(p, sess, head, "next-again", 2), false)
}

func TestHangupEndsTheAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no SIGHUP")
	}
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	c, cmd := w.serverProcess("claude", dir)
	w.start(c, w.register(c, "alpha"), head, "start-0001")
	_ = cmd.Process.Signal(syscall.SIGHUP) // the terminal window was closed
	gone(t, cmd)
	if n := w.sql("SELECT COUNT(*) FROM agent_instances WHERE ended_at IS NOT NULL"); n != 1 {
		t.Fatal("an agent whose terminal was closed still counts as running")
	}
}

func TestWorktreesShareTheProjectNotTheSession(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	tree := filepath.Join(t.TempDir(), "feature")
	w.git(dir, "worktree", "add", "-q", "-b", "feature", tree)
	inMain, inTree := w.window("claude", dir, "main-tree"), w.window("claude", tree, "feature-tree")
	first, second := inMain.begin("main-tree", "startup"), inTree.begin("feature-tree", "startup")
	if first == second || w.sql("SELECT COUNT(*) FROM projects") != 1 {
		t.Fatal("worktrees must share one project and keep separate sessions")
	}
	p := w.project("alpha")
	a, b := inMain.cs, inTree.cs
	invoke(t, b, "checkpoint_session", checkpointArgs(p, first, head, "wrong-tree", 1), true)
	invoke(t, a, "checkpoint_session", checkpointArgs(p, first, head, "right-tree", 1), false)
	invoke(t, b, "checkpoint_session", checkpointArgs(p, second, head, "feature-tree", 1), false)
	brief := invoke(t, b, "get_project_context", map[string]any{"project_id": p, "git_revision": head}, false).(map[string]any)
	running := brief["running_sessions"].([]any)
	if len(running) != 1 || running[0].(map[string]any)["session_id"] != first || running[0].(map[string]any)["same_checkout"] != false {
		t.Fatal("running_sessions", running)
	}
	// An agent that enters a worktree of its own repository reports that
	// worktree's commit, still in its own session.
	moved := commit(t, tree, "feature.txt", "x")
	inMain.mustHook("checkpoint", "main-tree", map[string]any{"cwd": tree})
	if w.sql("SELECT COUNT(*) FROM records WHERE session_id=? AND git_revision=?", first, moved) != 1 {
		t.Fatal("checkpoint in a worktree not recorded at its commit")
	}
}

// OpenCode serves several sessions from one process and one MCP connection.
func TestSessionsSharingOneServer(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	native := func(name string) string { return sessionID(t, w.opencode(dir, "start", name)) }
	one, two := native("oc-1"), native("oc-2")
	if one == two {
		t.Fatal("two OpenCode sessions share a memory session")
	}
	if again := native("oc-1"); again != one {
		t.Fatal("a repeated start event opened a new session")
	}
	p := w.project("alpha")
	c := w.server("opencode", dir)
	a, b := openCode(t, c, "oc-1"), openCode(t, c, "oc-2")
	a.ok("checkpoint_session", checkpointArgs(p, one, head, "oc-checkpoint-1", 1))
	b.ok("checkpoint_session", checkpointArgs(p, two, head, "oc-checkpoint-2", 1))
	task := id(invoke(t, c, "create_task", map[string]any{"project_id": p, "operation_id": "oc-task-1", "title": "One holder"}, false))
	a.ok("claim_task", map[string]any{"project_id": p, "task_id": task, "session_id": one, "operation_id": "oc-claim-1", "expected_revision": 1})
	b.refused("a held task", "claim_task", map[string]any{"project_id": p, "task_id": task, "session_id": two, "operation_id": "oc-claim-2", "expected_revision": 2})
	b.refused("a held task", "claim_task", map[string]any{"project_id": p, "task_id": task, "operation_id": "oc-claim-3", "expected_revision": 2})
	a.ok("release_task", map[string]any{"project_id": p, "task_id": task, "session_id": one, "operation_id": "oc-release", "expected_revision": 2})
	b.ok("claim_task", map[string]any{"project_id": p, "task_id": task, "session_id": two, "operation_id": "oc-claim-4", "expected_revision": 3})
}

func (w world) opencode(dir, event, native string) string {
	w.t.Helper()
	out, e := fixture{t: w.t, home: w.home, repo: dir}.ul("", nil, "lifecycle", "opencode", event, "--native-session", native)
	if e != nil {
		w.t.Fatal(out)
	}
	return out
}

// Editors start servers in a directory that says nothing about the project.
// Their agents move between projects only by opening a session there.
func TestUnverifiedServerSwitchesOnlyThroughASession(t *testing.T) {
	w := newWorld(t)
	alpha, head := w.checkout("alpha")
	_, betaHead := w.checkout("beta")
	// The editor was launched from alpha's folder; this window is beta's.
	c := w.server("cursor", alpha)
	pa, pb := w.register(c, "alpha"), w.register(c, "beta")
	w.start(c, pa, head, "start-alpha")
	note := map[string]any{"project_id": pb, "operation_id": "note-beta", "title": "Note", "body": "Belongs to beta."}
	if msg := tryTool(t, c, "record_note", note); !strings.Contains(msg, "memory_start_session") {
		t.Fatal("a write drifted into another project:", msg)
	}
	w.start(c, pb, betaHead, "start-beta")
	invoke(t, c, "record_note", note, false)
	// The owner can pin such a client to one checkout.
	pinned := w.server("cursor", t.TempDir(), "--project-dir", alpha)
	invoke(t, pinned, "get_project_context", map[string]any{"project_id": pa}, false)
	invoke(t, pinned, "get_project_context", map[string]any{"project_id": pb}, true)
	loose := w.server("claude", alpha, "--bind", "none")
	invoke(t, loose, "get_project_context", map[string]any{"project_id": pb}, false)
}

func TestBoundServerExplainsItsProject(t *testing.T) {
	w := newWorld(t)
	alpha, _ := w.checkout("alpha")
	beta, _ := w.checkout("beta")
	a, b := w.server("claude", alpha), w.server("claude", beta)
	if tryTool(t, a, "create_project", map[string]any{"name": "beta", "repository": "https://github.com/isolation-test/beta"}) == "" {
		t.Fatal("alpha's agent registered beta")
	}
	pa, pb := w.register(a, "alpha"), w.register(b, "beta")
	for _, r := range invoke(t, a, "list_projects", map[string]any{}, false).([]any) {
		row := r.(map[string]any)
		if row["this_checkout"] != (row["id"] == pa) {
			t.Fatal("this_checkout", row)
		}
	}
	if r := invoke(t, a, "resolve_project", map[string]any{"repository": "https://github.com/isolation-test/beta"}, false).(map[string]any); r["id"] != pb || r["this_checkout"] != false {
		t.Fatal("resolve_project", r)
	}
	// Looking something up elsewhere stays possible, and only that.
	invoke(t, b, "record_decision", map[string]any{"project_id": pb, "operation_id": "beta-decision", "title": "Queue", "body": "Beta uses a queue."}, false)
	hits := invoke(t, a, "search", map[string]any{"project_id": pb, "query": "queue"}, false).([]any)
	if len(hits) == 0 || hits[0].(map[string]any)["project_id"] != pb {
		t.Fatal("search in another project", hits)
	}
}

// runtimeTables hold who is running, never memory.
var runtimeTables = []string{"agent_instances", "session_bindings", "task_claim_holders"}

func TestUpgradeFromSchema3KeepsHistoryAndOldSessions(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	c := w.server("claude", dir)
	p := w.register(c, "alpha")
	sess := w.start(c, p, head, "start-old")
	invoke(t, c, "checkpoint_session", checkpointArgs(p, sess, head, "checkpoint-old", 1), false)
	task := id(invoke(t, c, "create_task", map[string]any{"project_id": p, "operation_id": "task-old", "title": "Old task"}, false))
	invoke(t, c, "claim_task", map[string]any{"project_id": p, "task_id": task, "operation_id": "claim-old", "expected_revision": 1}, false)
	c.Close()
	// Take the file back to what 0.1.0-dev left behind.
	for _, q := range backToSchema3 {
		w.exec(q)
	}
	db := filepath.Join(w.home, "memory.db")
	before := dbDigests(t, db, append([]string{"project_aliases", "client_integrations"}, ultraliteTables...))
	if out, e := run(t, w.home, nil, "status"); e != nil || !strings.Contains(out, "009_retrieval_metrics.sql") {
		t.Fatal(out)
	}
	for table, want := range before {
		if got := dbDigests(t, db, []string{table})[table]; got != want {
			t.Errorf("%s changed during the upgrade", table)
		}
	}
	for _, table := range runtimeTables {
		if w.sql("SELECT COUNT(*) FROM "+table) != 0 {
			t.Errorf("%s: an owner was invented for an old session", table)
		}
	}
	if out, e := run(t, w.home, nil, "doctor"); e != nil {
		t.Fatal(out)
	}
	// The old session is unfinished work anyone may resume; then it is owned.
	next, late := w.server("claude", dir), w.server("claude", dir)
	brief := invoke(t, next, "get_project_context", map[string]any{"project_id": p}, false).(map[string]any)
	if s := brief["sessions"].([]any)[0].(map[string]any); s["owner"] != "nobody_running" || !strings.Contains(flat(t, brief), "checkpoint checkpoint-old") {
		t.Fatal("old session not offered for resumption", brief)
	}
	invoke(t, next, "checkpoint_session", checkpointArgs(p, sess, head, "checkpoint-new", 2), false)
	invoke(t, late, "checkpoint_session", checkpointArgs(p, sess, head, "checkpoint-late", 3), true)
	invoke(t, next, "release_task", map[string]any{"project_id": p, "task_id": task, "operation_id": "release-old", "expected_revision": 2}, false)
}

func TestRestoreForgetsRunningAgents(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	c, cmd := w.serverProcess("claude", dir)
	p := w.register(c, "alpha")
	sess := w.start(c, p, head, "start-0001")
	backup := filepath.Join(t.TempDir(), "live.db")
	if out, e := run(t, w.home, nil, "backup", backup); e != nil { // taken while the agent runs
		t.Fatal(out)
	}
	c.Close()
	gone(t, cmd)
	if out, e := run(t, w.home, nil, "restore", backup, "--confirm"); e != nil {
		t.Fatal(out)
	}
	for _, table := range runtimeTables {
		if w.sql("SELECT COUNT(*) FROM "+table) != 0 {
			t.Errorf("%s restored as if its agent were running", table)
		}
	}
	invoke(t, w.server("codex", dir), "get_session", map[string]any{"project_id": p, "session_id": sess}, false)
	invoke(t, w.server("claude", dir), "checkpoint_session", checkpointArgs(p, sess, head, "after-restore", 1), false)
}

func TestSessionProjectIsImmutableInTheDatabase(t *testing.T) {
	w := newWorld(t)
	alpha, head := w.checkout("alpha")
	beta, _ := w.checkout("beta")
	a := w.server("claude", alpha)
	pa, pb := w.register(a, "alpha"), w.register(w.server("claude", beta), "beta")
	sess := w.start(a, pa, head, "start-0001")
	db := openRaw(t, w.home)
	defer db.Close()
	for _, q := range []string{"UPDATE sessions SET project_id=? WHERE id=?", "UPDATE session_bindings SET project_id=? WHERE session_id=?"} {
		if _, e := db.Exec(q, pb, sess); e == nil || !strings.Contains(e.Error(), "never changes project") {
			t.Errorf("%s: %v", q, e)
		}
	}
	if e := sqlite.Check(context.Background(), db); e != nil {
		t.Fatal(e)
	}
}

// After an upgrade every agent that is started may find the old schema at the
// same moment. One of them migrates; the others wait and go on.
func TestManyProcessesMigrateAtOnce(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	c := w.server("claude", dir)
	p := w.register(c, "alpha")
	sess := w.start(c, p, head, "start-old")
	invoke(t, c, "checkpoint_session", checkpointArgs(p, sess, head, "checkpoint-old", 1), false)
	c.Close()
	for _, q := range backToSchema3 {
		w.exec(q)
	}
	want := w.migrationCount() + 2
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := w.server("claude", dir)
			w.start(s, p, head, fmt.Sprint("start-after-", i))
		}(i)
	}
	wg.Wait()
	if n := w.migrationCount(); n < want {
		t.Fatal("migrations missing:", n)
	}
	if n := w.sql("SELECT COUNT(*) FROM sessions"); n != 13 {
		t.Fatal("sessions", n)
	}
	if c := integrity(w); c != "" {
		t.Fatal(c)
	}
}

func (w world) migrationCount() int { return w.sql("SELECT COUNT(*) FROM schema_migrations") }

// A restore replaces the file under everyone's feet, so it must not start
// while any agent has the memory open, however often it is tried.
func TestRestoreIsRefusedWhileAgentsWork(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	backup := filepath.Join(t.TempDir(), "early.db")
	c, cmd := w.serverProcess("claude", dir)
	p := w.register(c, "alpha")
	sess := w.start(c, p, head, "start-0001")
	if out, e := run(t, w.home, nil, "backup", backup); e != nil {
		t.Fatal(out)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 6; i++ {
			if out, e := run(t, w.home, nil, "restore", backup, "--confirm"); e == nil {
				t.Error("restored under a running agent:", out)
			}
		}
	}()
	writes := 0
	for working := true; working; {
		select {
		case <-done:
			working = false
		default:
			writes++
			invoke(t, c, "checkpoint_session", checkpointArgs(p, sess, head, fmt.Sprint("checkpoint-", writes), writes), false)
		}
	}
	if n := w.sql("SELECT COUNT(*) FROM records WHERE session_id=?", sess); n != writes {
		t.Fatalf("%d of %d acknowledged checkpoints left", n, writes)
	}
	c.Close()
	gone(t, cmd)
	if out, e := run(t, w.home, nil, "restore", backup, "--confirm"); e != nil {
		t.Fatal(out)
	}
	if n := w.sql("SELECT COUNT(*) FROM records WHERE session_id=?", sess); n != 0 {
		t.Fatal("not the backup's state")
	}
}

// backToSchema3 undoes the migrations after the one 0.1.0 ended with.
var backToSchema3 = []string{"DROP TABLE retrieval_metrics", "DROP TABLE record_pins", "DROP TABLE record_tags", "DROP TABLE memory_relations", "DROP TABLE resource_fences", "DROP TABLE resource_leases",
	"DROP TABLE checkpoint_evidence", "DROP TABLE checkpoint_tasks", "DROP TABLE checkpoints",
	"DROP TABLE task_claim_holders", "DROP TABLE session_bindings", "DROP TABLE agent_instances", "DROP TRIGGER session_project_immutable", "DELETE FROM schema_migrations WHERE version>='004'"}

// Rows about agents that are gone do not pile up, and removing them costs no
// history. A session nobody finished keeps its owner, so it can be resumed.
func TestRuntimeRowsAreRemovedAfterAMonth(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	finished, open := w.server("claude", dir), w.server("codex", dir)
	p := w.register(finished, "alpha")
	sess, unfinished := w.start(finished, p, head, "start-finished"), w.start(open, p, head, "start-open")
	task := id(invoke(t, finished, "create_task", map[string]any{"project_id": p, "operation_id": "create-task", "title": "Task"}, false))
	invoke(t, finished, "claim_task", map[string]any{"project_id": p, "task_id": task, "session_id": sess, "operation_id": "claim-task", "expected_revision": 1}, false)
	invoke(t, finished, "finish_session", checkpointArgs(p, sess, head, "finish-it", 1), false)
	const old = "='2020-01-01T00:00:00.000000Z'"
	w.edit("UPDATE agent_instances SET last_seen_at"+old, "UPDATE session_bindings SET last_seen_at"+old, "UPDATE task_claim_holders SET claimed_at"+old)
	records := w.sql("SELECT COUNT(*) FROM records")

	w.start(w.server("claude", dir), p, head, "start-later")
	for query, want := range map[string]int{
		"SELECT COUNT(*) FROM agent_instances":                                        2,
		"SELECT COUNT(*) FROM session_bindings":                                       2,
		"SELECT COUNT(*) FROM session_bindings WHERE session_id='" + unfinished + "'": 1,
		"SELECT COUNT(*) FROM task_claim_holders":                                     0,
		"SELECT COUNT(*) FROM sessions":                                               3,
		"SELECT COUNT(*) FROM tasks":                                                  1,
		"SELECT COUNT(*) FROM records":                                                records,
	} {
		if n := w.sql(query); n != want {
			t.Errorf("%s: %d, want %d", query, n, want)
		}
	}
}
