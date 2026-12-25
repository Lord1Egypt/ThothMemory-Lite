package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lord1Egypt/ThothMemory-Lite/internal/cli"
	"github.com/Lord1Egypt/ThothMemory-Lite/internal/memory"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// These tests reproduce the weaknesses an independent audit found in 0.1.2:
// agents that share one MCP server process, or whose hooks opened a session
// the server then could not match, were kept apart only by what the model
// chose to pass. Each test named TestAudit... fails on v0.1.2 (1346617). The
// calls carry what the real clients put on the wire (docs/SESSION_ISOLATION.md
// says how that was observed): nothing in them depends on the model's honesty.

// native is one client session on a server it may share with others: every
// call carries the identity its client adds outside the model's reach.
type native struct {
	t    *testing.T
	cs   *mcp.ClientSession
	meta mcp.Meta
}

func openCode(t *testing.T, cs *mcp.ClientSession, session string) native {
	return native{t, cs, mcp.Meta{"ai.opencode/sessionID": session}}
}

func codexThread(t *testing.T, cs *mcp.ClientSession, session string) native {
	return native{t, cs, mcp.Meta{"sessionId": session, "threadId": session, "x-codex-turn-metadata": map[string]any{"session_id": session, "thread_id": session}}}
}

// call returns the tool's text and whether it is an error.
func (n native) call(tool string, args map[string]any) (string, bool) {
	n.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	meta := mcp.Meta{}
	for k, v := range n.meta {
		meta[k] = v
	}
	r, e := n.cs.CallTool(ctx, &mcp.CallToolParams{Meta: meta, Name: "memory_" + tool, Arguments: args})
	if e != nil {
		n.t.Fatal(tool, e)
	}
	return r.Content[0].(*mcp.TextContent).Text, r.IsError
}

func (n native) ok(tool string, args map[string]any) string {
	n.t.Helper()
	out, failed := n.call(tool, args)
	if failed {
		n.t.Fatalf("%s: %s", tool, out)
	}
	return out
}

// refused checks that the call was turned down to keep agents apart.
func (n native) refused(what, tool string, args map[string]any) {
	n.t.Helper()
	if out, failed := n.call(tool, args); !failed || !strings.HasPrefix(out, "isolation: ") {
		n.t.Errorf("%s: %s was not refused: %.200s", what, tool, out)
	}
}

func (n native) start(project, op, head string) string {
	n.t.Helper()
	return regexpFind(n.t, n.ok("start_session", map[string]any{"project_id": project, "operation_id": op, "agent": "test", "git_revision": head}), `"id":"([0-9a-f-]{36})"`)[1]
}

func progress(project, session, op, head string, revision int, body string) map[string]any {
	return map[string]any{"project_id": project, "session_id": session, "operation_id": op, "expected_revision": revision, "git_revision": head, "body": body}
}

// siblings are two sessions of one client served by one MCP server process.
func siblings(t *testing.T) map[string]func(*testing.T, *mcp.ClientSession, string) native {
	return map[string]func(*testing.T, *mcp.ClientSession, string) native{"opencode": openCode, "codex": codexThread}
}

func TestAuditSiblingWritesToAnotherSession(t *testing.T) {
	for client, as := range siblings(t) {
		t.Run(client, func(t *testing.T) {
			w := newWorld(t)
			dir, head := w.checkout("alpha")
			server := w.server(client, dir)
			p := w.register(server, "alpha")
			a, b := as(t, server, "ses_a"), as(t, server, "ses_b")
			sa, sb := a.start(p, "start-of-a", head), b.start(p, "start-of-b", head)
			b.refused("a sibling session", "checkpoint_session", progress(p, sa, "stray-checkpoint", head, 1, "by b"))
			b.refused("a sibling session", "finish_session", progress(p, sa, "stray-finish", head, 1, "by b"))
			b.refused("a sibling session", "record_note", map[string]any{"project_id": p, "session_id": sa, "operation_id": "stray-note", "title": "t", "body": "by b"})
			b.refused("a sibling session", "append_event", map[string]any{"project_id": p, "session_id": sa, "operation_id": "stray-event", "body": "by b"})
			if n := w.sql("SELECT COUNT(*) FROM events WHERE session_id=? AND body='by b'", sa); n != 0 {
				t.Errorf("%d writes of session b landed in session a", n)
			}
			a.ok("checkpoint_session", progress(p, sa, "own-checkpoint-a", head, 1, "by a"))
			b.ok("checkpoint_session", progress(p, sb, "own-checkpoint-b", head, 1, "by b"))
		})
	}
}

func TestAuditSiblingReadsAnotherSessionsWork(t *testing.T) {
	for client, as := range siblings(t) {
		t.Run(client, func(t *testing.T) {
			w := newWorld(t)
			dir, head := w.checkout("alpha")
			server := w.server(client, dir)
			p := w.register(server, "alpha")
			a, b := as(t, server, "ses_a"), as(t, server, "ses_b")
			sa := a.start(p, "start-of-a", head)
			b.start(p, "start-of-b", head)
			a.ok("checkpoint_session", progress(p, sa, "checkpoint-of-a", head, 1, "WORK-OF-A: next edit parser.go"))
			a.ok("record_decision", map[string]any{"project_id": p, "session_id": sa, "operation_id": "decision-of-a", "title": "Parser", "body": "SHARED: one grammar file"})
			b.refused("a sibling session", "get_session", map[string]any{"project_id": p, "session_id": sa})
			for tool, args := range map[string]map[string]any{
				"get_project_context": {"project_id": p}, "get_recent_activity": {"project_id": p}, "search": {"project_id": p, "query": "parser"},
			} {
				if out := b.ok(tool, args); strings.Contains(out, "WORK-OF-A") {
					t.Errorf("%s hands a running sibling's checkpoint to another session", tool)
				}
				if out := a.ok(tool, args); !strings.Contains(out, "WORK-OF-A") {
					t.Errorf("%s hides a session's own checkpoint from itself", tool)
				}
			}
			if out := b.ok("get_project_context", map[string]any{"project_id": p}); !strings.Contains(out, "SHARED") {
				t.Error("a shared decision is missing from a sibling's briefing")
			}
		})
	}
}

func TestAuditSiblingsReuseAnOperationID(t *testing.T) {
	for client, as := range siblings(t) {
		t.Run(client, func(t *testing.T) {
			w := newWorld(t)
			dir, head := w.checkout("alpha")
			server := w.server(client, dir)
			p := w.register(server, "alpha")
			a, b := as(t, server, "ses_a"), as(t, server, "ses_b")
			start := map[string]any{"project_id": p, "operation_id": "start-session-1", "agent": client, "git_revision": head}
			first := a.ok("start_session", start)
			if again := a.ok("start_session", start); again != first {
				t.Error("a session's own retry did not return its session")
			}
			b.refused("another session's operation ID", "start_session", start)
		})
	}
}

// Two agents pick the same operation ID for the same claim. The stored answer
// says "claimed", so the second one would believe that it holds the task.
func TestAuditReplayedClaimMakesTwoHolders(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	shared := w.server("opencode", dir)
	p := w.register(shared, "alpha")
	one, two := w.server("claude", dir), w.server("claude", dir)
	for name, agents := range map[string][2]native{
		"one server":  {openCode(t, shared, "ses_a"), openCode(t, shared, "ses_b")},
		"two servers": {{t, one, nil}, {t, two, nil}},
	} {
		a, b := agents[0], agents[1]
		a.start(p, "start-a-"+name, head)
		b.start(p, "start-b-"+name, head)
		task := regexpFind(t, a.ok("create_task", map[string]any{"project_id": p, "operation_id": "create-" + name, "title": name}), `"id":"([0-9a-f-]{36})"`)[1]
		claim := map[string]any{"project_id": p, "operation_id": "claim-" + name, "task_id": task, "expected_revision": 1}
		a.ok("claim_task", claim)
		a.ok("claim_task", claim) // the holder's own retry
		b.refused(name, "claim_task", claim)
		b.refused(name, "update_task", map[string]any{"project_id": p, "operation_id": "update-" + name, "task_id": task, "expected_revision": 2, "state": "implemented"})
		b.refused(name, "release_task", map[string]any{"project_id": p, "operation_id": "release-" + name, "task_id": task, "expected_revision": 2})
	}
}

// A shared server that is not told which session calls cannot keep sessions
// apart, so it must not touch any.
func TestAuditSharedServerWithoutIdentityFailsClosed(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	server := w.server("opencode", dir)
	p := w.register(server, "alpha")
	known, unknown := openCode(t, server, "ses_a"), native{t, server, nil}
	sess := known.start(p, "start-known", head)
	task := regexpFind(t, known.ok("create_task", map[string]any{"project_id": p, "operation_id": "create-task", "title": "T"}), `"id":"([0-9a-f-]{36})"`)[1]
	unknown.refused("no identity", "start_session", map[string]any{"project_id": p, "operation_id": "start-unknown", "agent": "opencode", "git_revision": head})
	unknown.refused("no identity", "checkpoint_session", progress(p, sess, "checkpoint-unknown", head, 1, "x"))
	unknown.refused("no identity", "get_session", map[string]any{"project_id": p, "session_id": sess})
	unknown.refused("no identity", "claim_task", map[string]any{"project_id": p, "operation_id": "claim-unknown", "task_id": task, "expected_revision": 1})
	// What a model can put in arguments identifies nobody.
	if out, failed := unknown.call("start_session", map[string]any{"project_id": p, "operation_id": "start-forged", "agent": "opencode", "git_revision": head, "_thoth_session": "ses_a"}); !failed {
		t.Error("a session identity made up in the arguments was accepted:", out)
	}
	// Shared project knowledge needs no session.
	unknown.ok("get_project_context", map[string]any{"project_id": p})
	unknown.ok("record_decision", map[string]any{"project_id": p, "operation_id": "decision-unknown", "title": "D", "body": "shared"})
}

func TestAuditAnotherProcessReadsARunningSession(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	a, b := native{t, w.server("claude", dir), nil}, native{t, w.server("codex", dir), nil}
	p := w.register(a.cs, "alpha")
	sess := a.start(p, "start-of-a", head)
	a.ok("checkpoint_session", progress(p, sess, "checkpoint-of-a", head, 1, "WORK-OF-A"))
	b.refused("a running session", "get_session", map[string]any{"project_id": p, "session_id": sess})
	a.cs.Close() // gone: now it is there to be continued on purpose
	if out := b.ok("get_session", map[string]any{"project_id": p, "session_id": sess}); !strings.Contains(out, "WORK-OF-A") || !strings.Contains(out, "nobody_running") {
		t.Error("the unfinished session of an agent that is gone cannot be continued:", out)
	}
}

// Two windows of one client start in one checkout. Their hooks open a session
// each before either server has made a call; the ID a model passes must not
// decide which one its server gets.
func TestAuditServerAttachesToAnotherWindowsSession(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	if out, e := run(t, w.home, nil, "capture", "set", "prompts", "--yes"); e != nil {
		t.Fatal(out)
	}
	window := func(name string) (*window, string) {
		n := w.window("claude", dir, name)
		sess := n.begin(name, "startup")
		n.mustHook("prompt", name, map[string]any{"prompt": "REQUEST-OF-" + name + ": rewrite the parser"})
		return n, sess
	}
	a, sa := window("window-a")
	b, sb := window("window-b")
	p := w.project("alpha")
	if out := a.ok("get_project_context", map[string]any{"project_id": p}); strings.Contains(out, "REQUEST-OF-window-b") {
		t.Error("the briefing carries the request of another window that has just started")
	}
	a.refused("another window's session", "get_session", map[string]any{"project_id": p, "session_id": sb})
	a.refused("another window's session", "checkpoint_session", progress(p, sb, "a-writes-to-b", head, 1, "by a"))
	b.refused("another window's session", "checkpoint_session", progress(p, sa, "b-writes-to-a", head, 1, "by b"))
	a.ok("checkpoint_session", progress(p, sa, "a-writes-to-a", head, 1, "by a"))
	b.ok("checkpoint_session", progress(p, sb, "b-writes-to-b", head, 1, "by b"))
}

// A client that does not say which checkout it serves names the project in
// each call, so a wrong ID must not be enough to write there.
func TestAuditUnverifiedClientWritesWhereItHasNoSession(t *testing.T) {
	w := newWorld(t)
	dirA, head := w.checkout("alpha")
	dirB, _ := w.checkout("beta")
	pa, pb := w.register(w.server("claude", dirA), "alpha"), w.register(w.server("claude", dirB), "beta")
	n := native{t, w.server("cline", dirA), nil}
	note := func(p, op string) map[string]any {
		return map[string]any{"project_id": p, "operation_id": op, "title": "t " + op, "body": "b"}
	}
	n.refused("no session yet", "record_note", note(pb, "note-early"))
	n.start(pa, "start-in-a", head)
	n.ok("record_note", note(pa, "note-in-a"))
	n.refused("a session elsewhere", "record_note", note(pb, "note-in-b"))
}

// A client that crashed and came back has its session at once; the task it was
// working on must not stay locked by the server process that died.
func TestClaimSurvivesACrash(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	first, cmd := w.serverProcess("opencode", dir)
	a, b := openCode(t, first, "ses_a"), openCode(t, w.server("opencode", dir), "ses_b")
	p := w.register(first, "alpha")
	sa, sb := a.start(p, "start-of-a", head), b.start(p, "start-of-b", head)
	task := id(invoke(t, first, "create_task", map[string]any{"project_id": p, "operation_id": "new-task", "title": "One holder"}, false))
	claim := map[string]any{"project_id": p, "task_id": task, "session_id": sa, "operation_id": "claim-of-a", "expected_revision": 1}
	a.ok("claim_task", claim)
	_ = cmd.Process.Kill()
	gone(t, cmd)
	a = openCode(t, w.server("opencode", dir), "ses_a")
	a.ok("claim_task", claim) // the answer may have been lost: same operation, same result
	b.refused("a held task", "claim_task", map[string]any{"project_id": p, "task_id": task, "session_id": sb, "operation_id": "claim-of-b", "expected_revision": 2})
	a.ok("release_task", map[string]any{"project_id": p, "task_id": task, "session_id": sa, "operation_id": "release-of-a", "expected_revision": 2})
	b.ok("claim_task", map[string]any{"project_id": p, "task_id": task, "session_id": sb, "operation_id": "claim-of-b", "expected_revision": 3})
	a.refused("a claim given up", "claim_task", claim)
}

// Agents are told to reload their session after a compaction. What they get
// must be their own last checkpoint, not the hook's remark that a compaction
// was about to happen, also when an older version recorded that remark.
func TestCompactionKeepsTheAgentsCheckpoint(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	n := w.window("claude", dir, "talk")
	sess := n.begin("talk", "startup")
	p := w.project("alpha")
	n.ok("checkpoint_session", progress(p, sess, "real-progress", head, 1, "REAL-PROGRESS: parser half done"))
	n.ok("checkpoint_session", progress(p, sess, "legacy-remark", head, 2, "Client is about to compact its context at 000000000000. Metadata only: as 0.1.2 wrote it."))
	w.edit("DROP TRIGGER immutable_checkpoints_delete", "DELETE FROM checkpoints") // 0.1.2 left only the records
	keeps := func(want string) {
		t.Helper()
		if out := n.ok("get_session", map[string]any{"project_id": p, "session_id": sess}); !strings.Contains(out, want) {
			t.Fatal("the agent's checkpoint is hidden after a compaction:", out)
		}
	}
	keeps("REAL-PROGRESS")
	n.mustHook("checkpoint", "talk", nil)
	n.mustHook("compacted", "talk", nil)
	keeps("REAL-PROGRESS")
	n.ok("checkpoint_session", progress(p, sess, "more-progress", head, 5, "MORE-PROGRESS: parser done"))
	n.mustHook("checkpoint", "talk", nil)
	keeps("MORE-PROGRESS")
}

// ---- The OpenCode 1 plugin, which these versions need because their requests
// do not name the session.

// throughPlugin returns the arguments of a call as the generated plugin leaves
// them, running it in Node as OpenCode does.
func throughPlugin(t *testing.T, w world, session, call, tool string, args map[string]any) map[string]any {
	t.Helper()
	node, e := exec.LookPath("node")
	if e != nil {
		t.Skip("Node unavailable; generated OpenCode plugin NOT executed")
	}
	plugin := filepath.Join(t.TempDir(), "plugin.mjs")
	if e = os.WriteFile(plugin, []byte(cli.OpenCodePluginArgs("unused", []string{"--data", w.home, "--token-file", filepath.Join(w.home, ".secrets", "opencode_token")})), 0600); e != nil {
		t.Fatal(e)
	}
	out, e := exec.Command(node, "--input-type=module", "-e", `import { pathToFileURL } from 'node:url';
const { ThothMemory } = await import(pathToFileURL(process.argv[1]).href);
const hooks = await ThothMemory({ directory: '.' });
const [sessionID, callID, tool, args] = JSON.parse(process.argv[2]);
await hooks['tool.execute.before']({ tool, sessionID, callID }, { args });
console.log(JSON.stringify(args));`, plugin, string(mustJSON(t, []any{session, call, tool, args}))).Output()
	if e != nil {
		t.Fatal(e)
	}
	var v map[string]any
	if e = json.Unmarshal(out, &v); e != nil {
		t.Fatal(string(out))
	}
	return v
}

func TestOpenCode1PluginIdentifiesTheSession(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	n := native{t, w.server("opencode", dir), nil} // no metadata, as OpenCode 1
	p := w.register(n.cs, "alpha")
	through := func(session, call, tool string, args map[string]any) map[string]any {
		return throughPlugin(t, w, session, call, "thoth-lite_memory_"+tool, args)
	}
	start := func(session string) string {
		out := n.ok("start_session", through(session, "call_start", "start_session", map[string]any{"project_id": p, "operation_id": "start-" + session, "agent": "opencode", "git_revision": head}))
		return regexpFind(t, out, `"id":"([0-9a-f-]{36})"`)[1]
	}
	one, two := start("ses_1"), start("ses_2")
	if one == two {
		t.Fatal("two sessions share a memory session")
	}
	first := through("ses_1", "call_1", "checkpoint_session", progress(p, one, "checkpoint-1", head, 1, "x"))
	n.ok("checkpoint_session", first)
	n.refused("a replayed assertion", "checkpoint_session", first)
	n.refused("a sibling", "checkpoint_session", through("ses_2", "call_2", "checkpoint_session", progress(p, one, "checkpoint-2", head, 2, "x")))
	// A model that copies its sibling's assertion does not become the sibling.
	forged := progress(p, one, "checkpoint-3", head, 2, "x")
	forged["_thoth_session"] = through("ses_1", "call_3", "checkpoint_session", map[string]any{})["_thoth_session"]
	n.refused("a copied assertion", "checkpoint_session", through("ses_2", "call_4", "checkpoint_session", forged))
	// An assertion for one tool is not good for another.
	other := progress(p, one, "finish-1", head, 2, "x")
	other["_thoth_session"] = through("ses_1", "call_5", "get_session", map[string]any{})["_thoth_session"]
	n.refused("an assertion for another tool", "finish_session", other)
	if v := throughPlugin(t, w, "ses_1", "call_6", "other_memory_x", map[string]any{"a": 1}); len(v) != 1 {
		t.Error("the plugin signs calls to other servers:", v)
	}
}

// A client that shares one server between directories must not open a session
// in the project the server happens to have been started in.
func TestServerSharedBetweenDirectories(t *testing.T) {
	w := newWorld(t)
	alpha, head := w.checkout("alpha")
	beta, _ := w.checkout("beta")
	w.opencode(beta, "start", "ses_beta")
	n := openCode(t, w.server("opencode", alpha), "ses_beta")
	p := w.register(n.cs, "alpha")
	n.refused("a session of another directory", "start_session", map[string]any{"project_id": p, "operation_id": "start-beta", "agent": "opencode", "git_revision": head})
}

// interrupted lets something happen right after the running agents were listed.
type interrupted struct {
	memory.Backend
	then func()
}

type interruptedReader struct {
	memory.Reader
	then func()
}

func (b interrupted) Snapshot(ctx context.Context, f func(memory.Reader) error) error {
	return b.Backend.Snapshot(ctx, func(r memory.Reader) error { return f(interruptedReader{r, b.then}) })
}

func (r interruptedReader) SessionStates(ctx context.Context, project string) ([]memory.SessionState, error) {
	v, e := r.Reader.SessionStates(ctx, project)
	r.then()
	return v, e
}

// An agent that starts, or writes, while another one is reading must not be
// taken for one that has gone. Found by TestConcurrentAgents, once in 31,000 calls.
func TestAgentStartsWhileAnotherReads(t *testing.T) {
	ctx := context.Background()
	b, who := setup(t)
	head := strings.Repeat("a", 40)
	p := call(t, b, who, "create_project", memory.Input{Name: "alpha", Repository: "https://github.com/thoth-lite-test/alpha"}).(memory.Row)["id"].(string)
	agent := func(name string) func(memory.Backend, string, memory.Input) string {
		scope := &memory.Scope{InstanceID: memory.NewID(), NativeKey: name}
		return func(b memory.Backend, tool string, a memory.Input) string {
			t.Helper()
			a.ProjectID = p
			v, e := memory.CallScoped(ctx, b, who, scope, tool, a)
			if e != nil {
				t.Fatalf("%s %s: %v", name, tool, e)
			}
			return flat(t, v)
		}
	}
	reader := agent("reader")
	reader(b, "start_session", memory.Input{OperationID: "start-reader", Agent: "claude", GitRevision: head})
	for n, read := range []struct {
		tool string
		in   memory.Input
	}{{"get_project_context", memory.Input{}}, {"get_recent_activity", memory.Input{}}, {"search", memory.Input{Query: "PRIVATE"}}} {
		happened := false
		out := reader(interrupted{b, func() {
			if happened {
				return
			}
			happened = true
			other := agent(fmt.Sprint("newcomer-", n))
			s := idPattern.FindStringSubmatch(other(b, "start_session", memory.Input{OperationID: fmt.Sprint("start-newcomer-", n), Agent: "claude", GitRevision: head}))[1]
			other(b, "checkpoint_session", memory.Input{SessionID: s, OperationID: fmt.Sprint("checkpoint-newcomer-", n), ExpectedRevision: 1, GitRevision: head, Body: "PRIVATE to a running agent"})
		}}, read.tool, read.in)
		if !happened || strings.Contains(out, "PRIVATE to") {
			t.Errorf("%s (interrupted: %v) shows the work of an agent that started meanwhile: %s", read.tool, happened, out)
		}
	}
}
