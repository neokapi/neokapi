package admission

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// touch is one concept or relation a terms change touches. mayCreate
// reports one the change may bring into being, which then lands in the
// project whose log holds the change. Any other must be held somewhere
// unless a removal repeats one that already took effect.
type touch struct {
	concept   string
	relation  string
	mayCreate bool
	removal   bool
}

// touchedBy enumerates every concept and relation a terms change touches,
// for each field of projector.TermsChange that names one. A terms write
// lands where each of them lands, so a field left out here would let a write
// reach a project nobody judged it in; TestTouchedBy_CoversEveryChangeField
// fails for a field it does not cover.
func touchedBy(c projector.TermsChange) []touch {
	var out []touch
	put := make([]string, 0, len(c.PutConcepts))
	for _, concept := range c.PutConcepts {
		put = append(put, concept.ID)
		out = append(out, touch{concept: concept.ID, mayCreate: true})
	}
	for _, id := range c.DeleteConcepts {
		out = append(out, touch{concept: id, removal: true})
	}
	for _, r := range c.PutRelations {
		// A put of a held relation can move it off the concepts it joined, so
		// those are touched too. A new relation joins concepts that are held
		// or that the same change puts.
		out = append(out,
			touch{relation: r.ID, mayCreate: true},
			touch{concept: r.SourceID, mayCreate: slices.Contains(put, r.SourceID)},
			touch{concept: r.TargetID, mayCreate: slices.Contains(put, r.TargetID)})
	}
	for _, id := range c.DeleteRelations {
		out = append(out, touch{relation: id, removal: true})
	}
	return out
}

// batchWrites is what the earlier operations of an append put, which no log
// holds yet. A concept or a relation counts as held wherever the operation
// that put it lands. An operation that builds on it therefore needs every
// right that one needed: it never takes effect while the one it builds on
// stands as a suggestion.
type batchWrites struct {
	concepts  map[string][]string
	relations map[string]batchRelation
	// places are the coordinates the append put each concept at.
	places map[string][]map[string]string
}

// batchRelation is a relation the append put: the concepts it joins, and the
// projects its operations land in.
type batchRelation struct{ joins, lands []string }

// record adds an operation's change, which lands in projects.
func (w *batchWrites) record(c projector.TermsChange, projects []string) {
	if w.concepts == nil {
		w.concepts, w.relations = map[string][]string{}, map[string]batchRelation{}
		w.places = map[string][]map[string]string{}
	}
	for _, concept := range c.PutConcepts {
		w.concepts[concept.ID] = append(w.concepts[concept.ID], projects...)
		w.places[concept.ID] = append(w.places[concept.ID], concept.Coordinates())
	}
	for _, r := range c.PutRelations {
		had := w.relations[r.ID]
		w.relations[r.ID] = batchRelation{
			joins: append(had.joins, r.SourceID, r.TargetID),
			lands: append(had.lands, projects...),
		}
	}
	for _, id := range c.DeleteConcepts {
		delete(w.concepts, id)
	}
	for _, id := range c.DeleteRelations {
		delete(w.relations, id)
	}
}

// requireRemoval checks a touch with no live holder. Only a pushed removal
// can repeat one that took effect in this project's readable log.
func (l *logTx) requireRemoval(ctx context.Context, t touch) error {
	if t.removal && len(l.history) != 0 {
		if l.prior == nil {
			prior, err := l.priorTerms(ctx)
			if err != nil {
				return err
			}
			l.prior = prior
		}
		if (t.concept != "" && l.prior.RemovedConcepts[t.concept]) ||
			(t.relation != "" && l.prior.RemovedRelations[t.relation]) {
			return nil
		}
	}
	if t.relation != "" {
		return fmt.Errorf("relation %s is held by no project, so where its removal lands cannot be read", t.relation)
	}
	return fmt.Errorf("concept %s is held by no project, so where the write lands cannot be read", t.concept)
}

// priorTerms folds only the terms writes and resets the server admitted.
// A suggestion can count towards reach but cannot prove a removal.
func (l *logTx) priorTerms(ctx context.Context) (*projector.TermsFold, error) {
	judged, err := ReadJudged(ctx, l.tx, l.project.ID)
	if err != nil {
		return nil, err
	}
	var verdicts []workspace.Op
	for _, e := range l.history {
		if e.Op.Kind == workspace.OpGateVerdict && SystemWrite(e) {
			verdicts = append(verdicts, e.Op)
		}
	}
	demoted := workspace.Demoted(verdicts)
	log := unjudgedLog{blobs: l.tx, project: l.project.ID}
	for _, e := range l.history {
		if demoted[e.Op.ID] || (e.PushedBy.Server && !SystemWrite(e)) {
			continue
		}
		switch e.Op.Kind {
		case projector.KindTerms, workspace.OpContextReset:
			if !judged[e.Op.ID] {
				continue
			}
		case workspace.OpForgetProject:
		default:
			continue
		}
		log.entries = append(log.entries, e)
	}
	return projector.FoldTerms(ctx, log, l.project.Key, time.Time{}, nil)
}
