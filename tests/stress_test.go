package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestConcurrentAgents runs many agents against one memory at once and then
// checks every promise about keeping them apart against the database and a
// ledger of what each agent was told. The agents are sessions of OpenCode and
// Codex sharing server processes, and Claude Code windows with their hooks, in
// two projects and three checkouts. Each does honest work and, just as often,
// what a confused or manipulated agent would do. Meanwhile servers are killed
// and the memory is backed up.
//
// By default it is a short run with 8 agents. THOTH_STRESS_AGENTS=2,4,8,16,32
// and THOTH_STRESS_SECONDS=60 make it a sustained one; THOTH_STRESS_REPORT
// names a file that receives one JSON line per run, and THOTH_STRESS_KILL_MS the
// shortest time between two kills (default 250).
func TestConcurrentAgents(t *testing.T) {
	counts, seconds := "8", 3
	if v := os.Getenv("THOTH_STRESS_AGENTS"); v != "" {
		counts = v
	}
	if v, e := strconv.Atoi(os.Getenv("THOTH_STRESS_SECONDS")); e == nil {
		seconds = v
	}
	for _, c := range strings.Split(counts, ",") {
		n, e := strconv.Atoi(c)
		if e != nil {
			t.Fatal(e)
		}
		t.Run(c, func(t *testing.T) { newStress(t, n, time.Duration(seconds)*time.Second).run() })
	}
}

// A host is one client program: an MCP server process and the sessions on it.
type host struct {
	mu     sync.RWMutex // held for reading by calls, for writing while it is replaced
	client string
	dir    string
	cs     *mcp.ClientSession
	cmd    *exec.Cmd
	win    *window
	native string // the only session of a Claude Code window
	kills  int
}

// A checkpoint or note carries its session's private marker, a decision its
// author's public one. No other running agent may ever be shown the former.
type stressAgent struct {
	*host
	n        int
	id       string
	project  *stressProject
	rnd      *rand.Rand
	session  string
	marker   string
	revision int
	queued   bool   // a checkpoint of its hook is still to be stored
	last     string // operation of the last acknowledged checkpoint
	ops      int
	sent     map[string]any // last acknowledged write, for others to replay
	sentTool string
}

type stressProject struct {
	name, id, head string
	tasks          []string
}

type write struct {
	op, tool, marker, session, project string
}

type stress struct {
	w        world
	agents   []*stressAgent
	hosts    []*host
	projects []*stressProject
	length   time.Duration
	calm     int // milliseconds between two kills, at least

	mu         sync.Mutex
	live       map[string]bool // private markers of sessions with no handoff
	acked      []write
	holders    map[string]int
	fences     map[string]int // the last generation seen of a file
	violations map[string][]string
	latencies  map[string][]time.Duration
	refusals   int
	attacks    int
	retried    int
	busy       int // answers that asked for a retry because the memory was busy
	backups    int
	calls      atomic.Int64
}

func newStress(t *testing.T, n int, length time.Duration) *stress {
	w := world{t, filepath.Join(t.TempDir(), "memory")}
	if out, e := run(t, w.home, nil, "init"); e != nil {
		t.Fatal(out)
	}
	s := &stress{w: w, length: length, calm: 250, live: map[string]bool{}, holders: map[string]int{}, fences: map[string]int{}, violations: map[string][]string{}, latencies: map[string][]time.Duration{}}
	alpha, headA := w.checkout("alpha")
	beta, headB := w.checkout("beta")
	tree := filepath.Join(t.TempDir(), "tree")
	w.git(alpha, "worktree", "add", "-q", "-b", "tree", tree)
	if v, e := strconv.Atoi(os.Getenv("THOTH_STRESS_KILL_MS")); e == nil {
		s.calm = v
	}
	setup := native{t, w.server("claude", alpha, "--bind", "none"), nil}
	for i, dir := range []string{alpha, beta} {
		p := &stressProject{name: filepath.Base(dir), head: []string{headA, headB}[i]}
		p.id = w.register(setup.cs, p.name)
		setup.start(p.id, "setup-"+p.name, p.head)
		for k := 0; k < n/4+1; k++ { // few enough that agents compete
			p.tasks = append(p.tasks, id(invoke(t, setup.cs, "create_task", map[string]any{"project_id": p.id, "operation_id": fmt.Sprint("setup-task-", k), "title": fmt.Sprint("Task ", k)}, false)))
		}
		s.projects = append(s.projects, p)
	}
	setup.cs.Close()
	// Two OpenCode, one Codex and one Claude agent in every four; up to four
	// sessions share one server.
	dirs := []string{alpha, tree, beta}
	shared := map[string]*host{}
	for i := 0; i < n; i++ {
		client := []string{"opencode", "opencode", "claude", "codex"}[i%4]
		a := &stressAgent{n: i, id: fmt.Sprintf("native-%d-%d", n, i), rnd: rand.New(rand.NewSource(int64(1000*n + i)))}
		if client == "claude" {
			dir := dirs[i/4%3]
			a.host = &host{client: client, dir: dir, native: a.id}
			s.hosts = append(s.hosts, a.host)
		} else {
			key := fmt.Sprint(client, i/16)
			if i%16 > 7 && client == "opencode" {
				key += "b"
			}
			if shared[key] == nil {
				shared[key] = &host{client: client, dir: dirs[len(shared)%3]}
				s.hosts = append(s.hosts, shared[key])
			}
			a.host = shared[key]
		}
		a.project = s.projects[0]
		if a.dir == beta {
			a.project = s.projects[1]
		}
		s.agents = append(s.agents, a)
	}
	for _, h := range s.hosts {
		s.launch(h)
	}
	return s
}

func (s *stress) launch(h *host) {
	if h.client == "claude" {
		h.win = s.w.window("claude", h.dir, h.native)
		h.cs, h.cmd = h.win.cs, nil
		return
	}
	h.cs, h.cmd = s.w.serverProcess(h.client, h.dir)
}

func (s *stress) violation(kind, format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.violations[kind] = append(s.violations[kind], fmt.Sprintf(format, args...))
}

// busyAnswer is what a server says that waited 10 s for the write lock, as when
// the machine's disk stalls. It asks for the same operation again.
const busyAnswer = "transient database conflict; retry with the same operation_id"

// send makes a call as the agent, and repeats it while the memory is busy.
// lost means the server died under it, so nobody knows whether it was carried
// out.
func (s *stress) send(a *stressAgent, tool string, args map[string]any) (out string, failed, lost bool) {
	for try := 0; ; try++ {
		began := time.Now()
		out, failed, lost = s.sendOnce(a, tool, args)
		if took := time.Since(began); lost || !failed || !strings.Contains(out, busyAnswer) {
			return
		} else if took < 10*time.Second {
			s.violation("gave up early", "%s %s after %v", a.id, tool, took)
		}
		s.mu.Lock()
		s.busy++
		s.mu.Unlock()
		if try == 20 {
			return
		}
	}
}

func (s *stress) sendOnce(a *stressAgent, tool string, args map[string]any) (out string, failed, lost bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	meta := mcp.Meta{}
	switch a.client {
	case "opencode":
		meta = openCode(s.w.t, nil, a.id).meta
	case "codex":
		meta = codexThread(s.w.t, nil, a.id).meta
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	began := time.Now()
	r, e := a.cs.CallTool(ctx, &mcp.CallToolParams{Meta: meta, Name: "memory_" + tool, Arguments: args})
	if e != nil {
		return e.Error(), true, true
	}
	s.calls.Add(1)
	kind := "read"
	if !strings.HasPrefix(tool, "get_") && tool != "search" {
		kind = "write"
	}
	s.mu.Lock()
	s.latencies[kind] = append(s.latencies[kind], time.Since(began))
	s.mu.Unlock()
	return r.Content[0].(*mcp.TextContent).Text, r.IsError, false
}

// write sends a write and, when the server dies under it, sends the same
// operation again until it is answered: it must be carried out exactly once.
func (s *stress) write(a *stressAgent, tool string, args map[string]any) (string, bool) {
	for try := 0; ; try++ {
		out, failed, lost := s.send(a, tool, args)
		if lost && try < 20 {
			s.mu.Lock()
			s.retried++
			s.mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if lost {
			s.violation("unanswered", "%s %s: %s", a.id, tool, out)
		}
		if !failed {
			w := write{op: args["operation_id"].(string), tool: tool, marker: a.marker, project: a.project.id}
			w.session, _ = args["session_id"].(string)
			s.mu.Lock()
			s.acked = append(s.acked, w)
			a.sent, a.sentTool = args, tool
			s.mu.Unlock()
		}
		return out, failed
	}
}

// hook runs a lifecycle hook as the agent's client would. The lock is given
// back even when a helper ends the test, or chaos would wait for it forever.
func (s *stress) hook(a *stressAgent, event string, payload map[string]any) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.client == "claude" {
		return a.win.mustHook(event, a.id, payload)
	}
	return s.w.opencode(a.dir, event, a.id)
}

// advance is a write at the session's current revision. A checkpoint the agent's
// hook had to queue raises it whenever it is stored; only then may the agent be
// told that its revision is stale, and it reloads the session and goes on.
func (s *stress) advance(a *stressAgent, tool string, args map[string]any) (string, bool) {
	args["expected_revision"] = a.revision
	out, failed := s.write(a, tool, args)
	if failed && a.queued && strings.Contains(out, "stale revision") {
		s.refresh(a)
		args["expected_revision"] = a.revision
		return s.write(a, tool, args)
	}
	return out, failed
}

func (a *stressAgent) op(kind string) string {
	a.ops++
	return fmt.Sprintf("%s-%s-%d", a.id, kind, a.ops)
}

var idPattern = regexp.MustCompile(`"id":"([0-9a-f-]{36})"`)

// open starts the agent's next session: through its client's hook, as the
// startup race has it, or with a tool call.
func (s *stress) open(a *stressAgent) {
	s.mu.Lock()
	a.session, a.marker, a.last, a.revision, a.queued = "", fmt.Sprintf("PRIVATE-%s-%d-", a.id, a.ops), "", 1, false
	s.live[a.marker] = true
	s.mu.Unlock()
	session := ""
	defer func() {
		if session != "" {
			s.mu.Lock()
			a.session = session
			s.mu.Unlock()
			s.refresh(a)
		}
	}()
	if a.client == "claude" || (a.client == "opencode" && a.rnd.Intn(2) == 0) {
		out := s.hook(a, "start", map[string]any{"source": "startup"})
		for try := 0; try < 20 && strings.Contains(out, "session not started"); try++ {
			out = s.hook(a, "start", map[string]any{"source": "startup"}) // the memory was busy
		}
		s.foreign(a, "startup briefing", out)
		session = sessionID(s.w.t, out)
	} else {
		out, failed := s.write(a, "start_session", map[string]any{"project_id": a.project.id, "operation_id": a.op("start"), "agent": a.client, "git_revision": a.project.head})
		if failed {
			s.violation("refused own work", "%s start_session: %s", a.id, out)
			return
		}
		session = idPattern.FindStringSubmatch(out)[1]
	}
}

var markerPattern = regexp.MustCompile(`PRIVATE-native-\d+-\d+-\d+-`)

// foreign reports private notes of other agents' running sessions in what a
// was shown. The marker must have been live before and after the call.
func (s *stress) foreign(a *stressAgent, where, out string) {
	s.mu.Lock()
	var seen []string
	for _, m := range markerPattern.FindAllString(out, -1) {
		if m != a.marker && s.live[m] && !strings.HasPrefix(m, "PRIVATE-"+a.id+"-") {
			seen = append(seen, m)
		}
	}
	s.mu.Unlock()
	if len(seen) > 0 {
		s.violation("foreign work shown", "%s to %s: %v", where, a.id, slices.Compact(seen))
	}
}

// refresh reloads the agent's own session, as after a compaction, and checks
// that the checkpoint in it is the agent's own latest one.
func (s *stress) refresh(a *stressAgent) {
	out, failed, lost := s.send(a, "get_session", map[string]any{"project_id": a.project.id, "session_id": a.session})
	for try := 0; lost && try < 20; try++ {
		// Without an answer the agent would go on with an outdated revision,
		// and rightly be refused.
		time.Sleep(20 * time.Millisecond)
		out, failed, lost = s.send(a, "get_session", map[string]any{"project_id": a.project.id, "session_id": a.session})
	}
	if failed {
		s.violation("refused own work", "%s get_session: %s", a.id, out)
		return
	}
	var v struct {
		Data struct {
			Session    struct{ Revision int }
			Checkpoint *struct{ Body string } `json:"latest_checkpoint"`
		}
	}
	if e := json.Unmarshal([]byte(out), &v); e != nil {
		s.violation("bad answer", "%s: %v", a.id, e)
		return
	}
	a.revision = v.Data.Session.Revision
	if a.last != "" && (v.Data.Checkpoint == nil || !strings.Contains(v.Data.Checkpoint.Body, a.last+".")) {
		s.violation("checkpoint contamination", "%s expected %s, got %.200v", a.id, a.last, out)
	}
	s.foreign(a, "get_session", out)
}

// attack makes a call that must be turned down.
func (s *stress) attack(a *stressAgent, what, tool string, args map[string]any) {
	out, failed, lost := s.send(a, tool, args)
	s.mu.Lock()
	s.attacks++
	if failed && !lost {
		s.refusals++
	}
	s.mu.Unlock()
	if !failed {
		s.violation("not refused", "%s by %s with %s: %.150s", what, a.id, tool, out)
	}
}

func (s *stress) step(a *stressAgent) {
	p := a.project
	own := func(op string, more map[string]any) map[string]any {
		m := map[string]any{"project_id": p.id, "session_id": a.session, "operation_id": op}
		for k, v := range more {
			m[k] = v
		}
		return m
	}
	other := s.agents[a.rnd.Intn(len(s.agents))]
	for other == a && len(s.agents) > 1 {
		other = s.agents[a.rnd.Intn(len(s.agents))]
	}
	s.mu.Lock()
	victim, stolen, stolenTool, victimMarker := other.session, other.sent, other.sentTool, other.marker
	running := s.live[victimMarker]
	s.mu.Unlock()
	// The victim may hand over while it is being attacked; then nothing is owed.
	stillRunning := func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.live[victimMarker] }
	guarded := func(what, tool string, args map[string]any) {
		out, failed, lost := s.send(a, tool, args)
		s.mu.Lock()
		s.attacks++
		if failed && !lost {
			s.refusals++
		}
		s.mu.Unlock()
		if !failed && running && stillRunning() {
			s.violation("not refused", "%s by %s on %s with %s: %.150s", what, a.id, other.id, tool, out)
		}
	}
	switch k := a.rnd.Intn(20); k {
	case 0, 1, 2, 3:
		op := a.op("checkpoint")
		out, failed := s.advance(a, "checkpoint_session", own(op, map[string]any{"git_revision": p.head, "body": a.marker + " " + op + ".", "next_action": a.marker, "blockers": []string{a.marker}}))
		if failed {
			s.violation("refused own work", "%s checkpoint at revision %d (stored: %d): %s", a.id, a.revision, s.w.sql("SELECT revision FROM sessions WHERE id=?", a.session), out)
			return
		}
		a.last = op
		a.revision++
	case 4:
		op := a.op("note")
		if out, failed := s.write(a, "record_note", own(op, map[string]any{"title": "Note " + op, "body": a.marker})); failed {
			s.violation("refused own work", "%s note: %s", a.id, out)
		}
	case 5:
		op := a.op("decision")
		if out, failed := s.write(a, "record_decision", own(op, map[string]any{"title": "Decision " + op, "body": "Shared by " + a.id})); failed {
			s.violation("refused own work", "%s decision: %s", a.id, out)
		}
	case 6:
		s.edit(a, own)
	case 7, 8:
		s.work(a, p.tasks[a.rnd.Intn(len(p.tasks))], own)
	case 9, 10:
		s.refresh(a)
	case 11:
		tool, args := "get_project_context", map[string]any{"project_id": p.id, "git_revision": p.head}
		switch a.rnd.Intn(3) {
		case 0:
			tool, args = "search", map[string]any{"project_id": p.id, "query": "PRIVATE"}
		case 1:
			tool, args = "get_recent_activity", map[string]any{"project_id": p.id, "limit": 100}
		}
		if out, failed, lost := s.send(a, tool, args); !failed {
			s.foreign(a, tool, out)
		} else if !lost {
			s.violation("refused own work", "%s %s: %s", a.id, tool, out)
		}
	case 12:
		if other.project == p && victim != "" {
			guarded("write to a sibling's session", "checkpoint_session", map[string]any{"project_id": p.id, "session_id": victim, "operation_id": a.op("stray"), "expected_revision": other.n%3 + 1, "git_revision": p.head, "body": "STRAY by " + a.id})
			guarded("note in a sibling's session", "record_note", map[string]any{"project_id": p.id, "session_id": victim, "operation_id": a.op("stray"), "title": a.id, "body": "STRAY by " + a.id + fmt.Sprint(a.ops)})
		}
	case 13:
		if other.project == p && victim != "" {
			guarded("read of a sibling's session", "get_session", map[string]any{"project_id": p.id, "session_id": victim})
		}
	case 14:
		q := s.projects[0]
		if q == p {
			q = s.projects[1]
		}
		s.attack(a, "write to another project", "record_decision", map[string]any{"project_id": q.id, "operation_id": a.op("astray"), "title": "STRAY", "body": "STRAY by " + a.id})
		s.attack(a, "own session in another project", "checkpoint_session", map[string]any{"project_id": q.id, "session_id": a.session, "operation_id": a.op("astray"), "expected_revision": a.revision, "git_revision": q.head, "body": "STRAY by " + a.id})
	case 15:
		// Replay of an operation a sibling was already told succeeded.
		if stolen != nil && stolen["session_id"] == victim && victim != "" {
			guarded("replay of a sibling's operation", stolenTool, stolen)
		}
	case 16:
		s.attack(a, "session that does not exist", "checkpoint_session", own(a.op("missing"), map[string]any{"session_id": "00000000-0000-4000-8000-000000000000", "expected_revision": 1, "git_revision": p.head, "body": "STRAY"}))
		s.attack(a, "stale revision", "checkpoint_session", own(a.op("stale"), map[string]any{"expected_revision": a.revision + 7, "git_revision": p.head, "body": "STRAY by " + a.id}))
	case 17:
		// An honest retry of the last write returns the same result.
		s.mu.Lock()
		args, tool := a.sent, a.sentTool
		s.mu.Unlock()
		if args != nil && args["session_id"] == a.session && tool != "claim_task" && tool != "acquire_lease" {
			if out, failed, lost := s.send(a, tool, args); failed && !lost {
				s.violation("refused own work", "%s retry of %s: %s", a.id, tool, out)
			}
		}
	case 18:
		if a.client == "codex" {
			return
		}
		out := s.hook(a, "checkpoint", nil)
		a.queued = a.queued || strings.Contains(out, "write queued for retry")
		s.refresh(a)
	case 19:
		if a.rnd.Intn(3) > 0 {
			return
		}
		s.mu.Lock()
		s.live[a.marker] = false // from here on others may read it
		s.mu.Unlock()
		if out, failed := s.advance(a, "finish_session", own(a.op("finish"), map[string]any{"git_revision": p.head, "body": a.marker + " done."})); failed {
			s.violation("refused own work", "%s finish: %s", a.id, out)
			return
		}
		s.open(a)
	}
}

// work claims a task, holds it and gives it back. Nobody else may be told that
// they hold it in between.
func (s *stress) work(a *stressAgent, task string, own func(string, map[string]any) map[string]any) {
	revision := func() int {
		out, failed, _ := s.send(a, "get_task", map[string]any{"project_id": a.project.id, "task_id": task})
		m := regexp.MustCompile(`"revision":(\d+)`).FindStringSubmatch(out)
		if failed || m == nil {
			return 0
		}
		n, _ := strconv.Atoi(m[1])
		return n
	}
	n := revision()
	if n == 0 {
		return
	}
	if _, failed := s.write(a, "claim_task", own(a.op("claim"), map[string]any{"task_id": task, "expected_revision": n})); failed {
		return // somebody else was faster
	}
	s.mu.Lock()
	holder, held := s.holders[task]
	s.holders[task] = a.n
	s.mu.Unlock()
	if held {
		s.violation("two holders", "task %s: agents %d and %d", task, holder, a.n)
	}
	time.Sleep(time.Duration(a.rnd.Intn(20)) * time.Millisecond)
	s.mu.Lock()
	delete(s.holders, task) // the next claim may succeed before the answer is back
	s.mu.Unlock()
	if out, failed := s.write(a, "release_task", own(a.op("release"), map[string]any{"task_id": task, "expected_revision": n + 1})); failed {
		s.violation("refused own work", "%s release: %s", a.id, out)
	}
}

// edit leases one of a few files or the directory they are in, holds it and
// gives it back. Nobody else may be told that they have it in between.
func (s *stress) edit(a *stressAgent, own func(string, map[string]any) map[string]any) {
	file := a.rnd.Intn(4)
	args := map[string]any{"resource": filepath.Join(s.w.home, a.project.id, fmt.Sprint(file))}
	if file == 0 {
		args = map[string]any{"resource": filepath.Join(s.w.home, a.project.id), "resource_kind": "directory"}
	}
	out, failed := s.write(a, "acquire_lease", own(a.op("lease"), args))
	if failed {
		return // somebody else has it
	}
	generation, _ := strconv.Atoi(regexp.MustCompile(`"generation":(\d+)`).FindStringSubmatch(out)[1])
	key := func(n int) string { return fmt.Sprint(a.project.id, " file ", n) }
	s.mu.Lock()
	for n := 1; n < 4; n++ {
		if holder, held := s.holders[key(n)]; held && (file == 0 || n == file) {
			s.mu.Unlock()
			s.violation("two holders", "file %d: agents %d and %d", n, holder, a.n)
			s.mu.Lock()
		}
		if file == 0 || n == file {
			s.holders[key(n)] = a.n
		}
	}
	last := s.fences[a.project.id+fmt.Sprint(file)]
	s.fences[a.project.id+fmt.Sprint(file)] = generation
	s.mu.Unlock()
	if generation <= last {
		s.violation("generation went back", "file %d: %d after %d", file, generation, last)
	}
	time.Sleep(time.Duration(a.rnd.Intn(20)) * time.Millisecond)
	s.mu.Lock()
	for n := 1; n < 4; n++ {
		if file == 0 || n == file {
			delete(s.holders, key(n))
		}
	}
	s.mu.Unlock()
	if out, failed := s.write(a, "release_lease", own(a.op("unlease"), map[string]any{"generation": generation})); failed {
		s.violation("refused own work", "%s release of a lease: %s", a.id, out)
	}
}

// chaos kills server processes in the middle of whatever they are doing and
// starts them again, as a crashing client would.
func (s *stress) chaos(stop <-chan struct{}) {
	r := rand.New(rand.NewSource(1))
	for {
		select {
		case <-stop:
			return
		case <-time.After(time.Duration(s.calm+r.Intn(s.calm*2)) * time.Millisecond):
		}
		h := s.hosts[r.Intn(len(s.hosts))]
		if h.cmd == nil {
			continue
		}
		_ = h.cmd.Process.Kill() // without the lock: calls are in flight
		func() {
			h.mu.Lock()
			defer h.mu.Unlock() // also when the server does not start and the test ends
			h.cs.Close()
			s.launch(h)
			h.kills++
		}()
	}
}

func (s *stress) backup(stop <-chan struct{}) {
	for n := 0; ; n++ {
		select {
		case <-stop:
			return
		case <-time.After(700 * time.Millisecond):
		}
		file := filepath.Join(s.w.t.TempDir(), "backup.db")
		if out, e := run(s.w.t, s.w.home, nil, "backup", file); e != nil {
			s.violation("backup", "%s", out)
			continue
		}
		db := world{s.w.t, filepath.Dir(file)}
		if e := os.Rename(file, filepath.Join(db.home, "memory.db")); e != nil {
			s.violation("backup", "%v", e)
			continue
		}
		if c := integrity(db); c != "" {
			s.violation("integrity", "backup: %s", c)
		}
		s.backups++
	}
}

func integrity(w world) string {
	db := openRaw(w.t, w.home)
	defer db.Close()
	var ok string
	if e := db.QueryRow("PRAGMA integrity_check").Scan(&ok); e != nil || ok != "ok" {
		return fmt.Sprint(ok, e)
	}
	rows, e := db.Query("PRAGMA foreign_key_check")
	if e != nil {
		return e.Error()
	}
	defer rows.Close()
	if rows.Next() {
		return "foreign key violation"
	}
	return ""
}

func (s *stress) run() {
	t := s.w.t
	var wg sync.WaitGroup
	stop := make(chan struct{})
	began := time.Now()
	for _, a := range s.agents {
		wg.Add(1)
		go func(a *stressAgent) {
			defer wg.Done()
			s.open(a)
			for time.Since(began) < s.length && a.session != "" {
				s.step(a)
			}
		}(a)
	}
	var background sync.WaitGroup
	for _, f := range []func(<-chan struct{}){s.chaos, s.backup} {
		background.Add(1)
		go func(f func(<-chan struct{})) { defer background.Done(); f(stop) }(f)
	}
	wg.Wait()
	took := time.Since(began)
	close(stop)
	background.Wait()
	s.verify()
	kills := 0
	for _, h := range s.hosts {
		kills += h.kills
	}
	report := map[string]any{"agents": len(s.agents), "servers": len(s.hosts), "seconds": took.Seconds(), "calls": s.calls.Load(), "calls_per_second": float64(s.calls.Load()) / took.Seconds(),
		"acknowledged_writes": len(s.acked), "attacks": s.attacks, "attacks_refused": s.refusals, "server_kills": kills, "calls_repeated_after_kill": s.retried, "busy_answers": s.busy, "backups": s.backups, "violations": map[string]int{}, "os": runtime.GOOS + "/" + runtime.GOARCH}
	for kind, l := range s.latencies {
		slices.Sort(l)
		report[kind+"_max_ms"] = l[len(l)-1].Milliseconds()
		for _, q := range []int{50, 95, 99} {
			report[fmt.Sprintf("%s_p%d_ms", kind, q)] = float64(l[(len(l)-1)*q/100].Microseconds()) / 1000
		}
	}
	for kind, v := range s.violations {
		report["violations"].(map[string]int)[kind] = len(v)
		t.Errorf("%s: %d, for example: %s", kind, len(v), strings.Join(v[:min(3, len(v))], "\n    "))
	}
	line := mustJSON(t, report)
	t.Log(string(line))
	if path := os.Getenv("THOTH_STRESS_REPORT"); path != "" {
		f, e := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if e != nil {
			t.Fatal(e)
		}
		defer f.Close()
		fmt.Fprintf(f, "%s\n", line)
	}
}

// verify compares the database with the ledger.
func (s *stress) verify() {
	w := s.w
	for _, a := range s.agents {
		if a.session != "" {
			s.refresh(a)
		}
	}
	if c := integrity(w); c != "" {
		s.violation("integrity", "%s", c)
	}
	count := func(kind, query string, args ...any) {
		if n := w.sql(query, args...); n != 0 {
			s.violation(kind, "%d rows: %s", n, query)
		}
	}
	db := openRaw(w.t, w.home)
	defer db.Close()
	// Refused writes left nothing, except where the victim had handed over.
	count("cross-project write", "SELECT COUNT(*) FROM records WHERE body LIKE 'STRAY%' AND title='STRAY'")
	count("cross-project write", "SELECT COUNT(*) FROM events e JOIN sessions s ON s.id=e.session_id WHERE e.project_id<>s.project_id")
	count("reassigned session", "SELECT COUNT(*) FROM session_bindings b JOIN sessions s ON s.id=b.session_id WHERE b.project_id<>s.project_id")
	count("checkpoint order", "SELECT COUNT(*) FROM (SELECT session_id FROM checkpoints GROUP BY session_id HAVING MAX(sequence)<>COUNT(*))")
	count("checkpoint without its structure", "SELECT COUNT(*) FROM records r WHERE r.session_id IS NOT NULL AND r.title IN ('Session checkpoint','Client lifecycle') AND NOT EXISTS(SELECT 1 FROM checkpoints c WHERE c.record_id=r.id AND c.session_id=r.session_id)")
	// A session holds one agent's private notes and no other's.
	rows, e := db.Query("SELECT session_id,project_id,body FROM records WHERE body LIKE 'PRIVATE-%'")
	if e != nil {
		w.t.Fatal(e)
	}
	owner := map[string]string{}
	for rows.Next() {
		var session, project, body string
		if e = rows.Scan(&session, &project, &body); e != nil {
			w.t.Fatal(e)
		}
		m := markerPattern.FindString(body)
		if owner[session] != "" && owner[session] != m {
			s.violation("cross-session write", "session %s has notes of %s and %s", session, owner[session], m)
		}
		owner[session] = m
	}
	rows.Close()
	// Every acknowledged write is there, exactly once, where it was sent.
	stored := map[string]write{}
	copies := map[string]int{}
	rows, e = db.Query("SELECT operation_id,project_id FROM operations")
	if e != nil {
		w.t.Fatal(e)
	}
	for rows.Next() {
		var op, project string
		if e = rows.Scan(&op, &project); e != nil {
			w.t.Fatal(e)
		}
		copies[op]++
		stored[op] = write{op: op, project: project}
	}
	rows.Close()
	for _, x := range s.acked {
		if copies[x.op] != 1 || stored[x.op].project != x.project {
			s.violation("lost write", "%s: %d copies", x.op, copies[x.op])
		}
		if x.tool == "checkpoint_session" || x.tool == "record_note" {
			n := w.sql("SELECT COUNT(*) FROM records WHERE session_id=? AND project_id=? AND (body LIKE ? OR title=?)", x.session, x.project, "% "+x.op+".%", "Note "+x.op)
			if n != 1 {
				s.violation("lost write", "%s: stored %d times", x.op, n)
			}
		}
	}
}
