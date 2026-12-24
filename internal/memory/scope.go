package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
)

// LiveWindow is how long a running agent is presumed alive after its last
// sign of life. A server process that exits normally is marked ended at once;
// the window only matters after a crash or power loss.
const LiveWindow = 15 * time.Minute

// IdleWindow is how long a client session on a shared server is kept as running
// without a call. The server cannot see a session close; only its process end.
const IdleWindow = time.Hour

// Scope is what a trusted integration boundary (the stdio server or a
// lifecycle hook) knows about the agent it serves. It never comes from what a
// model puts in tool arguments: a model can ask for any project, but it cannot
// change its scope.
//
// One Scope is one agent. A server process that serves several sessions of its
// client has one Scope per session (see Session).
//
// A nil *Scope is an in-process caller that is trusted to name its own project
// and session: the owner's CLI and embedders of pkg/memorycore.
type Scope struct {
	// InstanceID is this running agent. Lifecycle hooks have none.
	InstanceID string
	// NativeKey identifies the client's own session, as the client program (not
	// the model) reports it.
	NativeKey string
	// Process identifies the client program. On a server it is set only when
	// that program runs one session at a time.
	Process string
	// Shared means several sessions of the client may be behind this scope, so
	// it identifies no agent.
	Shared bool
	// Client is the client's self-reported name: telemetry, not identity.
	Client string
	// Checkout is the root of the working tree the agent was started in.
	Checkout string
	// Identities are the canonical identities of that checkout, in the order
	// they resolve to a project. With none, the project is unverified: the
	// client did not start the server inside a checkout Lite can identify.
	Identities []string

	parent *Scope // the server's own scope, for a session's scope

	mu       sync.Mutex
	children map[string]*Scope // by NativeKey
	used     time.Time         // last call of a session's scope
	project  string
	sessions map[string]string // open sessions this process attached: ID -> project
	wrote    bool
}

// Verified reports whether the scope is bound to one checkout's project.
func (s *Scope) Verified() bool { return s != nil && len(s.Identities) > 0 }

// Session returns the scope of one client session served by this process. key
// is its NativeKey, from a source the model does not control, or "" when the
// client serves several sessions and did not say which one is calling.
func (s *Scope) Session(key string, now time.Time) *Scope {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.children[key]
	if c == nil {
		c = &Scope{InstanceID: NewID(), NativeKey: key, Shared: key == "", Checkout: s.Checkout, Identities: s.Identities, parent: s}
		if s.children == nil {
			s.children = map[string]*Scope{}
		}
		s.children[key] = c
	}
	c.mu.Lock()
	c.used = now
	c.mu.Unlock()
	return c
}

// Running returns the instances of this process that are registered in the
// memory, and forgets the sessions that have been idle for IdleWindow,
// returning their instances as gone. A forgotten session that calls again is a
// new instance with the same NativeKey, so it still owns its work.
func (s *Scope) Running(now time.Time) (live, gone []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wrote {
		live = append(live, s.InstanceID)
	}
	for key, c := range s.children {
		c.mu.Lock()
		idle, wrote := now.Sub(c.used) > IdleWindow, c.wrote
		c.mu.Unlock()
		if idle {
			delete(s.children, key)
		}
		switch {
		case wrote && idle:
			gone = append(gone, c.InstanceID)
		case wrote:
			live = append(live, c.InstanceID)
		}
	}
	return live, gone
}

// sessionTools need to know which agent is calling even without a session_id.
var sessionTools = map[string]bool{"start_session": true, "claim_task": true, "update_task": true, "release_task": true, "acquire_lease": true, "release_lease": true}

// identified refuses calls about sessions and claims from an agent the server
// cannot tell from its siblings.
func (s *Scope) identified(tool string, a Input) error {
	if s == nil || !s.Shared || (a.SessionID == "" && !sessionTools[tool]) {
		return nil
	}
	return scopeError("this client runs several sessions over one memory server and did not say which one is calling, so sessions and task claims are unavailable. Nothing was read or written. Tell the user: on OpenCode 1 run `thoth-lite hooks opencode` and restart it; otherwise update OpenCode. Project knowledge can still be read, and decisions, issues and evidence recorded, without a session_id")
}

// SetClient records the client's self-reported name once it is known.
func (s *Scope) SetClient(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(name) <= 200 {
		s.Client = name
	}
}

func (s *Scope) client() string {
	if s.parent != nil {
		return s.parent.client()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Client
}

// ScopeError is a refusal that keeps agents apart. Its text is written for the
// agent that receives it and carries no stored content.
type ScopeError struct{ msg string }

// ScopePrefix starts every ScopeError, so callers that only see text can tell
// a refusal (never retried) from a transient failure.
const ScopePrefix = "isolation: "

func (e *ScopeError) Error() string { return ScopePrefix + e.msg }

func scopeError(msg string) error { return &ScopeError{msg} }

// NewScopeError is for the integration boundaries outside this package.
func NewScopeError(msg string) error { return scopeError(msg) }

// NativeKey is how one of a client's own sessions is recorded: a hash, never
// the raw identifier. Hooks and servers must derive the same value.
func NativeKey(client, id string) string {
	h := sha256.Sum256([]byte(client + "\x00" + id))
	return hex.EncodeToString(h[:16])
}

// Project returns the project this scope is bound to, or "" when the scope is
// unverified or its checkout is not registered yet. The first answer is kept:
// a running agent never moves to another project.
func (s *Scope) Project(ctx context.Context, b Backend) (string, error) {
	if !s.Verified() {
		return "", nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.project != "" {
		return s.project, nil
	}
	for _, identity := range s.Identities {
		row, e := b.ResolveProject(ctx, identity)
		if e != nil {
			return "", e
		}
		if row != nil {
			s.project = row["id"].(string)
			return s.project, nil
		}
	}
	return "", nil
}

func (s *Scope) attach(session, project string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		s.sessions = map[string]string{}
	}
	s.sessions[session] = project
	s.wrote = true
}

func (s *Scope) detach(session string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, session)
}

func (s *Scope) registered() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote = true
}

// attached returns this process's open sessions in project, and how many it
// has anywhere.
func (s *Scope) attached(project string) (in []string, total int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, p := range s.sessions {
		if p == project {
			in = append(in, id)
		}
	}
	return in, len(s.sessions)
}

// authorize refuses calls that would carry an agent into a project its
// checkout does not belong to. It runs after the credential's own allowlist.
func (s *Scope) authorize(ctx context.Context, b Backend, tool string, a Input) error {
	if s == nil {
		return nil
	}
	project, e := s.Project(ctx, b)
	if e != nil {
		return e
	}
	if tool == "create_project" {
		return s.authorizeCreate(ctx, b, project, a)
	}
	if a.ProjectID == "" {
		return nil // whole-memory reads: list_projects, resolve_project, get_health
	}
	if s.Verified() {
		switch {
		case a.ProjectID == project:
			return nil
		case tool == "search":
			// The one deliberate way to look something up elsewhere: the agent
			// names the project and the words, and every row says where it is from.
			return nil
		case project == "":
			return scopeError("this checkout's project is not registered yet; call memory_create_project with this checkout's own remote, then use the project ID it returns. Another project's ID is refused")
		}
		return scopeError("this agent was started in the checkout of project " + project + ", and the call names project " + a.ProjectID +
			". Nothing was read or written. Continue your own task in " + project + "; to work on the other project, start an agent inside its checkout. memory_search may still look something up there")
	}
	// The client did not start the server in a checkout, so the project can
	// only come from the agent's own sessions: writing to a project requires
	// starting a session there. Hooks take the project from Git themselves.
	if s.InstanceID != "" && IsWrite(tool) && tool != "start_session" && a.SessionID == "" {
		switch in, total := s.attached(a.ProjectID); {
		case len(in) > 0:
		case total > 0:
			return scopeError("your open session belongs to another project, so this write was refused. Check the project ID; if you really are switching, finish that session or call memory_start_session in project " + a.ProjectID + " first")
		default:
			return scopeError("this client does not say which checkout it works in, so a write needs your own open session in the project it names. Check that " + a.ProjectID + " is the project your user is working on, then call memory_start_session there (or pass the session_id you already have)")
		}
	}
	return nil
}

func (s *Scope) authorizeCreate(ctx context.Context, b Backend, project string, a Input) error {
	if !s.Verified() {
		return nil
	}
	repo, e := CanonicalRepository(a.Repository)
	if e != nil {
		return e
	}
	if project == "" {
		for _, identity := range s.Identities {
			if identity == repo {
				return nil
			}
		}
		return scopeError("the repository is not this checkout's own; register the project of the checkout this agent was started in")
	}
	row, e := b.ResolveProject(ctx, repo)
	if e != nil {
		return e
	}
	if row != nil && row["id"] == project {
		return nil
	}
	return scopeError("this checkout already belongs to project " + project + "; use that ID. A different repository is a different project: register it from an agent started in its own checkout, or let the owner link the identities")
}

// Binding is the runtime owner of one session.
type Binding struct {
	Instance, NativeKey, Process, Checkout string
	// Live means the owner is presumed to be running.
	Live bool
}

// ClaimHolder is the running agent behind an unexpired task claim.
type ClaimHolder struct {
	Instance, Session string
	// Live means the holder is presumed running; SessionOpen that its session
	// has no handoff yet.
	Live, SessionOpen bool
}

// SessionState describes one unfinished session's owner for briefings.
type SessionState struct {
	Session, Agent, Branch, LastSeen string
	Binding
	Tasks []string
	// Leases are the resources the session says it is working on.
	Leases []Row
}

// mine reports whether the binding belongs to this scope. A conversation that
// was resumed in another window of its client belongs to that window. After
// the user starts a new conversation in the same window, its server still
// reports the first one, so a session the window's hook opened and no running
// server uses is recognized by the client program.
func (s *Scope) mine(b Binding) bool {
	if s.InstanceID != "" && b.Instance == s.InstanceID {
		return true
	}
	sameProcess := s.Process != "" && b.Process == s.Process
	if s.NativeKey != "" && b.NativeKey == s.NativeKey {
		return sameProcess || s.Process == "" || b.Process == ""
	}
	return sameProcess && b.NativeKey != "" && (b.Instance == "" || !b.Live)
}

// unattached reports a session a lifecycle hook opened for its client, which
// that client's MCP server has not used yet.
func (b Binding) unattached() bool { return b.Instance == "" && b.NativeKey != "" }

var errSessionBusy = scopeError("that session belongs to another agent that is running now. Do not continue its work: call memory_start_session to open your own session and keep to your own task")

// own checks that this scope may write to the session, and says whether that
// takes it over from an agent that is gone. It is called with the write lock
// held.
func (s *Scope) own(b Binding, found bool) (takeover bool, e error) {
	switch {
	case !found, s.mine(b):
		return false, nil
	case s.InstanceID == "", b.Live:
		// A hook only ever writes to the session it opened, and nobody takes
		// over a running agent's session, attached to a server or not.
		return false, errSessionBusy
	}
	// The previous owner is gone: this is an explicit, deliberate resume. If it
	// was only restarting its server it finds the session taken, instead of two
	// agents both believing that it is theirs.
	return true, nil
}

// checkClaim refuses a task that another running agent holds under the same
// credential. The credential-level rule is enforced by the SQL itself.
func (s *Scope) checkClaim(h ClaimHolder, a Input) error {
	busy := scopeError("another agent that is running now holds this task. Pick a different task, or wait until it is released; do not edit the same files")
	if h.Instance != s.InstanceID {
		if h.Live {
			return busy
		}
		return nil
	}
	if h.Session == "" || !h.SessionOpen {
		return nil
	}
	if a.SessionID != "" {
		if a.SessionID != h.Session {
			return busy
		}
		return nil
	}
	if in, _ := s.attached(a.ProjectID); len(in) > 1 {
		return scopeError("several sessions share this server; pass your own session_id so the task's holder can be checked")
	}
	return nil
}

// hidden lists the sessions other agents are running now. Their working notes
// (checkpoints, observations, notes) stay out of everything this agent reads.
func (s *Scope) hidden(states []SessionState) (hide []string) {
	if s == nil {
		return nil
	}
	for _, st := range states {
		if st.Live && !s.mine(st.Binding) {
			hide = append(hide, st.Session)
		}
	}
	return hide
}

// snapshot is Backend.Snapshot for a function with a result.
func snapshot[T any](ctx context.Context, b Backend, f func(Reader) (T, error)) (v T, e error) {
	e = b.Snapshot(ctx, func(r Reader) (e error) { v, e = f(r); return e })
	return v, e
}

func othersRunning(ctx context.Context, b Reader, s *Scope, project string) ([]string, error) {
	if s == nil {
		return nil, nil
	}
	states, e := b.SessionStates(ctx, project)
	return s.hidden(states), e
}

// scopedContext annotates a briefing with who is running what.
func scopedContext(ctx context.Context, b Backend, s *Scope, project string) (sections map[string][]Row, states []SessionState, e error) {
	e = b.Snapshot(ctx, func(r Reader) (e error) {
		if states, e = r.SessionStates(ctx, project); e == nil {
			sections, e = r.Context(ctx, project, s.hidden(states))
		}
		return e
	})
	return sections, states, e
}

const (
	ownerMine       = "you"
	ownerRunning    = "another_running_agent"
	ownerUnattached = "a_client_that_just_started"
	ownerNone       = "nobody_running"
)

func (s *Scope) owner(st SessionState) string {
	switch {
	case s != nil && s.mine(st.Binding):
		return ownerMine
	case st.Live && st.unattached():
		return ownerUnattached
	case st.Live:
		return ownerRunning
	}
	return ownerNone
}

// annotate adds ownership to a briefing.
func (s *Scope) annotate(out map[string]any, sections map[string][]Row, states []SessionState) (others int) {
	byID := map[string]SessionState{}
	claimed := map[string]bool{}
	running := []Row{}
	for _, st := range states {
		byID[st.Session] = st
		o := s.owner(st)
		if o != ownerRunning && o != ownerUnattached {
			continue
		}
		row := Row{"session_id": st.Session, "agent_id": st.Agent, "branch": st.Branch, "last_seen_at": st.LastSeen, "owner": o, "claimed_task_ids": st.Tasks}
		if len(st.Leases) > 0 {
			row["leases"] = st.Leases
		}
		if s != nil && s.Checkout != "" && st.Checkout != "" {
			row["same_checkout"] = s.Checkout == st.Checkout
		}
		if o == ownerRunning {
			others++
			for _, t := range st.Tasks {
				claimed[t] = true
			}
		}
		running = append(running, row)
	}
	out["running_sessions"] = running
	for _, r := range sections["sessions"] {
		if r["status"] != "incomplete" {
			continue
		}
		id, _ := r["id"].(string)
		if st, ok := byID[id]; ok {
			r["owner"] = s.owner(st)
		} else {
			r["owner"] = ownerNone
		}
	}
	for _, r := range sections["tasks"] {
		if id, _ := r["id"].(string); claimed[id] {
			r["held_by_running_agent"] = true
		}
	}
	return others
}

// Session returns one session with its own latest checkpoint: the way an agent
// continues its own work, as opposed to the shared project briefing.
func sessionView(ctx context.Context, b Reader, s *Scope, a Input) (any, error) {
	if a.SessionID == "" {
		return nil, errors.New("session_id required")
	}
	row, checkpoint, e := b.Session(ctx, a.ProjectID, a.SessionID)
	if e != nil {
		return nil, e
	}
	if row == nil {
		return nil, errors.New("no such session in this project")
	}
	out := Row{"session": row, "latest_checkpoint": nil, "content_trust": contentTrust}
	if checkpoint != nil {
		out["latest_checkpoint"] = checkpoint
	}
	if row["status"] == "incomplete" {
		row["owner"] = ownerNone
		states, e := b.SessionStates(ctx, a.ProjectID)
		if e != nil {
			return nil, e
		}
		for _, st := range states {
			if st.Session == strings.ToLower(a.SessionID) {
				row["owner"] = s.owner(st)
			}
		}
		if s != nil && (row["owner"] == ownerRunning || row["owner"] == ownerUnattached) {
			return nil, errSessionBusy
		}
	}
	return out, nil
}
