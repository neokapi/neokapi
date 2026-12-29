package knowledge

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/neokapi/neokapi/bowrain/core/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A push sends a governed edit of a term twice, and the change-set it proposes
// holds both: the write in the project's context log, which the change-set
// releases, and the same edit as an operation of the change-set. The release
// is what writes the term, in the projects the log is of. The operation says
// what the reviewer read, so the merge holds the released term to it and
// writes nothing.

// releasedOther is the reason of an operation that does not say what the
// change-set's own release put in force.
const releasedOther = "the change that was sent for review differs from the terms it puts in force; its author has to send it again"

// released is what the terms held before the releases of a merge took effect,
// for the concepts and relations its operations name.
type released struct {
	// projects are the projects the releases are of.
	projects map[string]bool
	// settledConcepts and settledRelations are what a release changed that was
	// approved on its own before the merge.
	settledConcepts, settledRelations map[string]bool
	concepts                          map[string]heldConcept
	relations                         map[string]*termtypes.ConceptRelation
}

// heldConcept is a concept as a store held it, nil when it held none.
type heldConcept struct {
	concept  *termtypes.Concept
	revision string
}

// BeforeRelease checks what cs proposes against the terms as they are, before
// its releases take effect on them, and returns the engine that merges cs
// after they did. open are the releases that take effect with this merge, and
// settled the ones that were approved on their own earlier, whose terms stand
// already.
//
// Both steps and the releases between them run on one transaction that holds
// the terms lock, so what changes in between is the releases' work. A conflict
// is returned as MergeChangeSet returns it.
func (e *Engine) BeforeRelease(ctx context.Context, workspaceID string, store Store, cs ChangeSet, open, settled []LogReleasePayload) (*Engine, *MergeResult, error) {
	w, ok := e.concepts.(sqlterms.ConceptWriter)
	if !ok {
		return nil, nil, errors.New("knowledge: a merge that releases log operations needs a terms store that keeps revisions")
	}
	ops, err := e.loadOps(ctx, store, workspaceID, cs)
	if err != nil {
		return nil, nil, err
	}
	r := &released{
		projects: map[string]bool{},
		concepts: map[string]heldConcept{}, relations: map[string]*termtypes.ConceptRelation{},
	}
	r.settledConcepts, r.settledRelations = changedBy(settled)
	for _, l := range slices.Concat(open, settled) {
		r.projects[l.ProjectID] = true
	}
	shown := !slices.ContainsFunc(open, func(l LogReleasePayload) bool { return !l.Terms })
	var ahead []ChangeSetOp
	for _, op := range ops {
		if err := r.hold(ctx, w, op); err != nil {
			return nil, nil, err
		}
		if r.settledConcepts[conceptIDOf(op)] || r.settledRelations[relationIDOf(op)] {
			continue
		}
		read, err := r.readInRelease(op)
		if err != nil {
			return nil, nil, err
		}
		if !shown || !read {
			ahead = append(ahead, op)
		}
	}
	// Where a proposed concept applies is known once its release took effect.
	conflicts, err := e.detectTermConflicts(ctx, ahead, sameWhereverItApplies)
	if err != nil {
		return nil, &MergeResult{ChangeSetID: cs.ID, Conflicts: conflicts}, err
	}
	out := *e
	out.released = r
	return &out, nil, nil
}

// readInRelease reports an operation about terms alone. The release beside it
// lists what each of them was and becomes (LogReleasePayload.Terms), and takes
// effect only as its reviewer read that. So the operation holds even where
// somebody edited the terms after it was written: the reviewer read the edit. An
// operation that the release does not carry out is checked after it (written).
func (r *released) readInRelease(op ChangeSetOp) (bool, error) {
	switch op.Op {
	case OpTermAdd, OpTermUpdate, OpTermRemove, OpTermStatus:
		return true, nil
	case OpConceptCreate:
		held := r.concepts[conceptIDOf(op)].concept
		if held == nil {
			return false, nil
		}
		var p ConceptCreatePayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return sameBesideTerms(*held, p.Concept), nil
	}
	return false, nil
}

// hold records what the store holds of what op names.
func (r *released) hold(ctx context.Context, w sqlterms.ConceptWriter, op ChangeSetOp) error {
	if id := relationIDOf(op); id != "" {
		if _, ok := r.relations[id]; ok {
			return nil
		}
		held, err := storedRelation(ctx, w, id)
		r.relations[id] = held
		return err
	}
	id := conceptIDOf(op)
	if id == "" {
		return nil
	}
	if _, ok := r.concepts[id]; ok {
		return nil
	}
	held, err := conceptHeld(ctx, w, id)
	r.concepts[id] = held
	return err
}

func conceptHeld(ctx context.Context, w sqlterms.ConceptWriter, id string) (heldConcept, error) {
	c, rev, ok, err := w.GetConceptAt(ctx, id)
	if err != nil {
		return heldConcept{}, fmt.Errorf("read concept %q: %w", id, err)
	}
	if !ok {
		return heldConcept{}, nil
	}
	return heldConcept{&c, rev}, nil
}

// written returns, by sequence number, the operations whose concept or relation
// the change-set's own releases wrote, and a conflict for each of them that
// does not say what now stands.
func (e *Engine) written(ctx context.Context, ops []ChangeSetOp) (map[int64]bool, []OpConflict, error) {
	r := e.released
	if r == nil {
		return nil, nil, nil
	}
	w, ok := e.concepts.(sqlterms.ConceptWriter)
	if !ok {
		return nil, nil, errors.New("knowledge: a merge that releases log operations needs a terms store that keeps revisions")
	}
	out := map[int64]bool{}
	var conflicts []OpConflict
	for _, op := range ops {
		if id := relationIDOf(op); id != "" {
			now, err := storedRelation(ctx, w, id)
			if err != nil {
				return nil, nil, err
			}
			if !r.settledRelations[id] && sameHeldRelation(r.relations[id], now) {
				continue
			}
			out[op.Seq] = true
			says, err := relationStands(op, now)
			if err != nil {
				return nil, nil, err
			}
			if !says {
				conflicts = append(conflicts, OpConflict{Seq: op.Seq, ConceptID: conceptOfRelation(now, r.relations[id]), Reason: releasedOther})
			}
			continue
		}
		id := conceptIDOf(op)
		if id == "" {
			continue
		}
		now, err := conceptHeld(ctx, w, id)
		if err != nil {
			return nil, nil, err
		}
		if !r.settledConcepts[id] && now.revision == r.concepts[id].revision {
			continue
		}
		out[op.Seq] = true
		says, err := conceptStands(op, now.concept, r.projects)
		if err != nil {
			return nil, nil, err
		}
		if !says {
			conflicts = append(conflicts, OpConflict{Seq: op.Seq, ConceptID: id, Reason: releasedOther, Current: now.concept})
		}
	}
	return out, conflicts, nil
}

// StillProposed are the edits among ops, the operations of a change-set, that
// remain once now takes the place of its releases, and now is nil when nothing
// waits any more. An edit of a concept or relation that a release changed was
// answered with that release, so it remains only while now changes the same one.
// An edit that no release of ops carries remains.
func StillProposed(ops []ChangeSetOp, now *LogReleasePayload) ([]ChangeSetOp, error) {
	then, err := LogReleases(ops)
	if err != nil {
		return nil, err
	}
	concepts, relations := changedBy(then)
	var nowConcepts, nowRelations map[string]bool
	if now != nil {
		nowConcepts, nowRelations = changedBy([]LogReleasePayload{*now})
	}
	var out []ChangeSetOp
	for _, op := range ops {
		id, was, is := relationIDOf(op), relations, nowRelations
		if id == "" {
			id, was, is = conceptIDOf(op), concepts, nowConcepts
		}
		if op.Op != OpLogRelease && (id == "" || !was[id] || is[id]) {
			out = append(out, op)
		}
	}
	return out, nil
}

// changedBy are the ids of the concepts and the relations that releases change.
func changedBy(releases []LogReleasePayload) (concepts, relations map[string]bool) {
	concepts, relations = map[string]bool{}, map[string]bool{}
	for _, l := range releases {
		for _, c := range l.Changes {
			if c.Kind == changeReplacedBy {
				relations[c.ID] = true
			} else {
				concepts[c.ID] = true
			}
		}
	}
	return concepts, relations
}

// InForce reports whether the terms hold all that ops propose already, so that
// merging them would change nothing. projectID is the project whose log ops
// release beside their edits; what a release changes is the log's to say, and
// InForce leaves it out. An edit of anything but a concept, a term or a
// relation counts as one that is still to come.
func (e *Engine) InForce(ctx context.Context, ops []ChangeSetOp, projectID string) (bool, error) {
	w, ok := e.concepts.(sqlterms.ConceptWriter)
	if !ok {
		return false, nil
	}
	in := map[string]bool{projectID: true}
	for _, op := range ops {
		if op.Op == OpLogRelease {
			continue
		}
		if says, err := holds(ctx, w, in, op); err != nil || !says {
			return false, err
		}
	}
	return true, nil
}

// Outstanding returns the operations of a push from project that the terms do
// not hold yet. Its own log can have written an edit already, when its sender
// decides the edit without a reviewer, and then nobody has anything to approve.
// An operation that cannot be read is outstanding, and so is one about a concept
// or a relation that another outstanding one is about: a push can remove a
// relation and add it again as it is.
func Outstanding(ctx context.Context, concepts any, project string, ops []*ChangeSetOp) ([]*ChangeSetOp, error) {
	w, ok := concepts.(sqlterms.ConceptWriter)
	if !ok {
		return ops, nil
	}
	in := map[string]bool{project: true}
	left := map[*ChangeSetOp]bool{}
	about := map[string]bool{}
	leave := func(op *ChangeSetOp) {
		left[op] = true
		for _, id := range idsOf(*op) {
			about[id] = true
		}
	}
	for _, op := range ops {
		var stands bool
		if ValidateOp(*op) == nil {
			var err error
			if stands, err = holds(ctx, w, in, *op); err != nil {
				return nil, err
			}
		}
		if !stands {
			leave(op)
		}
	}
	for more := true; more; {
		more = false
		for _, op := range ops {
			if !left[op] && slices.ContainsFunc(idsOf(*op), func(id string) bool { return about[id] }) {
				leave(op)
				more = true
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(ops), func(op *ChangeSetOp) bool { return !left[op] }), nil
}

// idsOf names the concepts and the relation that op is about: a relation with
// the concepts it joins, where op says them.
func idsOf(op ChangeSetOp) []string {
	var ids []string
	for _, id := range []string{conceptIDOf(op), relationIDOf(op)} {
		if id != "" {
			ids = append(ids, id)
		}
	}
	join := func(r *termtypes.ConceptRelation) {
		if r != nil {
			ids = append(ids, r.SourceID, r.TargetID)
		}
	}
	var add RelationAddPayload
	var remove RelationRemovePayload
	switch {
	case op.Op == OpRelationAdd && decodePayload(op, &add) == nil:
		join(&add.Relation)
		join(add.Replaces)
	case op.Op == OpRelationRemove && decodePayload(op, &remove) == nil:
		join(remove.Relation)
	}
	return ids
}

// holds reports whether the terms say what op proposes in one of projects.
func holds(ctx context.Context, w sqlterms.ConceptWriter, projects map[string]bool, op ChangeSetOp) (bool, error) {
	if id := relationIDOf(op); id != "" {
		now, err := storedRelation(ctx, w, id)
		if err != nil {
			return false, err
		}
		return relationStands(op, now)
	}
	id := conceptIDOf(op)
	if id == "" {
		return false, nil
	}
	now, err := conceptHeld(ctx, w, id)
	if err != nil {
		return false, err
	}
	return conceptStands(op, now.concept, projects)
}

// addDeleted adds to scopes each concept that a release deleted, as it was
// before.
func (r *released) addDeleted(scopes map[string]*termtypes.Concept, ops []ChangeSetOp, written map[int64]bool) {
	if r == nil {
		return
	}
	for _, op := range ops {
		if id := conceptIDOf(op); op.Op == OpConceptDelete && written[op.Seq] && r.concepts[id].concept != nil {
			scopes[id] = r.concepts[id].concept
		}
	}
}

// conceptStands reports whether now, a concept a release of one of projects
// wrote, says what op proposed. Where the concept applies is the log's to say:
// the log is of a project, and a proposed concept names none.
func conceptStands(op ChangeSetOp, now *termtypes.Concept, projects map[string]bool) (bool, error) {
	if op.Op == OpConceptDelete {
		// The release took the concept from its own project. One that other
		// projects hold stays with them.
		return now == nil || !appliesInOneOf(*now, projects), nil
	}
	if now == nil {
		return false, nil
	}
	switch op.Op {
	case OpConceptCreate:
		var p ConceptCreatePayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return appliesInOneOf(*now, projects) && sameWhereverItApplies(*now, p.Concept), nil
	case OpConceptUpdate:
		var p ConceptUpdatePayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return sameWhereverItApplies(*now, p.appliedTo(*now)), nil
	case OpTermAdd:
		var p TermAddPayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return holdsTerm(*now, p.Term), nil
	case OpTermUpdate:
		var p TermUpdatePayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return holdsTerm(*now, p.Term), nil
	case OpTermRemove:
		var p TermRemovePayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return findTerm(now.Terms, p.Locale, p.Text) < 0, nil
	case OpTermStatus:
		var p TermStatusPayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		i := findTerm(now.Terms, p.Locale, p.Text)
		if i < 0 {
			return false, nil
		}
		want := now.Terms[i]
		want.Status = p.To
		if p.Validity != nil {
			want.Validity = p.Validity
		}
		return sameTerm(now.Terms[i], want), nil
	default:
		return false, unknownOpError(op.Op)
	}
}

// relationStands reports whether now, a relation a release wrote or removed,
// is what op proposed.
func relationStands(op ChangeSetOp, now *termtypes.ConceptRelation) (bool, error) {
	if op.Op == OpRelationRemove {
		return now == nil, nil
	}
	var p RelationAddPayload
	if err := decodePayload(op, &p); err != nil {
		return false, err
	}
	return now != nil && sqlterms.SameRelation(*now, p.Relation), nil
}

// relationIDOf is the id of the relation op adds or removes, empty for an
// operation on anything else.
func relationIDOf(op ChangeSetOp) string {
	switch op.Op {
	case OpRelationAdd:
		var p RelationAddPayload
		if decodePayload(op, &p) == nil {
			return p.Relation.ID
		}
	case OpRelationRemove:
		var p RelationRemovePayload
		if decodePayload(op, &p) == nil {
			return p.RelationID
		}
	}
	return ""
}

// conceptOfRelation is the source of the first relation there is.
func conceptOfRelation(rels ...*termtypes.ConceptRelation) string {
	for _, r := range rels {
		if r != nil {
			return r.SourceID
		}
	}
	return ""
}

func sameHeldRelation(a, b *termtypes.ConceptRelation) bool {
	if a == nil || b == nil {
		return a == b
	}
	return sqlterms.SameRelation(*a, *b)
}

// holdsTerm reports whether c holds want as it is written.
func holdsTerm(c termtypes.Concept, want termtypes.Term) bool {
	i := findTerm(c.Terms, want.Locale, want.Text)
	return i >= 0 && sameTerm(c.Terms[i], want)
}

// appliesInOneOf reports whether c applies in one of projects.
func appliesInOneOf(c termtypes.Concept, projects map[string]bool) bool {
	in := store.ConceptProjects(c)
	return len(in) == 0 || slices.ContainsFunc(in, func(id string) bool { return projects[id] })
}

// sameWhereverItApplies reports whether two concepts say the same, whichever
// projects each applies in.
func sameWhereverItApplies(a, b termtypes.Concept) bool {
	return sameConcept(unplaced(a), unplaced(b))
}

// sameBesideTerms reports whether two concepts differ in nothing but the standing
// of their terms and where they apply. The grammar of a term that both have is no
// standing.
func sameBesideTerms(held, proposed termtypes.Concept) bool {
	for _, t := range held.Terms {
		i := findTerm(proposed.Terms, t.Locale, t.Text)
		if i >= 0 && (t.PartOfSpeech != proposed.Terms[i].PartOfSpeech || t.Gender != proposed.Terms[i].Gender) {
			return false
		}
	}
	bare := func(c termtypes.Concept) termtypes.Concept {
		c = unplaced(c)
		c.Terms, c.Advisory = nil, false
		c.Properties = maps.Clone(c.Properties)
		c.Unscope()
		c.SetTextScope("")
		return c
	}
	return sameConcept(bare(held), bare(proposed))
}

// unplaced is c without the projects it applies in.
func unplaced(c termtypes.Concept) termtypes.Concept {
	c.ProjectID = ""
	if _, ok := c.Properties[store.ProjectsProperty]; ok {
		c.Properties = maps.Clone(c.Properties)
		delete(c.Properties, store.ProjectsProperty)
	}
	return c
}
