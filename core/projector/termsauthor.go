package projector

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// OriginPull is the origin of a write that copied what a venue held into the
// project: its terms, or a translation a pull wrote to its file. The log keeps
// such a write as received, and no push carries it (workspace.Op.Received).
const OriginPull = "pull"

// ArrivedTerms is what others last wrote to a project's terms, as its log
// holds it. A writer that sends this checkout's own edits compares against
// it, so a teammate's write is not sent as this person's.
type ArrivedTerms struct {
	// Concepts holds each concept as the last write from elsewhere put it,
	// nil where that write removed it.
	Concepts map[string]*termtypes.Concept
	// Relations is the same for relations.
	Relations map[string]*termtypes.ConceptRelation
}

// TermsArrived returns the terms writes from elsewhere that the log received
// after the local position after. pulled names the operations a pull read
// (workspace.Workspace.PulledOps), and a write whose origin is OriginPull
// counts as one of them once the log is past the position copied: up to there
// such a write copied the state the caller compares with, together with what
// this checkout had not sent (TermsUnsent). A write a venue's verdict demoted
// is left out, as a fold leaves it out.
func TermsArrived(ctx context.Context, log LogReader, key workspace.ProjectKey, after, copied int64, pulled map[string]bool) (*ArrivedTerms, error) {
	out := &ArrivedTerms{
		Concepts:  map[string]*termtypes.Concept{},
		Relations: map[string]*termtypes.ConceptRelation{},
	}
	err := eachTermsWrite(ctx, log, key, func(op workspace.Op, origin Origin, steps []step) {
		if op.Seq <= after || (!pulled[op.ID] && (origin.By != OriginPull || op.Seq <= copied)) {
			return
		}
		for _, s := range steps {
			for i := range s.PutConcepts {
				out.Concepts[s.PutConcepts[i].ID] = &s.PutConcepts[i]
			}
			for _, id := range s.DeleteConcepts {
				out.Concepts[id] = nil
			}
			for i := range s.PutRelations {
				out.Relations[s.PutRelations[i].ID] = &s.PutRelations[i]
			}
			for _, id := range s.DeleteRelations {
				out.Relations[id] = nil
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// TermsConflict is one concept that this checkout and someone else both
// changed, neither having seen the other's write. The later write stands.
type TermsConflict struct {
	ConceptID string
	// Mine reports that this checkout's write is the later one.
	Mine bool
}

// TermsConflicts returns the concepts for which the log received another
// person's write after the local position after while this checkout held a
// write of its own that no remote had. pulled is as for TermsArrived, and
// known names the operations a remote holds (workspace.Workspace.RemoteOps).
func TermsConflicts(ctx context.Context, log LogReader, key workspace.ProjectKey, after int64, pulled, known map[string]bool) ([]TermsConflict, error) {
	// The place in log order of the last write of each concept, by side.
	mine, theirs := map[string]int{}, map[string]int{}
	at := 0
	err := eachTermsWrite(ctx, log, key, func(op workspace.Op, origin Origin, steps []step) {
		at++
		var side map[string]int
		switch {
		case pulled[op.ID] && op.Seq > after:
			side = theirs
		case !pulled[op.ID] && !known[op.ID] && origin.By != OriginPull:
			side = mine
		default:
			return
		}
		for _, s := range steps {
			for _, c := range s.PutConcepts {
				side[c.ID] = at
			}
			for _, id := range s.DeleteConcepts {
				side[id] = at
			}
		}
	})
	if err != nil {
		return nil, err
	}
	var out []TermsConflict
	for _, id := range slices.Sorted(maps.Keys(theirs)) {
		if own, ok := mine[id]; ok {
			out = append(out, TermsConflict{ConceptID: id, Mine: own > theirs[id]})
		}
	}
	return out, nil
}

// eachTermsWrite calls fn with each terms write a rebuild of the project
// replays, in log order.
func eachTermsWrite(ctx context.Context, log LogReader, key workspace.ProjectKey, fn func(workspace.Op, Origin, []step)) error {
	ops, err := projectOps(ctx, log, key, KindTerms, time.Time{})
	if err != nil {
		return err
	}
	return decodeEach(ctx, log, ops, fn)
}

func decodeEach(ctx context.Context, log LogReader, ops []workspace.Op, fn func(workspace.Op, Origin, []step)) error {
	for _, op := range ops {
		steps, origin, err := decodeSteps(ctx, log, op)
		if err != nil {
			return err
		}
		fn(op, origin, steps)
	}
	return nil
}
