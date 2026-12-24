package memory

import (
	"context"
	"errors"
)

// Relations are typed links between records (or from evidence to a record).
// They say what whoever recorded them believed, and are never verification.
var RelationKinds = []string{"supports", "contradicts", "depends_on", "resolves", "validates"}

// Tags are a fixed vocabulary, so that agents of different vendors sort their
// records the same way. "critical" moves a decision or issue up in briefings;
// it is the author's opinion.
var Tags = []string{"critical", "security", "performance", "architecture", "testing", "release", "build", "data", "api", "ux", "operations"}

const (
	maxTags = 5
	// MaxPins bounds what the owner can put in front of every briefing.
	MaxPins = 10
	// Bounds of the walk from one record along its relations.
	relatedDepth = 3
	relatedNodes = 50
)

// Edge is one relation as seen from a record. From can be evidence.
type Edge struct{ Relation, From, To string }

func linkRecords(ctx context.Context, tx Tx, p Principal, a Input) (Row, error) {
	if !contains(RelationKinds, a.Relation) || a.FromID == "" || a.ToID == "" {
		return nil, errors.New("relation, from_id and to_id required")
	}
	if a.FromID == a.ToID {
		return nil, errors.New("a record cannot be related to itself")
	}
	r := RelationInput{Project: a.ProjectID, Relation: a.Relation, To: a.ToID, Principal: p.ID, Agent: a.Agent}
	record, e := tx.Has(ctx, "records", a.ProjectID, a.FromID)
	if e != nil {
		return nil, e
	}
	evidence := false
	if record {
		r.FromRecord = a.FromID
	} else if evidence, e = tx.Has(ctx, "evidence", a.ProjectID, a.FromID); e != nil {
		return nil, e
	} else if r.FromEvidence = a.FromID; !evidence {
		return nil, errors.New("from_id is not a record or evidence of this project")
	}
	if ok, e := tx.Has(ctx, "records", a.ProjectID, a.ToID); e != nil {
		return nil, e
	} else if !ok {
		return nil, errors.New("to_id is not a record of this project; tasks have their own dependencies")
	}
	if evidence && (a.Relation == "depends_on" || a.Relation == "resolves") {
		return nil, errors.New("evidence supports, contradicts or validates a record; link the record that resolves or depends on it")
	}
	if a.Relation == "resolves" {
		if ok, e := tx.RecordIs(ctx, a.ProjectID, a.ToID, "issue"); e != nil {
			return nil, e
		} else if !ok {
			return nil, errors.New("only an issue can be resolved; use supersedes to replace another record")
		}
	}
	return tx.InsertRelation(ctx, r)
}

// related walks from one record along its relations and supersessions, breadth
// first, visiting every record once and at most relatedNodes of them.
func related(ctx context.Context, b Backend, project, id string, hide []string) ([]Row, error) {
	seen := map[string]bool{id: true}
	level := []string{id}
	out := []Row{}
	for depth := 1; depth <= relatedDepth && len(level) > 0 && len(out) < relatedNodes; depth++ {
		edges, e := b.Edges(ctx, project, level, hide)
		if e != nil {
			return nil, e
		}
		at := map[string]bool{}
		for _, x := range level {
			at[x] = true
		}
		level = nil
		step := map[string]Row{}
		for _, x := range edges {
			for _, d := range []struct{ here, there, direction string }{{x.From, x.To, "outgoing"}, {x.To, x.From, "incoming"}} {
				if at[d.here] && !seen[d.there] && len(out) < relatedNodes {
					seen[d.there] = true
					row := Row{"id": d.there, "relation": x.Relation, "direction": d.direction, "via": d.here, "depth": depth}
					step[d.there] = row
					out = append(out, row)
					level = append(level, d.there)
				}
			}
		}
		if len(level) == 0 {
			break
		}
		titles, e := b.Titles(ctx, project, level)
		if e != nil {
			return nil, e
		}
		for _, t := range titles {
			for k, v := range t {
				step[t["id"].(string)][k] = v
			}
		}
	}
	return out, nil
}
