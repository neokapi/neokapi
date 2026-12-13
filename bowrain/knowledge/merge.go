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

// ErrMergeConflict is the sentinel wrapped by MergeChangeSet when one or more
// ops were authored against a concept revision that is no longer current. The
// returned *MergeResult carries the per-op conflicts; nothing was applied.
var ErrMergeConflict = errors.New("knowledge: change-set has stale-draft conflicts")

// The reasons a concept deletion conflicts.
const (
	deleteChanged         = "the concept changed after its deletion was proposed; review the change, then propose the deletion again"
	deleteNamesNoRevision = "the deletion does not say which version of the concept it was proposed against; propose it again"
	deleteAfterEdit       = "the change-set edits the concept and then deletes it; propose the deletion on its own"
)

// staleDeleteError is a concept deletion the store refused because the
// concept is no longer the one it was proposed against.
type staleDeleteError struct{ conflict OpConflict }

func (e *staleDeleteError) Error() string {
	return fmt.Sprintf("concept %s: %s", e.conflict.ConceptID, e.conflict.Reason)
}

func (e *staleDeleteError) Unwrap() error { return ErrMergeConflict }

// MergeEvent describes a domain event a merge (or a pilot stop) produced. The
// engine does not touch the platform event bus — it returns these descriptors
// so the server layer (P4) maps each onto a platform event (ID-minted,
// timestamped, fed to the audit chain, notifications, SSE, and desktop watch).
// Type is one of the knowledge-graph EventType constants in events.go.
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

// MergeChangeSet merges an approved (or ordinary draft) change-set into the
// workspace graph, recording a concept revision per touched
// concept and retiring the change-set's pilots.
//
// The flow is check-all-then-apply:
//
//  1. Gate. The change-set is classified (ChangeSetIsGoverned) and the
//     separation-of-duties merge gate (CanMerge) is enforced against its
//     reviews. A governed change-set that is not approved by someone other than
//     its author is refused with a clear error before anything is read further.
//  2. Conflict pass (read-only). Every op pinned to a base revision is compared
//     against the concept's current revision (CheckBaseRev). If any op is stale,
//     the merge aborts with the full conflict report and *no* writes — this is
//     what makes a stale draft conflict loudly instead of clobbering an
//     intervening edit (AD-021).
//  3. Apply pass. Concept/term/relation ops are applied to the workspace
//     terms in seq order via the shared applyTermsOp. One immutable ConceptRevision is recorded per
//     touched concept (snapshot, summary, actor, changeset_id).
//  4. Finalize. The change-set is marked merged (store.SetMergeResult) and its
//     pilot shadows are retired (StopPilot per pilot). The domain events that
//     should fire are returned for the caller to publish; the engine never
//     touches the event bus.
//
// Cross-store atomicity. The workspace terms and the knowledge store are two
// separate stores that share one PostgreSQL database
// but are written here without a single enclosing transaction. The conflict
// pre-check (step 2) makes stale-draft clobbering impossible, so the common
// failure mode — a draft racing a concurrent edit — is caught before any write.
// A mid-apply failure (step 3) is surfaced honestly: the returned error reports
// the failing op, and the returned *MergeResult records which ops were already
// applied (AppliedOps) so an operator can see the partial state. The change-set
// is left un-merged in that case (SetMergeResult is the last apply-pass step),
// so it can be re-driven once the cause is fixed.
//
// The merging actor is taken from cs.MergedBy when the caller pre-sets it to the
// authenticated merger, falling back to the change-set's author.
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

	// 2. Conflict pass — read-only, check all before applying any.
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

	// 3. Apply pass.
	actor := mergeActor(cs)
	live, liveOK := e.concepts.(terms.Terminology)
	if !liveOK && len(ops) > 0 {
		return res, errors.New("knowledge: workspace concept store is not writable (need terms.Terminology)")
	}

	var events []MergeEvent
	for _, op := range ops {
		if err := applyTermsOp(ctx, live, op); err != nil {
			// A deletion whose concept changed between the conflict pass
			// and its delete is the same conflict, found by the statement
			// that deletes.
			if stale, ok := errors.AsType[*staleDeleteError](err); ok {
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

// detectConflicts compares each base-pinned op against the concept's current
// revision, returning every stale op without applying anything. Ops with a zero
// BaseRev (not pinned) never conflict and are skipped without a store read.
// Relation ops carry no concept ID (conceptIDOf returns "") and are
// not pinned to a concept revision, so they are skipped too — checking them
// against LatestRev(ws, "") would always read revision 0 and spuriously flag any
// such op authored with a non-zero BaseRev.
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
