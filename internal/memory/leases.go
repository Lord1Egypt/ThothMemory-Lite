package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Resource leases are cooperative: a session says which file, directory or
// named resource it is working on, and another session that asks for the same
// is refused. Nothing outside this memory is locked.

const (
	LeaseMinutes    = 30
	MaxLeaseMinutes = 240
	maxLeases       = 50 // per session
)

var ResourceKinds = []string{"file", "directory", "logical"}

// Lease is one row of resource_leases with the state of its session.
type Lease struct {
	// Resource is the canonical name conflicts are judged by, Label what
	// agents are shown.
	Resource, Kind, Label, Session, Agent string
	Generation                            int64
	Expires                               string
	// Held means the lease has not expired and its session is still open and,
	// as far as is known, running.
	Held bool
}

// resource returns the canonical name and the label of what a asks for. Paths
// are made absolute, so the same file in two worktrees is two resources.
func (s *Scope) resource(a Input) (name, label string, e error) {
	r := strings.TrimSpace(a.Resource)
	if r == "" || len(r) > 4000 || strings.ContainsAny(r, "\x00\n\r") {
		return "", "", errors.New("resource required: a path or a name, on one line")
	}
	if a.ResourceKind == "logical" {
		return "logical:" + strings.ToLower(r), r, nil
	}
	checkout := ""
	if s != nil {
		checkout = s.Checkout
	}
	path := filepath.FromSlash(r)
	if !filepath.IsAbs(path) {
		if checkout == "" {
			return "", "", errors.New("this client does not say which checkout it works in, so a file or directory needs its absolute path")
		}
		path = filepath.Join(checkout, path)
		if !within(path, checkout) {
			return "", "", errors.New("a relative path must stay inside your checkout; use an absolute path for anything else")
		}
	}
	path = realPath(filepath.Clean(path))
	label = path
	if checkout != "" {
		if root := realPath(checkout); within(path, root) {
			label, _ = filepath.Rel(root, path)
		}
	}
	name = filepath.ToSlash(path)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		name = strings.ToLower(name) // their file systems usually ignore case
	}
	return name, filepath.ToSlash(label), nil
}

func within(path, root string) bool {
	rel, e := filepath.Rel(root, path)
	return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// realPath resolves the symbolic links in the part of path that exists.
func realPath(path string) string {
	rest := ""
	for dir := path; ; {
		if real, e := filepath.EvalSymlinks(dir); e == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

func overlaps(l Lease, name, kind string) bool {
	under := func(p, dir string) bool { return strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/") }
	return l.Resource == name ||
		(l.Kind == "directory" && kind != "logical" && under(name, l.Resource)) ||
		(kind == "directory" && l.Kind != "logical" && under(l.Resource, name))
}

func leaseError(format string, args ...any) error { return scopeError(fmt.Sprintf(format, args...)) }

func acquireLease(ctx context.Context, tx Tx, s *Scope, a Input, now time.Time) (Row, error) {
	if a.ResourceKind == "" {
		a.ResourceKind = "file"
	}
	if a.SessionID == "" || !contains(ResourceKinds, a.ResourceKind) || a.Minutes < 0 || a.Minutes > MaxLeaseMinutes {
		return nil, fmt.Errorf("session_id, a resource_kind of file, directory or logical, and at most %d minutes required", MaxLeaseMinutes)
	}
	if a.Minutes == 0 {
		a.Minutes = LeaseMinutes
	}
	name, label, e := s.resource(a)
	if e != nil {
		return nil, e
	}
	leases, e := tx.Leases(ctx, a.ProjectID)
	if e != nil {
		return nil, e
	}
	l := Lease{Resource: name, Kind: a.ResourceKind, Label: label, Session: a.SessionID}
	mine := 0
	for _, x := range leases {
		switch {
		case !x.Held:
			// Its holder is gone. Dropping it here keeps the table small.
			if e = tx.DropLease(ctx, a.ProjectID, x.Resource); e != nil {
				return nil, e
			}
		case x.Session == a.SessionID:
			mine++
			if x.Resource == name && x.Kind == a.ResourceKind {
				l.Generation = x.Generation
			}
		case overlaps(x, name, a.ResourceKind):
			return nil, leaseError("%s %q is leased by another running agent (%s) until %s. Work on something else or wait; do not edit it", x.Kind, x.Label, x.Agent, x.Expires)
		}
	}
	renewed := l.Generation != 0
	if a.Generation != 0 && a.Generation != l.Generation {
		return nil, leaseError("your lease with generation %d has ended, and another agent may have worked on %q since. Look at its current state, then acquire it again without a generation", a.Generation, label)
	}
	if !renewed {
		if mine >= maxLeases {
			return nil, fmt.Errorf("a session holds at most %d leases; lease a directory or release some", maxLeases)
		}
		if l.Generation, e = tx.NextFence(ctx, a.ProjectID); e != nil {
			return nil, e
		}
	}
	if l.Expires, e = tx.SaveLease(ctx, a.ProjectID, l, now.Add(time.Duration(a.Minutes)*time.Minute)); e != nil {
		return nil, e
	}
	return Row{"resource": label, "resource_kind": l.Kind, "generation": l.Generation, "session_id": l.Session, "expires_at": l.Expires, "renewed": renewed}, nil
}

func releaseLease(ctx context.Context, tx Tx, a Input) (Row, error) {
	if a.SessionID == "" || a.Generation < 1 {
		return nil, errors.New("session_id and the generation of the lease required")
	}
	l, e := ownLease(ctx, tx, a.ProjectID, a.SessionID, a.Generation)
	if e != nil {
		return nil, e
	}
	return Row{"resource": l.Label, "generation": l.Generation, "released": true}, tx.DropLease(ctx, a.ProjectID, l.Resource)
}

func ownLease(ctx context.Context, tx Tx, project, session string, generation int64) (Lease, error) {
	leases, e := tx.Leases(ctx, project)
	if e != nil {
		return Lease{}, e
	}
	for _, l := range leases {
		if l.Generation == generation && l.Session == session && l.Held {
			return l, nil
		}
	}
	return Lease{}, leaseError("you do not hold a lease with generation %d: it expired, was released, or never was yours. If you changed the resource meanwhile, check that no other agent did", generation)
}

// replayedLease: the stored answer says "yours", which may have ended.
func replayedLease(ctx context.Context, tx Tx, a Input, cached []byte) error {
	var row struct {
		Generation int64 `json:"generation"`
	}
	if e := json.Unmarshal(cached, &row); e != nil {
		return e
	}
	_, e := ownLease(ctx, tx, a.ProjectID, a.SessionID, row.Generation)
	return e
}
