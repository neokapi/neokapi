package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/terms"
)

// ErrMergeConflict means a concept revision or term status no longer matches
// the proposal. The merge result identifies the conflicts. Nothing was applied.
var ErrMergeConflict = errors.New("knowledge: change-set has stale-draft conflicts")

// The reasons a concept deletion conflicts.
const (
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
	ops, err := e.loadOps(ctx, store, workspaceID, cs.ID)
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
	if err := CanMerge(cs, governed, reviews); err != nil {
		return nil, fmt.Errorf("change-set %q is not mergeable: %w", cs.ID, err)
	}

	res := &MergeResult{ChangeSetID: cs.ID}

	// 2. Check for conflicts before applying any operation.
	conflicts, err := detectConflicts(ctx, store, workspaceID, ops)
	if err != nil {
		return nil, err
	}
	if w, ok := e.concepts.(sqlterms.ConceptWriter); ok {
		deletes, err := detectDeleteConflicts(ctx, w, ops)
		if err != nil {
			return nil, err
		}
		conflicts = append(conflicts, deletes...)
	}
	if len(conflicts) > 0 {
		res.Conflicts = conflicts
		return res, fmt.Errorf("merge aborted with %d conflict(s): %w", len(conflicts), ErrMergeConflict)
	}

	live, liveOK := e.concepts.(terms.Terminology)
	if !liveOK && len(ops) > 0 {
		return res, errors.New("knowledge: workspace concept store is not writable (need terms.Terminology)")
	}

	if err := e.checkTermStatuses(ctx, ops); err != nil {
		if stale, ok := errors.AsType[*staleOpError](err); ok {
			res.Conflicts = []OpConflict{stale.conflict}
		}
		return res, err
	}

	// 3. Apply the checked operations in order.
	actor := mergeActor(cs)
	var events []MergeEvent
	for _, op := range ops {
		if err := applyTermsOp(ctx, live, op); err != nil {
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
			events = append(events, *ev)
		}
	}

	// Record one revision per touched concept.
	touched := touchedConceptIDs(ops)
	now := time.Now().UTC()
	for _, cid := range touched {
		snap, err := snapshotConcept(ctx, live, cid)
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

// checkTermStatuses replays edits on a private copy of each concept with a
// status-dependent edit. An earlier op in the draft may have created the
// term or changed its status. The live write repeats the check on every retry.
func (e *Engine) checkTermStatuses(ctx context.Context, ops []ChangeSetOp) error {
	var draft *terms.InMemoryStore
	seeded := make(map[string]bool)
	for _, op := range ops {
		if op.Op != OpTermStatus && op.Op != OpTermUpdate && op.Op != OpTermRemove {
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

// snapshotConcept builds the revision snapshot for a concept after a merge: the
// resulting concept plus its relations, or a tombstone when the change-set
// deleted it.
func snapshotConcept(ctx context.Context, tb terms.Terminology, conceptID string) (json.RawMessage, error) {
	snap := conceptSnapshot{ConceptID: conceptID}
	if tb == nil {
		snap.Deleted = true
		return json.Marshal(snap)
	}
	c, ok, err := tb.GetConcept(ctx, conceptID)
	if err != nil {
		return nil, err
	}
	if !ok {
		snap.Deleted = true
		return json.Marshal(snap)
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
// value slices).
func (e *Engine) loadOps(ctx context.Context, store Store, workspaceID, changesetID string) ([]ChangeSetOp, error) {
	ptrs, err := store.ListOps(ctx, workspaceID, changesetID)
	if err != nil {
		return nil, fmt.Errorf("list ops of change-set %q: %w", changesetID, err)
	}
	ops := make([]ChangeSetOp, 0, len(ptrs))
	for _, p := range ptrs {
		if p != nil {
			ops = append(ops, *p)
		}
	}
	return ops, nil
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
