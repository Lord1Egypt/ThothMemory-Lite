package capture

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"
)

// entry is one write that could not be delivered. It keeps its operation ID,
// so replaying it can only return the original result, never a second record.
type entry struct {
	Tool    string         `json:"tool"`
	Args    map[string]any `json:"args"`
	Created time.Time      `json:"created"`
	// Who wrote it: the client, its session and checkout. A write is replayed
	// only with the same client's credential, as the same client session.
	Agent    string `json:"agent,omitempty"`
	Key      string `json:"client_session,omitempty"`
	Checkout string `json:"checkout,omitempty"`
}

// client is the client that queued the write; entries of 0.1.0-dev name it
// only in their arguments.
func (en entry) client() string {
	if en.Agent != "" {
		return en.Agent
	}
	agent, _ := en.Args["agent"].(string)
	return agent
}

type rejected struct {
	entry
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// queue is a small, bounded, owner-only JSON-lines file. It exists only for
// writes that failed because the memory was unreachable.
type queue struct{ d Dir }

func (q queue) file() string    { return q.d.path("pending.jsonl") }
func (q queue) rejects() string { return q.d.path("rejected.jsonl") }
func (q queue) lockDir() string { return q.d.path("pending.lock") }

// withLock serializes hook processes. A lock older than 30 s belongs to a
// process that died and is taken over.
func (q queue) withLock(fn func() error) error {
	deadline := time.Now().Add(5 * time.Second)
	for {
		e := os.Mkdir(q.lockDir(), 0700)
		if e == nil {
			defer os.Remove(q.lockDir())
			return fn()
		}
		if !os.IsExist(e) {
			return e
		}
		if st, se := os.Stat(q.lockDir()); se == nil && time.Since(st.ModTime()) > 30*time.Second {
			_ = os.Remove(q.lockDir())
			continue
		}
		if time.Now().After(deadline) {
			return errors.New("pending queue is locked by another process")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (q queue) read() ([]entry, error) {
	b, e := os.ReadFile(q.file())
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	var out []entry
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var en entry
		if json.Unmarshal(sc.Bytes(), &en) == nil && en.Tool != "" {
			out = append(out, en)
		}
	}
	return out, sc.Err()
}

func (q queue) store(list []entry) error {
	if len(list) == 0 {
		if e := os.Remove(q.file()); e != nil && !os.IsNotExist(e) {
			return e
		}
		return nil
	}
	var buf bytes.Buffer
	for _, en := range list {
		b, _ := json.Marshal(en)
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return writeAtomic(q.file(), buf.Bytes())
}

func (q queue) push(en entry) error {
	return q.withLock(func() error {
		list, e := q.read()
		if e != nil {
			return e
		}
		b, _ := json.Marshal(en)
		size := len(b) + 1
		for _, x := range list {
			xb, _ := json.Marshal(x)
			size += len(xb) + 1
		}
		if len(list) >= maxQueue || size > maxQueueBytes {
			return errors.New("pending queue is full; run the pending command after memory is reachable")
		}
		return q.store(append(list, en))
	})
}

// drain replays one client's queued writes in order; other clients' writes
// wait for their own credential. It stops at the first transient failure
// (memory still unreachable). A write the memory refuses is moved to
// rejected.jsonl with the reason, never silently dropped or retried forever.
func (q queue) drain(ctx context.Context, c Caller, agent string) (sent, left int, err error) {
	err = q.withLock(func() error {
		list, e := q.read()
		if e != nil || len(list) == 0 {
			return e
		}
		keep := []entry{}
		var failed error
		stopped := false
		for _, en := range list {
			if stopped || en.client() != agent {
				keep = append(keep, en)
				continue
			}
			_, ce := c.As(en.Key, "", en.Checkout).Call(ctx, en.Tool, en.Args)
			if ce == nil {
				sent++
				continue
			}
			if Transient(ce) {
				stopped = true
				keep = append(keep, en)
				continue
			}
			if e = q.reject(en, ce); e != nil {
				stopped, failed = true, e
				keep = append(keep, en)
			}
		}
		for _, en := range keep {
			if en.client() == agent {
				left++
			}
		}
		if len(keep) == len(list) {
			return failed
		}
		return errors.Join(failed, q.store(keep))
	})
	return
}

func (q queue) reject(en entry, reason error) error {
	f, e := os.OpenFile(q.rejects(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	b, _ := json.Marshal(rejected{en, reason.Error(), time.Now().UTC()})
	_, e = f.Write(append(b, '\n'))
	return errors.Join(e, f.Close())
}

// Pending reports queue size and rejected writes for the owner.
func Pending(d Dir) (pending, rejectedCount int) {
	q := queue{d}
	list, _ := q.read()
	if b, e := os.ReadFile(q.rejects()); e == nil {
		rejectedCount = bytes.Count(b, []byte("\n"))
	}
	return len(list), rejectedCount
}

// QueuedClients lists the clients with queued writes, in queue order.
func QueuedClients(d Dir) []string {
	list, _ := queue{d}.read()
	seen := map[string]bool{}
	var out []string
	for _, en := range list {
		if c := en.client(); !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// Drain replays one client's queued writes now, for the owner's retry command.
func Drain(ctx context.Context, c Caller, d Dir, agent string) (sent, left int, err error) {
	return queue{d}.drain(ctx, c, agent)
}
