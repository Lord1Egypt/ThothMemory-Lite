package lite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Lord1Egypt/ThothMemory-Lite/internal/memory"
	"github.com/Lord1Egypt/ThothMemory-Lite/internal/sqlite"
	"github.com/Lord1Egypt/ThothMemory-Lite/internal/sqlstore"
)

// Metrics are off until the owner creates this file with `metrics on`. They
// never leave the database, and hold no text, queries or agent names.
func (h Home) metricsFile() string { return filepath.Join(h.Secrets(), "metrics-on") }

func (h Home) MetricsOn() bool { _, e := os.Stat(h.metricsFile()); return e == nil }

func (h Home) SetMetrics(on bool) error {
	if on {
		return os.WriteFile(h.metricsFile(), nil, 0600)
	}
	if e := os.Remove(h.metricsFile()); e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	return nil
}

// metrics adds up the calls of one server between two heartbeats, so that
// counting costs no database write per call.
type metrics struct {
	mu   sync.Mutex
	rows map[[2]string]*sqlstore.Metric
}

func (m *metrics) called(tool, project string, answer any, size int, took time.Duration, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !memory.UUID(project) {
		project = ""
	}
	key := [2]string{project, tool}
	r := m.rows[key]
	if r == nil {
		if len(m.rows) >= 1000 {
			return // project IDs come from callers; keep the map small
		}
		r = &sqlstore.Metric{Project: project, Tool: tool}
		m.rows[key] = r
	}
	r.Calls++
	r.Microseconds += took.Microseconds()
	for i, ms := range []time.Duration{1, 5, 20, 100, 500} {
		if took <= ms*time.Millisecond {
			r.Within[i]++
		}
	}
	var db *memory.DatabaseError
	switch {
	case err == nil:
	case errors.As(err, &db) || errors.Is(err, context.DeadlineExceeded):
		r.Failed++
	default:
		r.Refused++
	}
	r.Bytes += int64(size)
	switch v := answer.(type) {
	case []memory.Row:
		r.Results += int64(len(v))
	case map[string]any:
		if n, ok := v["omitted_bytes"].(int); ok {
			r.Omitted += int64(n)
		}
		r.Results++
	case nil:
	default:
		r.Results++
	}
}

func (m *metrics) flush(ctx context.Context, s *sqlite.Store) error {
	m.mu.Lock()
	list := make([]sqlstore.Metric, 0, len(m.rows))
	for _, r := range m.rows {
		list = append(list, *r)
	}
	m.rows = map[[2]string]*sqlstore.Metric{}
	m.mu.Unlock()
	if len(list) == 0 {
		return nil
	}
	return s.AddMetrics(ctx, list)
}
