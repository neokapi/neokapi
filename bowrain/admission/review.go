package admission

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A governed change to the workspace's terms takes effect only once someone
// reviews it as a change-set. A person who may manage terms may propose one.
// So a pushed operation that makes a governed change stands as a suggestion,
// whatever its author may do, and the server records the ordinary part of it
// beside it.
//
// What an operation changes is read from the fold, with the operation and
// without it. A put, a removal, a reset and an operation from an old segment
// are therefore judged by the same rule. knowledge.DiffConcept classifies the
// difference, as a change-set's ops are classified.

// ReviewWhy says why a governed operation waits.
const ReviewWhy = "it changes a governed term, which takes effect once a change-set with it is approved and merged"

// DependsWhy says why an operation that builds on a waiting one waits.
const DependsWhy = "it joins a concept that waits for review"

// review judges the pushed operations of one append against what is in force.
type review struct {
	view *termsView
	// applied are the operations of the append that take effect, in order,
	// and waiting those this gate holds.
	applied []workspace.Op
	waiting []waitingOp
	// decisions are the waiting operations on the ledger's and the widened
	// term rules. bearers holds, for each, the operation that states its rule.
	decisions []workspace.Op
	bearers   map[string]workspace.Op
	// touched is what the waiting operations name.
	touched footprint
	// rules are the term rules in force beside the concepts, read once.
	rules *rulesInForce
}

// waitingOp is an operation that waits, and the form it is judged in.
type waitingOp struct {
	workspace.Op
	as workspace.Op
}

// reviewed implements contextop.AdmitProject.Reviewed. It is asked only of an
// operation its author may otherwise make, so a tool's and a suggester's
// operations never reach it.
func (l *logTx) reviewed(ctx context.Context, op workspace.Op, byID map[string]workspace.Op) (string, error) {
	if !l.batch.Pushed || l.kind != principal.Person {
		return "", nil
	}
	why, err := l.review.why(ctx, op, byID, l.held[op.ID])
	if err != nil {
		return "", fmt.Errorf("admission: read what operation %s changes: %w", workspace.ShortOpID(op.ID), err)
	}
	if why == "" {
		l.review.applied = append(l.review.applied, op)
	}
	return why, nil
}

// why says why an operation waits, "" for one that takes effect. One the log
// holds as a suggestion already (again) is judged as if it were the newest:
// the ordinary part recorded for it sorts after it, and would hide what it
// still asks for.
func (r *review) why(ctx context.Context, op workspace.Op, byID map[string]workspace.Op, again bool) (string, error) {
	ruled, err := r.ruled(ctx, op, byID)
	if err != nil {
		return "", err
	}
	if op.Kind != projector.KindTerms && op.Kind != workspace.OpContextReset {
		if ruled != "" {
			r.decisions = append(r.decisions, op)
		}
		return ruled, nil
	}
	want, err := r.footprint(ctx, op)
	if err != nil {
		return "", err
	}
	as := op
	if again && op.Kind == projector.KindTerms {
		as.ID = newestID(op.ID)
	}
	why, err := r.judge(ctx, as, want)
	if err != nil {
		return "", err
	}
	why = cmp.Or(why, ruled)
	if why != "" {
		r.waiting = append(r.waiting, waitingOp{Op: op, as: as})
		r.touched.concepts = append(r.touched.concepts, want.concepts...)
		r.touched.relations = append(r.touched.relations, want.relations...)
	}
	return why, nil
}

// judge compares what was in force before the append with what op leaves in
// force, so a concept one operation creates and a later one removes is no
// governed change.
func (r *review) judge(ctx context.Context, op workspace.Op, want footprint) (string, error) {
	before, err := r.view.at(ctx, want, nil)
	if err != nil {
		return "", err
	}
	after, err := r.view.at(ctx, want, append(slices.Clone(r.applied), op))
	if err != nil {
		return "", err
	}
	change, err := diffStates(before, after)
	if err != nil {
		return "", err
	}
	if len(change.governed) > 0 {
		return ReviewWhy, nil
	}
	dangling, err := r.dangling(ctx, op, after)
	if err != nil || !dangling {
		return "", err
	}
	return DependsWhy, nil
}

// dangling reports an operation that puts a relation onto a concept that is
// not in force. Admission found the concept in a log, so it waits there.
func (r *review) dangling(ctx context.Context, op workspace.Op, after termsState) (bool, error) {
	if op.Kind != projector.KindTerms {
		return false, nil
	}
	change, err := projector.TermsChangeOf(ctx, r.view.blobs(r.view.project), op)
	if err != nil {
		return false, err
	}
	for _, rel := range change.PutRelations {
		for _, id := range []string{rel.SourceID, rel.TargetID} {
			if _, ok := after.concepts[id]; !ok && !slices.Contains(change.DeleteConcepts, id) {
				return true, nil
			}
		}
	}
	return false, nil
}

// remainder is the ordinary part of what the waiting operations change, as
// one terms write for each stream. Each sorts directly after the last waiting
// operation, so what the author writes next, or wrote while the push was
// applied, sorts after it. It is recorded under the author, whose operations
// it was read from.
func (r *review) remainder(ctx context.Context, key workspace.ProjectKey, held *Held) ([]workspace.Op, error) {
	if len(r.waiting) == 0 {
		r.fill(held, nil, nil)
		return nil, nil
	}
	waiting := make([]workspace.Op, 0, len(r.waiting))
	sent := make([]workspace.Op, 0, len(r.waiting))
	last, again := "", false
	for _, op := range r.waiting {
		waiting, sent = append(waiting, op.as), append(sent, op.Op)
		last, again = max(last, op.ID), again || op.as.ID != op.ID
	}
	before, err := r.view.at(ctx, r.touched, r.applied)
	if err != nil {
		return nil, err
	}
	after, err := r.view.at(ctx, r.touched, append(slices.Clone(r.applied), waiting...))
	if err != nil {
		return nil, err
	}
	change, err := diffStates(before, after)
	if err != nil {
		return nil, err
	}
	joins, err := r.joins(ctx, before, after)
	if err != nil {
		return nil, err
	}
	texts := map[string]bool{}
	for _, state := range []termsState{before, after} {
		addTexts(texts, slices.Collect(maps.Values(state.concepts))...)
	}
	r.fill(held, append(change.governed, joins...), texts)
	if again {
		// The ordinary part of an operation sent again is what it still
		// changes at its own place in the log: nothing, once it was recorded
		// or somebody wrote over it.
		if after, err = r.view.at(ctx, r.touched, append(slices.Clone(r.applied), sent...)); err != nil {
			return nil, err
		}
		if change, err = diffStates(before, after); err != nil {
			return nil, err
		}
	}
	streams, err := r.streamsOf(ctx)
	if err != nil {
		return nil, err
	}
	byStream := map[string]*projector.TermsChange{}
	on := func(id string) *projector.TermsChange {
		stream := streams[id]
		if byStream[stream] == nil {
			byStream[stream] = &projector.TermsChange{Stream: stream}
		}
		return byStream[stream]
	}
	for _, c := range change.concepts {
		t := on(c.ID)
		t.PutConcepts = append(t.PutConcepts, c)
	}
	for _, rel := range change.relations {
		t := on(rel.ID)
		t.PutRelations = append(t.PutRelations, rel)
	}
	for _, id := range change.removed {
		t := on(id)
		t.DeleteRelations = append(t.DeleteRelations, id)
	}
	var out []workspace.Op
	now := time.Now().UTC()
	for _, stream := range slices.Sorted(maps.Keys(byStream)) {
		op, err := projector.TermsWrite(key, now, projector.Origin{By: OriginReview}, *byStream[stream])
		if err != nil {
			return nil, err
		}
		next, ok := workspace.OpIDAfter(last)
		if !ok {
			return nil, fmt.Errorf("no operation id follows %s", last)
		}
		op.ID, last = next, next
		out = append(out, op)
	}
	return out, nil
}

// joins are the relations the waiting operations put onto a concept that
// waits from an earlier push: they are in neither state, and take effect with
// the concept.
func (r *review) joins(ctx context.Context, before, after termsState) ([]knowledge.ChangeSetOp, error) {
	var out []knowledge.ChangeSetOp
	for _, op := range r.waiting {
		if op.Kind != projector.KindTerms {
			continue
		}
		change, err := projector.TermsChangeOf(ctx, r.view.blobs(r.view.project), op.Op)
		if err != nil {
			return nil, err
		}
		for _, rel := range change.PutRelations {
			_, source := after.concepts[rel.SourceID]
			_, target := after.concepts[rel.TargetID]
			_, held := before.relations[rel.ID]
			if (source && target) || held {
				continue
			}
			add, err := knowledge.DependentRelation(rel)
			if err != nil {
				return nil, err
			}
			out = append(out, add)
		}
	}
	return out, nil
}

// OriginReview marks a terms write that records the ordinary part of
// operations that wait for review.
const OriginReview = "review"

// streamsOf names the stream each concept and relation was last put on by a
// waiting operation.
func (r *review) streamsOf(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	for _, op := range r.waiting {
		if op.Kind != projector.KindTerms {
			continue
		}
		change, err := projector.TermsChangeOf(ctx, r.view.blobs(r.view.project), op.Op)
		if err != nil {
			return nil, err
		}
		for _, c := range change.PutConcepts {
			out[c.ID] = change.Stream
		}
		for _, rel := range change.PutRelations {
			out[rel.ID] = change.Stream
		}
		for _, id := range change.DeleteRelations {
			out[id] = change.Stream
		}
	}
	return out, nil
}

// termsDiff is what changes between two states: the governed part as
// change-set ops, with the relations that wait for a concept among them, and
// the ordinary part as the concepts and relations to put and the relations to
// remove.
type termsDiff struct {
	governed  []knowledge.ChangeSetOp
	concepts  []termtypes.Concept
	relations []termtypes.ConceptRelation
	removed   []string
}

func diffStates(before, after termsState) (termsDiff, error) {
	var out termsDiff
	at := func(s termsState, id string) *termtypes.Concept {
		if c, ok := s.concepts[id]; ok {
			return &c
		}
		return nil
	}
	missing := map[string]bool{}
	for _, id := range sortedUnion(before.concepts, after.concepts) {
		old, next := at(before, id), at(after, id)
		ordinary, ops, err := knowledge.DiffConcept(old, next)
		if err != nil {
			return out, err
		}
		out.governed = append(out.governed, ops...)
		if ordinary == nil {
			missing[id] = true
			continue
		}
		// A concept the project did not hold starts to apply there, which is
		// ordinary even when the rest of what is put waits.
		joins := after.own[id] && !before.own[id]
		if old == nil || joins || !sameConcept(*old, *ordinary) {
			out.concepts = append(out.concepts, *ordinary)
		}
	}
	gone := func(r termtypes.ConceptRelation) bool {
		_, source := after.concepts[r.SourceID]
		_, target := after.concepts[r.TargetID]
		return !source || !target
	}
	for _, id := range sortedUnion(before.relations, after.relations) {
		old, held := before.relations[id]
		next, stands := after.relations[id]
		if !stands {
			// A relation that fell with its concept is part of that removal.
			if !gone(old) {
				out.removed = append(out.removed, id)
			}
			continue
		}
		var prev *termtypes.ConceptRelation
		if held {
			prev = &old
		}
		ordinary, ops, err := knowledge.DiffRelation(prev, &next)
		if err != nil {
			return out, err
		}
		out.governed = append(out.governed, ops...)
		if len(ops) > 0 || ordinary == nil {
			continue
		}
		if missing[next.SourceID] || missing[next.TargetID] {
			op, err := knowledge.DependentRelation(next)
			if err != nil {
				return out, err
			}
			out.governed = append(out.governed, op)
			continue
		}
		if prev == nil || !knowledge.SameRelation(*prev, *ordinary) {
			out.relations = append(out.relations, *ordinary)
		}
	}
	return out, nil
}

func sortedUnion[V any](a, b map[string]V) []string {
	ids := slices.AppendSeq(slices.Collect(maps.Keys(a)), maps.Keys(b))
	slices.Sort(ids)
	return slices.Compact(ids)
}

// recordRemainder stores the ordinary part of what waits, in a segment of the
// server's under the author, and returns its ids for the admitted marker.
func (l *logTx) recordRemainder(ctx context.Context) ([]string, error) {
	ops, err := l.review.remainder(ctx, l.project.Key, l.batch.Held)
	if err != nil || len(ops) == 0 {
		return nil, err
	}
	data, err := workspace.EncodeSegment(ops)
	if err != nil {
		return nil, err
	}
	if err := l.tx.PutContextObjects(ctx, l.project.ID, l.pusher, []platstore.ContextObject{
		{Name: workspace.SegmentName(Writer, ops[0].ID), Data: data},
	}); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(ops))
	for _, op := range ops {
		ids = append(ids, op.ID)
	}
	return ids, nil
}

// sameConcept reports whether two versions of a concept say the same,
// whenever each was recorded.
func sameConcept(a, b termtypes.Concept) bool {
	b.CreatedAt, b.UpdatedAt = a.CreatedAt, a.UpdatedAt
	return reflect.DeepEqual(a, b)
}
