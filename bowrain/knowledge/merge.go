package knowledge

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/terms/termtypes"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"

	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/terms"
)

// ErrMergeConflict means a concept revision or term status no longer matches
// the proposal. The merge result identifies the conflicts. Nothing was applied.
var ErrMergeConflict = errors.New("knowledge: change-set has stale-draft conflicts")

// The reasons a creation or a deletion conflicts.
const (
	createHeld            = "the workspace already holds a concept under this id, with other content; pull it, then propose the change to it"
	relationHeld          = "the workspace already holds a relation under this id, with other content; pull it, then propose the change to it"
	relationChanged       = "the relation changed after this edit of it was proposed; pull it, then propose the change again"
	relationGone          = "the relation was removed after this edit of it was proposed; pull, then propose it again"
	deleteChanged         = "the concept changed after its deletion was proposed; review the change, then propose the deletion again"
	deleteNamesNoRevision = "the deletion does not say which version of the concept it was proposed against; propose it again"
	deleteAfterEdit       = "the change-set edits the concept and then deletes it; propose the deletion on its own"
)

// staleOpError points to the operation whose starting state changed.
type staleOpError struct{ conflict OpConflict }

func (e *staleOpError) Error() string {
	return fmt.Sprintf("concept %s: %s", e.conflict.ConceptID, e.conflict.Reason)
}

func (e *staleOpError) Unwrap() error { return ErrMergeConflict }

// MergeEvent describes a domain event from a merge or a pilot stop.
// The server assigns the ID and timestamp and publishes the event.
type MergeEvent struct {
	Type        EventType `json:"type"`
	WorkspaceID string    `json:"workspace_id"`
	ChangesetID string    `json:"changeset_id,omitempty"`
	ConceptID   string    `json:"concept_id,omitempty"`
	ProfileID   string    `json:"profile_id,omitempty"`
	ProjectID   string    `json:"project_id,omitempty"`
	Stream      string    `json:"stream,omitempty"`
	Actor       string    `json:"actor,omitempty"`
	// OnBehalfOf names the person accountable when Actor is a machine identity
	// ("tool/<name>"): the member who issued the token the tool used. Empty when
	// the actor is already a person.
	OnBehalfOf string `json:"on_behalf_of,omitempty"`
	// ReviewBasis is the rule under which a review event's verdict was
	// admitted. It rides on the event so the audit chain records the authority
	// at the moment it was exercised, not only in the review row. Empty on
	// events that are not reviews.
	ReviewBasis ReviewBasis `json:"review_basis,omitempty"`
	// Change is what somebody's own edit of a concept or their decision on one
	// changed, which the feed shows (event.ContextChange). A merge names none:
	// the feed tells of its change-set.
	Change *platev.ContextChange `json:"-"`
	// DecisionID names the act the event is part of, when no change-set does
	// (OneDecision).
	DecisionID string `json:"decision_id,omitempty"`
	// NothingLeft says that nobody withdrew the change-set: it closed because a
	// merge of it would change nothing anymore. The feed leaves it out.
	NothingLeft bool `json:"nothing_left,omitempty"`
}

// MergeResult reports the outcome of merging a change-set: the conflicts that
// blocked it (when non-empty, nothing was applied and the error wraps
// ErrMergeConflict), the ops that were applied, the concept revisions recorded,
// the concepts touched, the pilots retired, and the domain
// events the caller should publish.
type MergeResult struct {
	ChangeSetID      string       `json:"changeset_id"`
	Conflicts        []OpConflict `json:"conflicts,omitempty"`
	AppliedOps       []int64      `json:"applied_ops,omitempty"`
	RevisionsCreated int          `json:"revisions_created"`
	ConceptsTouched  []string     `json:"concepts_touched,omitempty"`
	PilotsStopped    int          `json:"pilots_stopped"`
	Events           []MergeEvent `json:"events,omitempty"`
}

// conceptSnapshot is the immutable record stored per touched concept at merge:
// the resulting concept and its relations (or a tombstone for a deleted
// concept). It is the snapshot half of a knowledge ConceptRevision (the
// "termtypes.Concept + relations delta" the data model calls for).
type conceptSnapshot struct {
	ConceptID string                      `json:"concept_id"`
	Concept   *termtypes.Concept          `json:"concept,omitempty"`
	Relations []termtypes.ConceptRelation `json:"relations,omitempty"`
	Deleted   bool                        `json:"deleted,omitempty"`
	// Projects and Workspace record, on a deleted concept's snapshot, the
	// project scope the concept had when it was deleted: the projects it was
	// limited to, or Workspace for a concept of the whole workspace.
	Projects  []string `json:"projects,omitempty"`
	Workspace bool     `json:"workspace,omitempty"`
}

// Scope is the project scope a revision records for its concept: the
// projects the concept is limited to, nil for a concept of the whole
// workspace. known is false when the revision records no scope, as on the
// snapshot of a deletion that recorded none.
func (r *ConceptRevision) Scope() (projects []string, known bool) {
	var snap conceptSnapshot
	if r == nil || json.Unmarshal(r.Snapshot, &snap) != nil {
		return nil, false
	}
	switch {
	case snap.Concept != nil:
		return platstore.ConceptProjects(*snap.Concept), true
	case snap.Deleted && len(snap.Projects) > 0:
		return snap.Projects, true
	case snap.Deleted && snap.Workspace:
		return nil, true
	}
	return nil, false
}

// MergeGate checks, before anything is written, that cs may merge: its
// status, and for a governed change-set an approval that separation of
// duties admits. A caller that writes more than the engine does in a merge
// (a server releasing what waits in a log) asks it first, naming in also the
// authors the change-set's rows do not (AuthoredBy).
func MergeGate(ctx context.Context, store Store, workspaceID string, cs ChangeSet, also ...string) error {
	ptrs, err := store.ListOps(ctx, workspaceID, cs.ID)
	if err != nil {
		return fmt.Errorf("list ops of change-set %q: %w", cs.ID, err)
	}
	ops := make([]ChangeSetOp, 0, len(ptrs))
	for _, p := range ptrs {
		if p != nil {
			ops = append(ops, *p)
		}
	}
	reviews, err := loadReviews(ctx, store, workspaceID, cs.ID)
	if err != nil {
		return err
	}
	governed, err := ChangeSetIsGoverned(ops)
	if err != nil {
		return fmt.Errorf("classify change-set %q: %w", cs.ID, err)
	}
	if err := CanMerge(cs, ops, governed, reviews, also...); err != nil {
		return fmt.Errorf("change-set %q is not mergeable: %w", cs.ID, &notMergeable{err})
	}
	return nil
}

// StandingApproval is the review a change-set's approval rests on, the last one
// that approves it, and nil when none does.
func StandingApproval(reviews []*ChangeSetReview) *ChangeSetReview {
	for _, r := range slices.Backward(reviews) {
		if r.Verdict == VerdictApprove {
			return r
		}
	}
	return nil
}

// ReviewChangeSet records review and moves the change-set it names out of
// review, to approved or, for a rejection, back to a draft, once check admits
// the operations it holds. Nobody edits the change-set in between. An error of
// check ends the review.
func (e *Engine) ReviewChangeSet(ctx context.Context, store Store, review *ChangeSetReview, check func(ctx context.Context, ops []*ChangeSetOp) error) error {
	to := ChangeSetApproved
	if review.Verdict == VerdictReject {
		to = ChangeSetDraft
	}
	return e.withLockedChangeSet(ctx, store, review.WorkspaceID, review.ChangesetID, func(_ *Engine, st Store, status ChangeSetStatus) error {
		if err := ValidateStatusTransition(status, to); err != nil {
			return err
		}
		ops, err := st.ListOps(ctx, review.WorkspaceID, review.ChangesetID)
		if err != nil {
			return err
		}
		if err := check(ctx, ops); err != nil {
			return err
		}
		if err := st.AddReview(ctx, review); err != nil {
			return err
		}
		return st.SetChangeSetStatus(ctx, review.WorkspaceID, review.ChangesetID, to)
	})
}

// ErrNotMergeable is the merge gate's refusal (MergeGate).
var ErrNotMergeable = errors.New("knowledge: change-set is not mergeable")

type notMergeable struct{ reason error }

func (e *notMergeable) Error() string { return e.reason.Error() }
func (e *notMergeable) Unwrap() []error {
	return []error{ErrNotMergeable, e.reason}
}

// MergeChangeSet checks approvals, revisions and proposed term transitions
// before writing to the workspace. It applies the operations in order,
// records one revision per affected concept, marks the change-set merged
// and retires its pilots. The caller publishes the returned events.
// The merging actor is cs.MergedBy when supplied, otherwise the author.
//
// Unless the caller binds both stores to a single transaction, later writes
// may fail after earlier ones succeeded. AppliedOps identifies those writes.
// A conflict detected before any writes returns ErrMergeConflict.
func (e *Engine) MergeChangeSet(ctx context.Context, workspaceID string, store Store, cs ChangeSet) (*MergeResult, error) {
	if store == nil {
		return nil, errors.New("knowledge: MergeChangeSet requires a non-nil store")
	}

	// 1. Load ops + reviews; classify; enforce the merge gate.
	ops, err := e.loadOps(ctx, store, workspaceID, cs)
	if err != nil {
		return nil, err
	}
	reviews, err := loadReviews(ctx, store, workspaceID, cs.ID)
	if err != nil {
		return nil, err
	}
	governed, err := ChangeSetIsGoverned(ops)
	if err != nil {
		return nil, fmt.Errorf("classify change-set %q: %w", cs.ID, err)
	}
	if err := CanMerge(cs, ops, governed, reviews); err != nil {
		return nil, fmt.Errorf("change-set %q is not mergeable: %w", cs.ID, &notMergeable{err})
	}

	res := &MergeResult{ChangeSetID: cs.ID}

	// 2. Check for conflicts before applying any operation. What the
	// change-set's own releases wrote is left as it stands.
	conflicts, err := detectConflicts(ctx, store, workspaceID, ops)
	if err != nil {
		return nil, err
	}
	written, unlike, err := e.written(ctx, ops)
	if err != nil {
		return nil, err
	}
	left := slices.DeleteFunc(slices.Clone(ops), func(op ChangeSetOp) bool { return written[op.Seq] })
	found, err := e.detectTermConflicts(ctx, left, sameConcept)
	if err != nil && !errors.Is(err, ErrMergeConflict) {
		return res, err
	}
	if conflicts = slices.Concat(conflicts, unlike, found); len(conflicts) > 0 {
		res.Conflicts = conflicts
		return res, cmp.Or(err, mergeConflicts(conflicts))
	}

	live, liveOK := e.concepts.(terms.Terminology)
	if !liveOK && len(ops) > 0 {
		return res, errors.New("knowledge: workspace concept store is not writable (need terms.Terminology)")
	}

	// The scope of each concept the change-set deletes, read before the
	// deletion, goes into the deletion's revision.
	deletedScope, err := deletedConceptScopes(ctx, live, left)
	if err != nil {
		return res, err
	}
	e.released.addDeleted(deletedScope, ops, written)

	// 3. Apply the checked operations in order.
	actor := mergeActor(cs)
	var events []MergeEvent
	for _, op := range ops {
		var err error
		if !written[op.Seq] {
			err = applyTermsOp(ctx, live, op)
		}
		if err != nil {
			// A concurrent write can change the starting state after the
			// conflict pass. Keep a partial merge visible to the caller.
			if stale, ok := errors.AsType[*staleOpError](err); ok {
				if len(res.AppliedOps) > 0 {
					return res, fmt.Errorf("apply op seq %d (%s): %s", op.Seq, op.Op, stale.conflict.Reason)
				}
				res.Conflicts = []OpConflict{stale.conflict}
			}
			return res, fmt.Errorf("apply op seq %d (%s): %w", op.Seq, op.Op, err)
		}
		res.AppliedOps = append(res.AppliedOps, op.Seq)
		if ev := opConceptEvent(workspaceID, cs.ID, actor, op); ev != nil {
			if op.Op == OpConceptDelete {
				// Another project can hold the concept that a push removes from
				// its own.
				if _, stands, err := live.GetConcept(ctx, ev.ConceptID); err != nil {
					return res, fmt.Errorf("read concept %q: %w", ev.ConceptID, err)
				} else if stands {
					ev.Type = EventConceptUpdated
				}
			}
			events = append(events, *ev)
		}
	}

	if e.applied != nil {
		if err := e.applied(); err != nil {
			return res, err
		}
	}

	// Record one revision per touched concept.
	touched := touchedConceptIDs(ops)
	now := time.Now().UTC()
	for _, cid := range touched {
		snap, err := snapshotConcept(ctx, live, cid, deletedScope[cid])
		if err != nil {
			return res, fmt.Errorf("snapshot concept %q: %w", cid, err)
		}
		base, err := store.LatestRev(ctx, workspaceID, cid)
		if err != nil {
			return res, fmt.Errorf("latest revision for concept %q: %w", cid, err)
		}
		rev := &ConceptRevision{
			WorkspaceID: workspaceID,
			ConceptID:   cid,
			Rev:         base + 1,
			Snapshot:    snap,
			Summary:     fmt.Sprintf("merged change-set %q", changeSetLabel(cs)),
			Actor:       actor,
			ChangesetID: cs.ID,
			CreatedAt:   now,
		}
		if err := store.AddRevision(ctx, rev); err != nil {
			return res, fmt.Errorf("record revision for concept %q: %w", cid, err)
		}
		res.RevisionsCreated++
	}
	res.ConceptsTouched = touched

	// 4. Finalize: mark merged, then retire pilot shadows.
	if err := store.SetMergeResult(ctx, workspaceID, cs.ID, actor, now); err != nil {
		return res, fmt.Errorf("finalize merge of change-set %q: %w", cs.ID, err)
	}

	stopped, pilotEvents, err := e.StopAllPilots(ctx, workspaceID, store, cs)
	if err != nil {
		return res, fmt.Errorf("retire pilots of change-set %q: %w", cs.ID, err)
	}
	res.PilotsStopped = stopped
	events = append(events, pilotEvents...)

	events = append(events, MergeEvent{
		Type:        EventChangeSetMerged,
		WorkspaceID: workspaceID,
		ChangesetID: cs.ID,
		Actor:       actor,
	})
	res.Events = events
	return res, nil
}

// detectTermConflicts checks what ops change against the terms as they are,
// before any of them applies: the deletions, the concepts and relations
// proposed anew, and the status each term edit starts from. same compares a
// proposed concept with one the workspace holds under its id. Conflicts are
// returned with an error that wraps ErrMergeConflict.
func (e *Engine) detectTermConflicts(ctx context.Context, ops []ChangeSetOp, same func(held, proposed termtypes.Concept) bool) ([]OpConflict, error) {
	if w, ok := e.concepts.(sqlterms.ConceptWriter); ok {
		conflicts, err := detectDeleteConflicts(ctx, w, ops)
		if err != nil {
			return nil, err
		}
		creates, err := detectCreateConflicts(ctx, w, ops, same)
		if err != nil {
			return nil, err
		}
		if conflicts = append(conflicts, creates...); len(conflicts) > 0 {
			return conflicts, mergeConflicts(conflicts)
		}
	}
	if err := e.checkTermStatuses(ctx, ops); err != nil {
		if stale, ok := errors.AsType[*staleOpError](err); ok {
			return []OpConflict{stale.conflict}, err
		}
		return nil, err
	}
	return nil, nil
}

func mergeConflicts(conflicts []OpConflict) error {
	return fmt.Errorf("merge aborted with %d conflict(s): %w", len(conflicts), ErrMergeConflict)
}

// checkTermStatuses replays edits on a private copy of each concept with a
// status-dependent edit. An earlier op in the draft may have created the
// term or changed its status. The live write repeats the check on every retry.
func (e *Engine) checkTermStatuses(ctx context.Context, ops []ChangeSetOp) error {
	var draft *terms.InMemoryStore
	seeded := make(map[string]bool)
	for _, op := range ops {
		if op.Op != OpTermAdd && op.Op != OpTermStatus && op.Op != OpTermUpdate && op.Op != OpTermRemove {
			continue
		}
		if draft == nil {
			draft = terms.NewInMemoryStore()
		}
		if err := e.seedConcept(ctx, draft, conceptIDOf(op), seeded); err != nil {
			return err
		}
	}
	if draft == nil {
		return nil
	}
	for _, op := range ops {
		if seeded[conceptIDOf(op)] {
			if err := applyTermsOp(ctx, draft, op); err != nil {
				return err
			}
		}
	}
	return nil
}

// detectConflicts checks each pinned concept revision. An unpinned op has
// BaseRev zero. Relation operations have no concept revision to check.
func detectConflicts(ctx context.Context, store Store, workspaceID string, ops []ChangeSetOp) ([]OpConflict, error) {
	var conflicts []OpConflict
	for _, op := range ops {
		if op.BaseRev == 0 {
			continue
		}
		cid := conceptIDOf(op)
		if cid == "" {
			continue // relation ops carry no concept-revision pin
		}
		current, err := store.LatestRev(ctx, workspaceID, cid)
		if err != nil {
			return nil, fmt.Errorf("current revision for op seq %d: %w", op.Seq, err)
		}
		if c := CheckBaseRev(op, current); c != nil {
			conflicts = append(conflicts, *c)
		}
	}
	return conflicts, nil
}

// detectDeleteConflicts reports each concept deletion the merge would refuse,
// before anything is written: one whose concept changed after the deletion
// was proposed (with the concept as it stands), one that names no revision,
// and one the change-set itself edits first. A concept that is gone already
// is no conflict.
func detectDeleteConflicts(ctx context.Context, w sqlterms.ConceptWriter, ops []ChangeSetOp) ([]OpConflict, error) {
	var conflicts []OpConflict
	edited := map[string]bool{}
	for _, op := range ops {
		if op.Op != OpConceptDelete {
			if cid := conceptIDOf(op); cid != "" {
				edited[cid] = true
			}
			continue
		}
		var p ConceptDeletePayload
		if err := decodePayload(op, &p); err != nil {
			return nil, err
		}
		conflict := OpConflict{Seq: op.Seq, ConceptID: p.ConceptID}
		switch {
		case p.Revision == "":
			conflict.Reason = deleteNamesNoRevision
		case edited[p.ConceptID]:
			conflict.Reason = deleteAfterEdit
		default:
			current, rev, held, err := w.GetConceptAt(ctx, p.ConceptID)
			if err != nil {
				return nil, fmt.Errorf("read concept %q: %w", p.ConceptID, err)
			}
			if !held || rev == p.Revision {
				continue
			}
			conflict.Reason, conflict.Current = deleteChanged, &current
		}
		conflicts = append(conflicts, conflict)
	}
	return conflicts, nil
}

// detectCreateConflicts reports each proposed concept or relation the
// workspace already holds with other content, such as one that another
// proposal created first, and each edit of a relation that changed since.
// A concept the change-set itself created or deleted earlier is left to the
// ops that follow. Each relation is judged as the earlier ops leave it.
func detectCreateConflicts(ctx context.Context, w sqlterms.ConceptWriter, ops []ChangeSetOp, same func(held, proposed termtypes.Concept) bool) ([]OpConflict, error) {
	var conflicts []OpConflict
	seen := map[string]bool{}
	relations := relationsAhead{held: map[string]*termtypes.ConceptRelation{}, deleted: map[string]bool{}}
	for _, op := range ops {
		switch op.Op {
		case OpRelationRemove:
			var p RelationRemovePayload
			if err := decodePayload(op, &p); err != nil {
				return nil, err
			}
			held, err := relations.get(ctx, w, p.RelationID)
			if err != nil {
				return nil, err
			}
			if conflict := removalConflict(op, p, held); conflict != nil {
				conflicts = append(conflicts, *conflict)
			}
			relations.held[p.RelationID] = nil
			continue
		case OpRelationAdd:
			var p RelationAddPayload
			if err := decodePayload(op, &p); err != nil {
				return nil, err
			}
			held, err := relations.get(ctx, w, p.Relation.ID)
			if err != nil {
				return nil, err
			}
			if conflict := relationConflict(op, p, held); conflict != nil {
				conflicts = append(conflicts, *conflict)
			}
			relations.held[p.Relation.ID] = &p.Relation
			continue
		case OpConceptDelete:
			relations.deleteConcept(conceptIDOf(op))
		}
		cid := conceptIDOf(op)
		if op.Op != OpConceptCreate || seen[cid] {
			seen[cid] = true
			continue
		}
		seen[cid] = true
		var p ConceptCreatePayload
		if err := decodePayload(op, &p); err != nil {
			return nil, err
		}
		held, _, ok, err := w.GetConceptAt(ctx, p.Concept.ID)
		if err != nil {
			return nil, fmt.Errorf("read concept %q: %w", p.Concept.ID, err)
		}
		unlike := ok && !same(held, p.Concept)
		if op.from != "" {
			// A pushed concept says no project, and what another one holds in
			// the same words is no conflict.
			unlike = ok && !sameWhereverItApplies(held, p.Concept)
		}
		if unlike {
			conflicts = append(conflicts, OpConflict{Seq: op.Seq, ConceptID: p.Concept.ID, Reason: createHeld, Current: &held})
		}
	}
	return conflicts, nil
}

// relationsAhead is the workspace's relations as the operations read so far
// leave them, nil for one that is not there.
type relationsAhead struct {
	held    map[string]*termtypes.ConceptRelation
	deleted map[string]bool // the concepts deleted so far
}

// get is the relation stored under id, read from the workspace the first time.
func (r relationsAhead) get(ctx context.Context, w any, id string) (*termtypes.ConceptRelation, error) {
	if held, ok := r.held[id]; ok {
		return held, nil
	}
	held, err := storedRelation(ctx, w, id)
	if err != nil {
		return nil, err
	}
	if held != nil && (r.deleted[held.SourceID] || r.deleted[held.TargetID]) {
		held = nil
	}
	r.held[id] = held
	return held, nil
}

// deleteConcept removes a concept's relations, as deleting it does.
func (r relationsAhead) deleteConcept(id string) {
	r.deleted[id] = true
	for rid, held := range r.held {
		if held != nil && (held.SourceID == id || held.TargetID == id) {
			r.held[rid] = nil
		}
	}
}

// snapshotConcept builds the revision snapshot for a concept after a merge: the
// resulting concept plus its relations, or a tombstone when the change-set
// deleted it.
func snapshotConcept(ctx context.Context, tb terms.Terminology, conceptID string, gone *termtypes.Concept) (json.RawMessage, error) {
	snap := conceptSnapshot{ConceptID: conceptID}
	tombstone := func() (json.RawMessage, error) {
		snap.Deleted = true
		if gone != nil {
			snap.Projects = platstore.ConceptProjects(*gone)
			snap.Workspace = len(snap.Projects) == 0
		}
		return json.Marshal(snap)
	}
	if tb == nil {
		return tombstone()
	}
	c, ok, err := tb.GetConcept(ctx, conceptID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return tombstone()
	}
	cc := c
	snap.Concept = &cc
	rels, err := tb.RelationsOf(ctx, conceptID, nil)
	if err != nil {
		return nil, err
	}
	snap.Relations = rels
	return json.Marshal(snap)
}

// deletedConceptScopes reads, before a merge applies anything, each concept
// that ops delete and the store holds, keyed by concept id.
func deletedConceptScopes(ctx context.Context, tb terms.Terminology, ops []ChangeSetOp) (map[string]*termtypes.Concept, error) {
	out := map[string]*termtypes.Concept{}
	if tb == nil {
		return out, nil
	}
	for _, op := range ops {
		if op.Op != OpConceptDelete {
			continue
		}
		var p ConceptDeletePayload
		if err := decodePayload(op, &p); err != nil {
			return nil, err
		}
		c, ok, err := tb.GetConcept(ctx, p.ConceptID)
		if err != nil {
			return nil, fmt.Errorf("read concept %q before deleting it: %w", p.ConceptID, err)
		}
		if ok {
			out[p.ConceptID] = &c
		}
	}
	return out, nil
}

// opConceptEvent maps a concept/term/relation op to the domain event its
// application should publish, or nil for ops that carry no concept-scoped event.
func opConceptEvent(workspaceID, changesetID, actor string, op ChangeSetOp) *MergeEvent {
	var t EventType
	switch op.Op {
	case OpConceptCreate:
		t = EventConceptCreated
	case OpConceptUpdate, OpTermAdd, OpTermUpdate, OpTermRemove:
		t = EventConceptUpdated
	case OpConceptDelete:
		t = EventConceptDeleted
	case OpTermStatus:
		t = EventConceptTermStatusChanged
	case OpRelationAdd:
		t = EventConceptRelationAdded
	case OpRelationRemove:
		t = EventConceptRelationRemoved
	default:
		return nil
	}
	return &MergeEvent{
		Type:        t,
		WorkspaceID: workspaceID,
		ChangesetID: changesetID,
		ConceptID:   conceptIDOf(op),
		Actor:       actor,
	}
}

// loadOps reads a change-set's ops as values (the pure functions operate on
// value slices), with the project that pushed them.
func (e *Engine) loadOps(ctx context.Context, store Store, workspaceID string, cs ChangeSet) ([]ChangeSetOp, error) {
	ptrs, err := store.ListOps(ctx, workspaceID, cs.ID)
	if err != nil {
		return nil, fmt.Errorf("list ops of change-set %q: %w", cs.ID, err)
	}
	ops := make([]ChangeSetOp, 0, len(ptrs))
	for _, p := range ptrs {
		if p != nil {
			ops = append(ops, *p)
		}
	}
	return pushedFrom(cs, ops), nil
}

// loadReviews reads a change-set's reviews as values.
func loadReviews(ctx context.Context, store Store, workspaceID, changesetID string) ([]ChangeSetReview, error) {
	ptrs, err := store.ListReviews(ctx, workspaceID, changesetID)
	if err != nil {
		return nil, fmt.Errorf("list reviews of change-set %q: %w", changesetID, err)
	}
	reviews := make([]ChangeSetReview, 0, len(ptrs))
	for _, p := range ptrs {
		if p != nil {
			reviews = append(reviews, *p)
		}
	}
	return reviews, nil
}

// mergeActor resolves the identity recorded as the merger: the caller-supplied
// cs.MergedBy when set (the authenticated merger), else the change-set's author.
func mergeActor(cs ChangeSet) string {
	if cs.MergedBy != "" {
		return cs.MergedBy
	}
	return cs.CreatedBy
}

// changeSetLabel is the human-readable handle for a change-set in summaries and
// version notes: its name, or its ID when unnamed.
func changeSetLabel(cs ChangeSet) string {
	if cs.Name != "" {
		return cs.Name
	}
	return cs.ID
}
