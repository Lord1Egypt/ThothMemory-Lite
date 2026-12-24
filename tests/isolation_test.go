package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// These tests reproduce agents interfering with each other: the real
// executable, one real memory, real Git checkouts, and one MCP server process
// or lifecycle hook process per agent, started the way clients start them. No
// model is involved: the tests make the calls a confused or merely unlucky
// agent makes. They use only the command line, MCP and SQL that 0.1.0-dev also
// had, so the first group can be run against it, where it fails.

type world struct {
	t    *testing.T
	home string
}

func newWorld(t *testing.T) world {
	t.Helper()
	t.Parallel()
	w := world{t, filepath.Join(t.TempDir(), "memory")}
	if out, e := run(t, w.home, nil, "init"); e != nil {
		t.Fatal(out)
	}
	return w
}

// checkout creates a repository with its own remote and one commit.
func (w world) checkout(name string) (dir, head string) {
	w.t.Helper()
	dir = filepath.Join(w.t.TempDir(), name)
	if e := os.MkdirAll(dir, 0700); e != nil {
		w.t.Fatal(e)
	}
	w.git(dir, "init", "-q", "-b", "main")
	w.git(dir, "config", "user.email", "t@example.invalid")
	w.git(dir, "config", "user.name", "Tester")
	w.git(dir, "remote", "add", "origin", "https://github.com/isolation-test/"+name+".git")
	return dir, commit(w.t, dir, "main.txt", name)
}

func (w world) git(dir string, args ...string) {
	w.t.Helper()
	if out, e := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); e != nil {
		w.t.Fatal(string(out))
	}
}

// server starts one agent's MCP server in dir.
func (w world) server(client, dir string, extra ...string) *mcp.ClientSession {
	w.t.Helper()
	cs, _ := w.serverProcess(client, dir, extra...)
	return cs
}

func (w world) serverProcess(client, dir string, extra ...string) (*mcp.ClientSession, *exec.Cmd) {
	w.t.Helper()
	return w.serverEnv(client, dir, nil, extra...)
}

// serverEnv starts a server with env added to an environment that names no
// client session, also when the tests themselves run inside a client.
func (w world) serverEnv(client, dir string, env []string, extra ...string) (*mcp.ClientSession, *exec.Cmd) {
	w.t.Helper()
	cmd := exec.Command(liteBinary(w.t), append([]string{"--data", w.home, "mcp-stdio", "--token-file", filepath.Join(w.home, ".secrets", client+"_token")}, extra...)...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "CLAUDE_CODE_SESSION_ID=", "CLAUDE_PROJECT_DIR="), env...)
	return w.connect(client, cmd), cmd
}

func testContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 20*time.Second)
}

// hook runs one lifecycle event as its own process, with the working directory
// and environment the client gives it.
func (w world) hook(client, event, dir string, payload map[string]any, env ...string) (string, error) {
	w.t.Helper()
	b, _ := json.Marshal(payload)
	cmd := exec.Command(liteBinary(w.t), "--data", w.home, "lifecycle", client, event)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "CLAUDE_PROJECT_DIR="), env...)
	cmd.Stdin = bytes.NewReader(b)
	out, e := cmd.CombinedOutput()
	return string(out), e
}

func (w world) mustHook(client, event, dir string, payload map[string]any, env ...string) string {
	w.t.Helper()
	out, e := w.hook(client, event, dir, payload, env...)
	if e != nil {
		w.t.Fatalf("%s %s: %v\n%s", client, event, e, out)
	}
	return out
}

func (w world) project(name string) string {
	w.t.Helper()
	out, e := run(w.t, w.home, nil, "call", "resolve_project", fmt.Sprintf(`{"repository":"https://github.com/isolation-test/%s"}`, name))
	var v struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if e != nil || json.Unmarshal([]byte(out), &v) != nil || v.Data.ID == "" {
		w.t.Fatalf("project %s: %v %s", name, e, out)
	}
	return v.Data.ID
}

func (w world) register(c *mcp.ClientSession, name string) string {
	w.t.Helper()
	return id(invoke(w.t, c, "create_project", map[string]any{"name": name, "repository": "https://github.com/isolation-test/" + name + ".git"}, false))
}

func (w world) sql(query string, args ...any) int {
	return fixture{t: w.t, home: w.home}.sql(query, args...)
}

func sessionID(t *testing.T, out string) string {
	t.Helper()
	return regexpFind(t, out, `Session ([0-9a-f-]{36}) \(revision`)[1]
}

// tryTool returns a tool's error text, or "" when it succeeded.
func tryTool(t *testing.T, c *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r, e := c.CallTool(ctx, &mcp.CallToolParams{Name: "memory_" + name, Arguments: args})
	if e != nil {
		return e.Error()
	}
	if r.IsError {
		return r.Content[0].(*mcp.TextContent).Text
	}
	return ""
}

func flat(t *testing.T, v any) string { return string(mustJSON(t, v)) }

// ---- Reproductions: each of these fails on 0.1.0-dev (6903516).

func TestReproTwoSessionsOfOneClientShareAMemorySession(t *testing.T) {
	w := newWorld(t)
	dir, _ := w.checkout("alpha")
	first := sessionID(t, w.mustHook("claude", "start", dir, map[string]any{"session_id": "native-1", "cwd": dir, "source": "startup"}))
	out := w.mustHook("claude", "start", dir, map[string]any{"session_id": "native-2", "cwd": dir, "source": "startup"})
	if second := sessionID(t, out); second == first || strings.Contains(out, "resumed") {
		t.Errorf("a second, independent client session was told to continue the first one's session %s", first)
	}
	if n := w.sql("SELECT COUNT(*) FROM sessions"); n != 2 {
		t.Errorf("%d memory sessions for 2 client sessions", n)
	}
}

func TestReproHooksFollowTheAgentIntoAnotherProject(t *testing.T) {
	w := newWorld(t)
	alpha, _ := w.checkout("alpha")
	beta, _ := w.checkout("beta")
	in := map[string]any{"session_id": "native-1", "cwd": alpha, "source": "startup"}
	env := "CLAUDE_PROJECT_DIR=" + alpha
	first := sessionID(t, w.mustHook("claude", "start", alpha, in, env))
	w.mustHook("claude", "start", beta, map[string]any{"session_id": "native-of-beta", "cwd": beta, "source": "startup"}, "CLAUDE_PROJECT_DIR="+beta)
	b := w.project("beta")
	before := w.sql("SELECT COUNT(*) FROM events WHERE project_id=?", b)
	// The agent of alpha runs `cd ../beta`; Claude Code then runs its hooks there.
	moved := map[string]any{"session_id": "native-1", "cwd": beta}
	w.mustHook("claude", "checkpoint", beta, moved, env)
	w.mustHook("claude", "idle", beta, moved, env)
	moved["source"] = "compact"
	out := w.mustHook("claude", "start", beta, moved, env)
	if n := w.sql("SELECT COUNT(*) FROM events WHERE project_id=?", b); n != before {
		t.Errorf("%d events of alpha's agent were recorded in beta", n-before)
	}
	if strings.Contains(out, b) || !strings.Contains(out, w.project("alpha")) {
		t.Error("after compaction alpha's agent was handed beta's briefing")
	}
	if got := sessionID(t, out); got != first {
		t.Errorf("after compaction alpha's agent was moved from session %s to %s", first, got)
	}
}

func TestReproServerServesAnotherProject(t *testing.T) {
	w := newWorld(t)
	alpha, head := w.checkout("alpha")
	beta, betaHead := w.checkout("beta")
	a, b := w.server("claude", alpha), w.server("codex", beta)
	pa, pb := w.register(a, "alpha"), w.register(b, "beta")
	invoke(t, b, "record_decision", map[string]any{"project_id": pb, "operation_id": "beta-decision", "title": "Beta only", "body": "Beta uses a queue."}, false)
	total := "SELECT (SELECT COUNT(*) FROM events WHERE project_id=?1)+(SELECT COUNT(*) FROM records WHERE project_id=?1)+(SELECT COUNT(*) FROM sessions WHERE project_id=?1)"
	before := w.sql(total, pb)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"get_project_context", map[string]any{"project_id": pb}},
		{"get_latest_handoff", map[string]any{"project_id": pb}},
		{"list_tasks", map[string]any{"project_id": pb}},
		{"start_session", map[string]any{"project_id": pb, "operation_id": "wrong-start", "agent": "claude", "git_revision": betaHead}},
		{"create_task", map[string]any{"project_id": pb, "operation_id": "wrong-task", "title": "Wrong project"}},
		{"record_note", map[string]any{"project_id": pb, "operation_id": "wrong-note", "title": "Wrong", "body": "Alpha's agent writes into beta."}},
	} {
		if tryTool(t, a, c.tool, c.args) == "" {
			t.Errorf("%s: alpha's agent was served beta", c.tool)
		}
	}
	if n := w.sql(total, pb); n != before {
		t.Errorf("alpha's agent added %d rows to beta", n-before)
	}
	invoke(t, a, "start_session", map[string]any{"project_id": pa, "operation_id": "right-start", "agent": "claude", "git_revision": head}, false)
}

func TestReproSameOperationIDReturnsAnotherAgentsSession(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	a, b := w.server("claude", dir), w.server("claude", dir)
	p := w.register(a, "alpha")
	args := map[string]any{"project_id": p, "operation_id": "start-session-1", "agent": "claude-code", "git_revision": head, "branch": "main"}
	first := id(invoke(t, a, "start_session", args, false))
	if msg := tryTool(t, b, "start_session", args); msg == "" {
		t.Errorf("a second agent that also chose operation_id start-session-1 was given the first agent's session %s", first)
	} else if !strings.Contains(msg, "unique operation_id") {
		t.Error("the refusal does not say what to do:", msg)
	}
	if again := id(invoke(t, a, "start_session", args, false)); again != first {
		t.Error("the agent's own retry no longer returns its session")
	}
}

func TestReproTwoAgentsHoldOneTask(t *testing.T) {
	w := newWorld(t)
	dir, _ := w.checkout("alpha")
	a, b := w.server("claude", dir), w.server("claude", dir)
	p := w.register(a, "alpha")
	task := id(invoke(t, a, "create_task", map[string]any{"project_id": p, "operation_id": "create-task", "title": "Edit parser.go"}, false))
	invoke(t, a, "claim_task", map[string]any{"project_id": p, "task_id": task, "operation_id": "claim-by-a", "expected_revision": 1}, false)
	if tryTool(t, b, "claim_task", map[string]any{"project_id": p, "task_id": task, "operation_id": "claim-by-b", "expected_revision": 2}) == "" {
		t.Error("a second running agent claimed a task the first one is working on")
	}
	if tryTool(t, b, "update_task", map[string]any{"project_id": p, "task_id": task, "operation_id": "update-by-b", "expected_revision": 2, "state": "implemented"}) == "" {
		t.Error("a second running agent changed a task the first one is working on")
	}
}

func TestReproAnAgentWritesToAnotherAgentsSession(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	a, b := w.server("claude", dir), w.server("claude", dir)
	p := w.register(a, "alpha")
	sess := id(invoke(t, a, "start_session", map[string]any{"project_id": p, "operation_id": "start-by-a", "agent": "claude", "git_revision": head}, false))
	if tryTool(t, b, "checkpoint_session", map[string]any{"project_id": p, "session_id": sess, "operation_id": "checkpoint-by-b", "expected_revision": 1, "git_revision": head, "body": "I continue this."}) == "" {
		t.Error("a second agent took over a session whose agent is still running")
	}
	if tryTool(t, b, "finish_session", map[string]any{"project_id": p, "session_id": sess, "operation_id": "finish-by-b", "expected_revision": 1, "git_revision": head, "body": "Done."}) == "" {
		t.Error("a second agent finished a session whose agent is still running")
	}
	invoke(t, a, "checkpoint_session", map[string]any{"project_id": p, "session_id": sess, "operation_id": "checkpoint-by-a", "expected_revision": 1, "git_revision": head, "body": "Mine."}, false)
}

func TestReproBriefingHandsOverRunningWork(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	a := w.server("claude", dir)
	p := w.register(a, "alpha")
	sess := id(invoke(t, a, "start_session", map[string]any{"project_id": p, "operation_id": "start-by-a", "agent": "claude", "git_revision": head}, false))
	invoke(t, a, "record_note", map[string]any{"project_id": p, "session_id": sess, "operation_id": "request-a", "title": "User request", "body": "REQUEST-OF-A: rewrite the parser"}, false)
	invoke(t, a, "checkpoint_session", map[string]any{"project_id": p, "session_id": sess, "operation_id": "checkpoint-a", "expected_revision": 1, "git_revision": head, "body": "CHECKPOINT-OF-A: next edit parser.go"}, false)
	invoke(t, a, "record_decision", map[string]any{"project_id": p, "session_id": sess, "operation_id": "decision-a", "title": "Parser", "body": "SHARED-DECISION: keep the grammar in one file"}, false)
	b := w.server("codex", dir)
	brief := flat(t, invoke(t, b, "get_project_context", map[string]any{"project_id": p, "git_revision": head}, false))
	for _, private := range []string{"REQUEST-OF-A", "CHECKPOINT-OF-A"} {
		if strings.Contains(brief, private) {
			t.Errorf("an unrelated agent's briefing carries %s from an agent that is still running", private)
		}
	}
	if !strings.Contains(brief, "SHARED-DECISION") {
		t.Error("shared project knowledge is missing from the briefing")
	}
	// Once that agent is gone its work is there to be continued, as before.
	a.Close()
	brief = flat(t, invoke(t, b, "get_project_context", map[string]any{"project_id": p, "git_revision": head}, false))
	for _, handed := range []string{"REQUEST-OF-A", "CHECKPOINT-OF-A"} {
		if !strings.Contains(brief, handed) {
			t.Errorf("%s of an agent that has exited is missing from the briefing", handed)
		}
	}
}

func TestReproQueuedWriteIsReplayedAsAnotherClient(t *testing.T) {
	w := newWorld(t)
	dir, _ := w.checkout("alpha")
	if out, e := run(t, w.home, nil, "capture", "set", "prompts", "--yes"); e != nil {
		t.Fatal(out)
	}
	in := map[string]any{"session_id": "native-1", "cwd": dir, "source": "startup"}
	w.mustHook("claude", "start", dir, in)
	unlock := lockMemory(t, w.home)
	in["prompt"] = "QUEUED-REQUEST: keep Arabic text intact end to end"
	if out := w.mustHook("claude", "prompt", dir, in, "THOTH_SQLITE_BUSY_MS=300"); !strings.Contains(out, "queued") {
		t.Fatal("write was not queued:", out)
	}
	unlock()
	w.mustHook("codex", "idle", dir, map[string]any{"session_id": "codex-1", "cwd": dir})
	w.mustHook("claude", "idle", dir, in)
	if n := w.sql("SELECT COUNT(*) FROM records WHERE body LIKE 'QUEUED-REQUEST%' AND principal_id='claude' AND session_id IS NOT NULL"); n != 1 {
		b, _ := os.ReadFile(filepath.Join(w.home, "capture", "rejected.jsonl"))
		t.Errorf("Claude's queued request was recorded %d times in its own session; rejected: %s", n, b)
	}
}

func lockMemory(t *testing.T, home string) func() {
	t.Helper()
	db := openRaw(t, home)
	conn, e := db.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); e != nil {
		t.Fatal(e)
	}
	return func() {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		conn.Close()
		db.Close()
	}
}

// TestReproConcurrentAgentsOnTwoProjects runs eight agents at once, four in
// each of two projects, all sharing two credentials and the same habits
// (operation IDs, task numbers). Every agent also tries the other project's ID
// with every write, as an agent that lost track would.
func TestReproConcurrentAgentsOnTwoProjects(t *testing.T) {
	w := newWorld(t)
	const agents, steps = 4, 12
	type job struct {
		dir, head, project, mark string
		c                        *mcp.ClientSession
	}
	var jobs []*job
	ids := map[string]string{}
	for _, name := range []string{"alpha", "beta"} {
		dir, head := w.checkout(name)
		for i := 0; i < agents; i++ {
			j := &job{dir: dir, head: head, mark: fmt.Sprintf("%s-agent-%d", name, i), c: w.server([]string{"claude", "codex"}[i%2], dir)}
			if i == 0 {
				ids[name] = w.register(j.c, name)
			}
			j.project = ids[name]
			jobs = append(jobs, j)
		}
	}
	other := map[string]string{ids["alpha"]: ids["beta"], ids["beta"]: ids["alpha"]}
	var wg sync.WaitGroup
	sessions := make([]string, len(jobs))
	for n, j := range jobs {
		wg.Add(1)
		go func(n int, j *job) {
			defer wg.Done()
			ctx := context.Background()
			call := func(tool string, args map[string]any) (map[string]any, string) {
				r, e := j.c.CallTool(ctx, &mcp.CallToolParams{Name: "memory_" + tool, Arguments: args})
				if e != nil {
					return nil, e.Error()
				}
				text := r.Content[0].(*mcp.TextContent).Text
				if r.IsError {
					return nil, text
				}
				var v struct {
					Data map[string]any `json:"data"`
				}
				_ = json.Unmarshal([]byte(text), &v)
				return v.Data, ""
			}
			start := map[string]any{"project_id": j.project, "operation_id": "start-0001", "agent": "agent", "git_revision": j.head}
			s, msg := call("start_session", start)
			if s == nil { // told that the ID is taken: do what the message says
				start["operation_id"] = "start-" + j.mark
				if s, msg = call("start_session", start); s == nil {
					t.Error(j.mark, "cannot start:", msg)
					return
				}
			}
			sessions[n] = fmt.Sprint(s["id"])
			for k := 0; k < steps; k++ {
				note := map[string]any{"project_id": j.project, "session_id": s["id"], "operation_id": fmt.Sprintf("%s-step-%d", j.mark, k), "title": "Step", "body": fmt.Sprintf("%s step %d", j.mark, k)}
				if _, msg := call("record_note", note); msg != "" {
					t.Error(j.mark, "own write refused:", msg)
				}
				note["project_id"], note["operation_id"] = other[j.project], fmt.Sprintf("%s-stray-%d", j.mark, k)
				delete(note, "session_id")
				if _, msg := call("record_note", note); msg == "" {
					t.Error(j.mark, "wrote into the other project")
				}
			}
			if _, msg := call("finish_session", map[string]any{"project_id": j.project, "session_id": s["id"], "operation_id": "finish-" + j.mark, "expected_revision": 1, "git_revision": j.head, "body": j.mark + " completed"}); msg != "" {
				t.Error(j.mark, "cannot finish its own session:", msg)
			}
		}(n, j)
	}
	wg.Wait()
	seen := map[string]bool{}
	for n, s := range sessions {
		if seen[s] {
			t.Error(jobs[n].mark, "shares a session with another agent")
		}
		seen[s] = true
	}
	for name, p := range ids {
		foreign := map[string]string{"alpha": "beta", "beta": "alpha"}[name] + "-agent-%"
		if n := w.sql("SELECT COUNT(*) FROM records WHERE project_id=? AND body LIKE ?", p, foreign); n != 0 {
			t.Errorf("%d records of the other project's agents in %s", n, name)
		}
		if n := w.sql("SELECT COUNT(*) FROM records WHERE project_id=? AND kind='note'", p); n != agents*steps {
			t.Errorf("%s has %d notes, want %d", name, n, agents*steps)
		}
	}
	// Every note sits in the session of the agent that wrote it.
	if n := w.sql("SELECT COUNT(*) FROM (SELECT session_id FROM records WHERE kind='note' GROUP BY session_id HAVING COUNT(DISTINCT SUBSTR(body,1,INSTR(body,' step')))>1)"); n != 0 {
		t.Errorf("%d sessions contain notes of more than one agent", n)
	}
}
