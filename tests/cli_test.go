package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Lord1Egypt/ThothMemory-Lite/internal/mcptools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// liteBinary builds the real executable once per test binary run.
var liteBuild struct {
	once sync.Once
	path string
	err  error
}

func liteBinary(t *testing.T) string {
	t.Helper()
	liteBuild.once.Do(func() {
		dir, e := os.MkdirTemp("", "thoth-lite-bin-")
		if e != nil {
			liteBuild.err = e
			return
		}
		liteBuild.path = filepath.Join(dir, "thoth-lite")
		if runtime.GOOS == "windows" {
			liteBuild.path += ".exe"
		}
		args := []string{"build", "-buildvcs=false", "-o", liteBuild.path}
		if raceEnabled {
			// The servers and hooks are where the concurrency is.
			args = append(args, "-race")
		}
		out, e := exec.Command("go", append(args, "../cmd/thoth-lite")...).CombinedOutput()
		if e != nil {
			liteBuild.err = e
			liteBuild.path = string(out)
		}
	})
	if liteBuild.err != nil {
		t.Fatal(liteBuild.err, liteBuild.path)
	}
	return liteBuild.path
}

func run(t *testing.T, home string, stdin []byte, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(liteBinary(t), append([]string{"--data", home}, args...)...)
	cmd.Stdin = bytes.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	e := cmd.Run()
	if e != nil {
		return out.String() + errb.String(), e
	}
	return out.String(), nil
}

// stdioAgent launches mcp-stdio exactly as a registered client does, from a
// directory that is not a checkout: the project is the agent's to name.
func stdioAgent(t *testing.T, home, client string) (*mcp.ClientSession, *exec.Cmd) {
	t.Helper()
	return stdioAgentIn(t, home, client, t.TempDir())
}

// stdioAgentIn launches it from dir, which binds the agent to dir's project.
func stdioAgentIn(t *testing.T, home, client, dir string) (*mcp.ClientSession, *exec.Cmd) {
	t.Helper()
	cmd := exec.Command(liteBinary(t), "--data", home, "mcp-stdio", "--token-file", filepath.Join(home, ".secrets", client+"_token"))
	cmd.Dir = dir
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cs, e := mcp.NewClient(&mcp.Implementation{Name: client, Version: "test"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if e != nil {
		t.Fatal(client, e)
	}
	return cs, cmd
}

// gone waits for a process the SDK transport owns to exit, without a second
// Wait (which would race the transport's own). Unix only; on Windows the
// doctor command already proves the child exited.
func gone(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	p, _ := os.FindProcess(cmd.Process.Pid)
	for i := 0; i < 100; i++ {
		if p.Signal(syscall.Signal(0)) != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("process still running")
}

func TestLiteNativeCLIAndStdio(t *testing.T) {
	home := filepath.Join(t.TempDir(), "memory home")
	if out, e := run(t, home, nil, "init"); e != nil {
		t.Fatal(out)
	}
	if out, e := run(t, home, nil, "init"); e != nil {
		t.Fatal("repeat init:", out)
	}
	head := strings.Repeat("7", 40)
	claude, claudeCmd := stdioAgent(t, home, "claude")
	tools, e := claude.ListTools(context.Background(), nil)
	if e != nil || len(tools.Tools) != len(mcptools.Contracts) {
		t.Fatal("stdio discovery", e)
	}
	project := id(invoke(t, claude, "create_project", map[string]any{"name": "UltraLite stdio", "repository": "local:11111111-2222-4333-8444-555555555555"}, false))
	sess := id(invoke(t, claude, "start_session", map[string]any{"project_id": project, "operation_id": "ul-start", "agent": "claude-code", "git_revision": head}, false))
	task := id(invoke(t, claude, "create_task", map[string]any{"project_id": project, "operation_id": "ul-create-task", "title": "Headless memory", "git_revision": head}, false))
	invoke(t, claude, "record_decision", map[string]any{"project_id": project, "operation_id": "ul-decision", "title": "SQLite WAL", "body": "استخدام SQLite مع WAL", "git_revision": head, "session_id": sess}, false)
	// Concurrent agents in separate processes contend for one task revision.
	var wg sync.WaitGroup
	results := make(chan bool, 2)
	racers := []*exec.Cmd{}
	for _, c := range []string{"codex", "opencode"} {
		cs, cmd := stdioAgent(t, home, c)
		racers = append(racers, cmd)
		defer cs.Close()
		racer := native{t, cs, nil}
		if c == "opencode" {
			racer = openCode(t, cs, "ses_race")
		}
		racer.start(project, "ul-start-"+c, head)
		wg.Add(1)
		go func(c string, cs *mcp.ClientSession) {
			defer wg.Done()
			r, e := cs.CallTool(context.Background(), &mcp.CallToolParams{Meta: racer.meta, Name: "memory_update_task", Arguments: map[string]any{"project_id": project, "task_id": task, "operation_id": "ul-race-" + c, "expected_revision": 1, "state": "implemented"}})
			results <- e == nil && !r.IsError
		}(c, cs)
	}
	wg.Wait()
	close(results)
	wins := 0
	for ok := range results {
		if ok {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("%d stdio agents won the same revision", wins)
	}
	invoke(t, claude, "finish_session", map[string]any{"project_id": project, "session_id": sess, "operation_id": "ul-finish", "expected_revision": 1, "git_revision": head, "body": "Handoff over stdio."}, false)
	claude.Close()
	gone(t, claudeCmd) // the stdio process exits with its client
	// A different agent process resumes from the durable handoff.
	codex, _ := stdioAgent(t, home, "codex")
	h := invoke(t, codex, "get_latest_handoff", map[string]any{"project_id": project}, false).([]any)
	if len(h) != 1 || h[0].(map[string]any)["body"] != "Handoff over stdio." {
		t.Fatal("handoff not visible to the next agent", h)
	}
	codex.Close()
	// The read credential cannot write, even over stdio.
	reader, _ := stdioAgent(t, home, "read")
	invoke(t, reader, "append_event", map[string]any{"project_id": project, "operation_id": "ul-reader-write", "body": "x"}, true)
	reader.Close()
	// Revocation applies to the next session; nothing is cached.
	if out, e := run(t, home, []byte("y\n"), "permissions", "opencode", "--revoke"); e != nil {
		t.Fatal(out)
	}
	cmd := exec.Command(liteBinary(t), "--data", home, "mcp-stdio", "--token-file", filepath.Join(home, ".secrets", "opencode_token"))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if e = cmd.Run(); e == nil || !strings.Contains(stderr.String(), "unauthorized") {
		t.Fatal("revoked token was accepted:", e, stderr.String())
	}
	// Inspection runs read-only as the owner.
	if out, e := run(t, home, nil, "projects"); e != nil || !strings.Contains(out, "UltraLite stdio") {
		t.Fatal("projects:", out)
	}
	if out, e := run(t, home, nil, "search", project, "WAL"); e != nil || !strings.Contains(out, "استخدام SQLite") {
		t.Fatal("search:", out)
	}
	if out, e := run(t, home, nil, "call", "append_event", `{"project_id":"`+project+`","operation_id":"cli-write-01","body":"x"}`); e == nil {
		t.Fatal("inspection performed a write:", out)
	}
	// Backup, refuse restore while memory is in use, then restore.
	out, e := run(t, home, nil, "backup")
	if e != nil {
		t.Fatal(out)
	}
	backup := strings.TrimPrefix(strings.Split(out, "\n")[0], "Backup verified: ")
	// Verifying works while agents are connected and changes nothing.
	if out, e = run(t, home, nil, "restore", backup); e != nil || !strings.Contains(out, "nothing was changed") {
		t.Fatal("restore without --confirm must verify and succeed:", out, e)
	}
	if kept, _ := filepath.Glob(filepath.Join(home, "memory.db.before-restore-*")); len(kept) != 0 {
		t.Fatal("restore without --confirm replaced the memory", kept)
	}
	for _, c := range racers {
		_ = c.Process.Kill()
		gone(t, c)
	}
	busy, busyCmd := stdioAgent(t, home, "codex")
	if out, e = run(t, home, nil, "restore", backup, "--confirm"); e == nil || !strings.Contains(out, "in use") {
		t.Fatal("restore while in use:", out)
	}
	busy.Close()
	gone(t, busyCmd)
	if out, e = run(t, home, nil, "restore", backup, "--confirm"); e != nil {
		t.Fatal(out)
	}
	if out, e = run(t, home, nil, "doctor"); e != nil || !strings.Contains(out, "ThothMemory Lite is healthy") {
		t.Fatal("doctor after restore:", out)
	}
	// Export and re-import into a fresh UltraLite home.
	exported, e := run(t, home, nil, "export", project)
	if e != nil {
		t.Fatal(exported)
	}
	other := filepath.Join(t.TempDir(), "second")
	if out, e = run(t, other, nil, "init"); e != nil {
		t.Fatal(out)
	}
	if out, e = run(t, other, []byte(exported), "import"); e != nil {
		t.Fatal(out)
	}
	var res struct {
		Inserted map[string]int `json:"inserted"`
	}
	if e = json.Unmarshal([]byte(out), &res); e != nil || res.Inserted["records"] != 2 {
		t.Fatal("import result", out)
	}
	if out, e = run(t, other, []byte(exported), "import"); e != nil || !strings.Contains(out, `"already_imported": true`) {
		t.Fatal("repeat import", out)
	}
}
