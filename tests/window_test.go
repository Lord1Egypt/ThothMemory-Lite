package tests

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A window stands for one running client program: a process of its own that
// starts the MCP server and runs the hooks, as clients do. Lite recognizes a
// client by that process, so tests about several windows need several of them.
type window struct {
	native
	w       world
	dir     string
	env     []string
	control *json.Encoder
	replies *json.Decoder
}

type hookRun struct {
	Args  []string
	Dir   string
	Env   []string
	Stdin []byte
}
type hookResult struct {
	Out    string
	Failed bool
}

const windowEnv = "THOTH_TEST_WINDOW"

func TestMain(m *testing.M) {
	if os.Getenv(windowEnv) != "" {
		os.Exit(runWindow())
	}
	if !raceEnabled {
		os.Exit(m.Run())
	}
	// Race reports of server and hook processes would be lost on their
	// standard error, so they go to files, and any file is a failure.
	dir, e := os.MkdirTemp("", "thoth-lite-race-")
	if e != nil {
		panic(e)
	}
	os.Setenv("GORACE", "log_path="+filepath.Join(dir, "race"))
	code := m.Run()
	reports, _ := filepath.Glob(filepath.Join(dir, "race*"))
	for _, r := range reports {
		b, _ := os.ReadFile(r)
		os.Stderr.Write(b)
		code = 1
	}
	os.RemoveAll(dir)
	os.Exit(code)
}

// runWindow is the window's process: arguments are the server's command line,
// standard input and output its MCP connection, descriptors 3 and 4 the
// hooks the test asks for.
func runWindow() int {
	os.Unsetenv(windowEnv)
	go func() {
		in, out := json.NewDecoder(bufio.NewReader(os.NewFile(3, "control"))), json.NewEncoder(os.NewFile(4, "replies"))
		for {
			var h hookRun
			if in.Decode(&h) != nil {
				return
			}
			cmd := exec.Command(h.Args[0], h.Args[1:]...)
			cmd.Dir, cmd.Env, cmd.Stdin = h.Dir, h.Env, bytes.NewReader(h.Stdin)
			b, e := cmd.CombinedOutput()
			_ = out.Encode(hookResult{string(b), e != nil})
		}
	}()
	server := exec.Command(os.Args[1], os.Args[2:]...)
	server.Stdin, server.Stdout, server.Stderr = os.Stdin, os.Stdout, os.Stderr
	if server.Run() != nil {
		return 1
	}
	return 0
}

// window opens a client window in dir whose client session is named id.
func (w world) window(client, dir, id string) *window {
	w.t.Helper()
	n := &window{w: w, dir: dir, env: append(os.Environ(), "CLAUDE_CODE_SESSION_ID="+id, "CLAUDE_PROJECT_DIR="+dir)}
	args := []string{liteBinary(w.t), "--data", w.home, "mcp-stdio", "--token-file", filepath.Join(w.home, ".secrets", client+"_token")}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir, cmd.Env = dir, n.env
	if runtime.GOOS != "windows" { // there, clients have no command hooks and Lite no process identity
		self, e := os.Executable()
		if e != nil {
			w.t.Fatal(e)
		}
		in, control, e1 := os.Pipe()
		replies, out, e2 := os.Pipe()
		if e1 != nil || e2 != nil {
			w.t.Fatal(e1, e2)
		}
		cmd = exec.Command(self, args...)
		cmd.Dir, cmd.Env, cmd.ExtraFiles = dir, append(n.env, windowEnv+"=1"), []*os.File{in, out}
		n.control, n.replies = json.NewEncoder(control), json.NewDecoder(replies)
		w.t.Cleanup(func() {
			for _, f := range []io.Closer{control, replies, in, out} {
				f.Close()
			}
		})
	}
	n.native = native{t: w.t, cs: w.connect(client, cmd)}
	return n
}

func (w world) connect(client string, cmd *exec.Cmd) *mcp.ClientSession {
	w.t.Helper()
	ctx, cancel := testContext()
	defer cancel()
	cs, e := mcp.NewClient(&mcp.Implementation{Name: client, Version: "test"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if e != nil {
		w.t.Fatal(client, e)
	}
	w.t.Cleanup(func() { cs.Close() })
	return cs
}

// hook runs one of the window's Claude Code hooks.
func (n *window) hook(event, id string, payload map[string]any) (string, bool) {
	n.t.Helper()
	in := map[string]any{"session_id": id, "cwd": n.dir}
	for k, v := range payload {
		in[k] = v
	}
	stdin := mustJSON(n.t, in)
	args := []string{liteBinary(n.t), "--data", n.w.home, "lifecycle", "claude", event}
	if n.control == nil {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir, cmd.Env, cmd.Stdin = n.dir, n.env, bytes.NewReader(stdin)
		b, e := cmd.CombinedOutput()
		return string(b), e != nil
	}
	// Clients run hook commands through a shell.
	args = append([]string{"sh", "-c", `"$0" "$@"; exit $?`}, args...)
	if e := n.control.Encode(hookRun{args, n.dir, n.env, stdin}); e != nil {
		n.t.Fatal(e)
	}
	var r hookResult
	if e := n.replies.Decode(&r); e != nil {
		n.t.Fatal(e)
	}
	return r.Out, r.Failed
}

func (n *window) mustHook(event, id string, payload map[string]any) string {
	n.t.Helper()
	out, failed := n.hook(event, id, payload)
	if failed {
		n.t.Fatalf("%s: %s", event, out)
	}
	return out
}

func (n *window) begin(id, source string) string {
	n.t.Helper()
	return sessionID(n.t, n.mustHook("start", id, map[string]any{"source": source}))
}

// /clear starts a new conversation in the same window: same program, same MCP
// server, but a new client session that the server's environment does not name.
func TestNewConversationInTheSameWindow(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	a, b := w.window("claude", dir, "first"), w.window("claude", dir, "other")
	one, other := a.begin("first", "startup"), b.begin("other", "startup")
	p := w.project("alpha")
	a.ok("checkpoint_session", progress(p, one, "checkpoint-one", head, 1, "x"))
	a.mustHook("end", "first", map[string]any{"reason": "clear"})
	two := a.begin("second", "clear")
	if two == one || two == other {
		t.Fatal("a new conversation continued an old memory session")
	}
	b.refused("another window's new conversation", "checkpoint_session", progress(p, two, "stray-two", head, 1, "x"))
	a.ok("checkpoint_session", progress(p, two, "checkpoint-two", head, 1, "x"))
	a.mustHook("checkpoint", "second", nil)
	b.ok("checkpoint_session", progress(p, other, "checkpoint-other", head, 1, "x"))
}

// A conversation resumed in a second window belongs to that window.
func TestConversationResumedInAnotherWindow(t *testing.T) {
	w := newWorld(t)
	dir, head := w.checkout("alpha")
	a := w.window("claude", dir, "talk")
	sess := a.begin("talk", "startup")
	p := w.project("alpha")
	a.ok("checkpoint_session", progress(p, sess, "checkpoint-a", head, 1, "x"))
	b := w.window("claude", dir, "talk")
	if got := b.begin("talk", "resume"); got != sess {
		t.Fatal("the resumed conversation did not get its session back")
	}
	a.refused("the window it was resumed from", "checkpoint_session", progress(p, sess, "checkpoint-late", head, 2, "x"))
	b.ok("checkpoint_session", progress(p, sess, "checkpoint-b", head, 2, "x"))
	a.refused("the window it was resumed from", "checkpoint_session", progress(p, sess, "checkpoint-later", head, 3, "x"))
	if out, failed := a.hook("checkpoint", "talk", nil); failed {
		t.Error("the first window's hooks fail:", out)
	}
	if n := w.sql("SELECT revision FROM sessions WHERE id=?", sess); n != 3 {
		t.Error("the first window's hook wrote to the session; revision", n)
	}
	b.mustHook("checkpoint", "talk", nil)
}
