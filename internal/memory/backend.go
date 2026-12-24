package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Row is one JSON object returned to MCP clients and the dashboard. Both
// backends produce identical keys for the same entity.
type Row = map[string]any

// Info identifies an edition and the optional behaviour its backend provides.
type Info struct {
	Product      string          `json:"product"`
	Edition      string          `json:"edition"`
	Version      string          `json:"version"`
	Database     string          `json:"database"`
	Capabilities map[string]bool `json:"capabilities"`
}

type SearchQuery struct {
	Text, TaskID, Agent, EvidenceID, ExactID, CurrentRevision string
	After, Before                                             *time.Time
	Limit, Offset                                             int
	Tag                                                       string
	// Hide lists sessions whose working notes are left out.
	Hide []string
}

// Titles of the records that checkpoint_session and finish_session write: by
// an agent, and by its client's lifecycle hooks.
const (
	CheckpointTitle = "Session checkpoint"
	LifecycleTitle  = "Client lifecycle"
)

// ExploreQuery selects one paginated dashboard view of a project's records.
type ExploreQuery struct {
	View          string // sessions, records, evidence, events, task, imports
	TaskID, Kind  string
	Limit, Offset int
}

// Reader holds the reads whose answer depends on which agents are running.
type Reader interface {
	// SessionStates describes the runtime owners of a project's unfinished,
	// bound sessions, most recently seen first: all that are running, and
	// others up to 50 in total.
	SessionStates(ctx context.Context, project string) ([]SessionState, error)
	// Session returns one session and its latest checkpoint, or nil rows.
	Session(ctx context.Context, project, session string) (row, checkpoint Row, err error)
	// Context returns the sections named in ContextSections. Checkpoints and
	// notes written in the hide sessions are left out.
	Context(ctx context.Context, project string, hide []string) (map[string][]Row, error)
	// Activity leaves out the working notes of the sessions in hide.
	Activity(ctx context.Context, project, task string, hide []string, limit, offset int) ([]Row, error)
	Search(ctx context.Context, project string, q SearchQuery) ([]Row, error)
	// Edges returns the relations and supersessions that touch ids, without
	// those that start in a working note of a session in hide.
	Edges(ctx context.Context, project string, ids, hide []string) ([]Edge, error)
	// Titles describes records and evidence by ID.
	Titles(ctx context.Context, project string, ids []string) ([]Row, error)
}

// Backend persists the shared domain. Implementations must keep every query
// bounded and project-scoped; authorization happens before any call.
type Backend interface {
	Info() Info
	Ping(ctx context.Context) error
	Register(ctx context.Context, p Principal) error
	ListProjects(ctx context.Context, all bool, ids []string, limit, offset int) ([]Row, error)
	CreateProject(ctx context.Context, name, repository string) (Row, error)
	// ResolveProject finds the project whose repository or alias is identity
	// (already canonical); it returns nil when none matches.
	ResolveProject(ctx context.Context, identity string) (Row, error)
	Tasks(ctx context.Context, project, task, state string, limit, offset int) ([]Row, error)
	LatestHandoff(ctx context.Context, project string) ([]Row, error)
	// Snapshot runs f on the memory as it is at one moment. Who is running and
	// what they wrote must be read together: a session that starts between two
	// separate reads would not be recognized as someone else's.
	Snapshot(ctx context.Context, f func(Reader) error) error
	Overview(ctx context.Context, all bool, ids []string) ([]Row, error)
	Explore(ctx context.Context, project string, q ExploreQuery) ([]Row, error)
	Begin(ctx context.Context) (Tx, error)
}

// StatusReporter is implemented by backends that can describe their storage.
type StatusReporter interface {
	Status(ctx context.Context) (Row, error)
}

var ContextSections = []string{"project", "pinned", "tasks", "sessions", "checkpoints", "handoff", "decisions_and_issues", "ideas_and_notes", "evidence"}

// Requirement is the evidence a task state demands: passing evidence of one
// of Kinds, bound to the same task and full revision, owner-attested if set.
type Requirement struct {
	Kinds    []string
	Attested bool
}

type RecordInput struct {
	Project, Task, Session, Kind, Title, Body, Revision, Principal, Agent, Evidence, Supersedes string
}

// CheckpointInput is the structured part of a checkpoint or handoff record.
type CheckpointInput struct {
	Project, Session, Record, Kind, NextAction string
	Blockers, Tasks, Evidence                  []string
}
type RelationInput struct {
	Project, Relation, FromRecord, FromEvidence, To, Principal, Agent string
}
type EvidenceInput struct {
	Project, Task, SourceKind, Locator, Revision, Digest, Outcome, Summary, ReportedBy string
}
type EventInput struct {
	Project, Task, Session, Kind, Body, Principal, Agent, Revision string
	Details                                                        []byte
}

// InstanceInput identifies the running agent behind a scoped write. ID is
// empty for lifecycle hooks; NativeKey and Process when they are not known.
type InstanceInput struct {
	ID, NativeKey, Process, Principal, Client, Project, Checkout string
}

// Tx is one mutation transaction. Methods returning a Row return ErrConflict
// when the guarded row did not match (stale revision, foreign claim, closed
// session). Empty optional identifiers are stored as NULL.
type Tx interface {
	Commit(ctx context.Context) error
	Rollback(ctx context.Context) error
	// LockOperation serializes concurrent uses of one operation ID until commit.
	LockOperation(ctx context.Context, project, principal, operation string) error
	Operation(ctx context.Context, project, principal, operation string) (hash string, response []byte, found bool, err error)
	ReserveEvent(ctx context.Context, project string) (bool, error)
	SessionOpen(ctx context.Context, project, session, principal string) (bool, error)
	// TouchInstance records a sign of life of an MCP server process.
	TouchInstance(ctx context.Context, i InstanceInput) error
	SessionBinding(ctx context.Context, project, session string) (Binding, bool, error)
	// BindSession makes i the runtime owner of the session, or records a sign
	// of life when it already is. Scope decides beforehand whether it may.
	BindSession(ctx context.Context, project, session string, i InstanceInput, takeover bool) error
	// NativeElsewhere reports whether the client session native has an open
	// session in a project other than project.
	NativeElsewhere(ctx context.Context, project, principal, native string) (bool, error)
	// ClaimHolder returns the running holder of an unexpired claim, if known.
	ClaimHolder(ctx context.Context, project, task string) (ClaimHolder, bool, error)
	// SetClaimHolder replaces the holder; an empty instance removes it.
	SetClaimHolder(ctx context.Context, project, task, instance, session string) error
	EnsureAgent(ctx context.Context, agent string) error
	InsertTask(ctx context.Context, project, title, revision string) (Row, error)
	InsertDependency(ctx context.Context, project, task, dependsOn string) error
	InsertSession(ctx context.Context, project, agent, principal, branch, revision string) (Row, error)
	AdvanceSession(ctx context.Context, project, session string, expected int, revision, branch string, finish bool) (Row, error)
	ReleaseTask(ctx context.Context, project, task string, expected int, principal string) (Row, error)
	EvidenceSatisfies(ctx context.Context, project, task, revision string, r Requirement) (bool, error)
	DependenciesOpen(ctx context.Context, project, task string) (bool, error)
	UpdateTask(ctx context.Context, project, task string, expected int, state, revision string, claim bool, principal string) (Row, error)
	RecordIs(ctx context.Context, project, id, kind string) (bool, error)
	// FindRecord returns the newest record with exactly this kind, title and
	// body in the project, used to suppress duplicate notes and ideas.
	FindRecord(ctx context.Context, project, kind, title, body string) (Row, bool, error)
	InsertRecord(ctx context.Context, r RecordInput) (Row, error)
	// InsertCheckpoint adds the structured part and returns the sequence number.
	InsertCheckpoint(ctx context.Context, c CheckpointInput) (int64, error)
	InsertTags(ctx context.Context, project, record string, tags []string) error
	// InsertRelation returns the existing relation if it is already recorded.
	InsertRelation(ctx context.Context, r RelationInput) (Row, error)
	// Has reports whether the project has that row in records, evidence or tasks.
	Has(ctx context.Context, table, project, id string) (bool, error)
	Leases(ctx context.Context, project string) ([]Lease, error)
	SaveLease(ctx context.Context, project string, l Lease, expires time.Time) (string, error)
	DropLease(ctx context.Context, project, resource string) error
	DropLeasesOf(ctx context.Context, project, session string) error
	// NextFence returns a generation larger than any the project has seen.
	NextFence(ctx context.Context, project string) (int64, error)
	InsertEvidence(ctx context.Context, e EvidenceInput) (Row, error)
	InsertAttestation(ctx context.Context, project, evidence, principal, statement string) (Row, error)
	InsertEvent(ctx context.Context, e EventInput) error
	InsertOperation(ctx context.Context, project, operation, principal, hash string, response []byte) error
}

// DatabaseError is how a backend reports a driver failure without exposing
// SQL, schema names or server messages to clients.
type DatabaseError struct {
	State     string
	Code      int
	Retryable bool
	Err       error
}

func (e *DatabaseError) Error() string    { return fmt.Sprintf("database error %s: %v", e.State, e.Err) }
func (e *DatabaseError) Unwrap() error    { return e.Err }
func (e *DatabaseError) SQLState() string { return e.State }

func SafeError(err error) string {
	if errors.Is(err, ErrConflict) || errors.Is(err, ErrForbidden) {
		return err.Error()
	}
	var se *ScopeError
	if errors.As(err, &se) {
		return se.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "operation timed out; retry with the same operation_id"
	}
	var de *DatabaseError
	if errors.As(err, &de) {
		if de.Retryable {
			return "transient database conflict; retry with the same operation_id"
		}
		// Codes only: server messages can quote SQL text or stored values.
		return fmt.Sprintf("database rejected operation: constraint or availability failure (SQLSTATE %s, code %d)", de.State, de.Code)
	}
	var pe interface{ SQLState() string }
	if errors.As(err, &pe) {
		return "database rejected operation: constraint or availability failure"
	}
	msg := err.Error()
	if strings.Contains(msg, "connect") || strings.Contains(msg, "postgres") || strings.Contains(msg, "mysql") {
		return "database unavailable"
	}
	return msg
}
