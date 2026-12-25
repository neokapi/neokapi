package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/id"
)

// ErrSubmitRefused wraps a status transition the store refused while a
// change-set was submitted: the draft, or an open change-set of its origin,
// was no longer in the state the submit needed. The REST route answers it
// with 409.
var ErrSubmitRefused = errors.New("change-set submit refused")

// SubmitResult is what submitting a change-set did.
type SubmitResult struct {
	// ID names the change-set in review: the one submitted, or, when
	// Unchanged, the author's open change-set of the same origin that already holds
	// the same ops.
	ID string
	// Unchanged reports that an open change-set of the same origin held the
	// same ops, so the submitted draft was abandoned and ID names that one.
	Unchanged bool
	// Superseded lists the open change-sets of the same origin that this one
	// replaced, in the order they were superseded.
	Superseded  []string
	retirements []MergeEvent
}

// RetirementEvents attributes the stopped pilots and superseded proposals to the submitter.
func (r SubmitResult) RetirementEvents(actor, onBehalfOf string) []MergeEvent {
	events := slices.Clone(r.retirements)
	for i := range events {
		events[i].Actor = actor
		events[i].OnBehalfOf = onBehalfOf
	}
	return events
}

// SubmitChangeSet moves the draft cs, holding ops, into review.
//
// A change-set that carries an origin is an automated proposal, and its author
// has one open proposal per origin. Their open change-set of the origin in
// review with the same ops makes the submit idempotent: the draft is abandoned
// and the open one is returned. Their other open change-sets of the origin are
// superseded by this one, so repeated pushes converge to a single reviewable
// change-set. What someone else proposed, or added ops to, stays open.
//
// The caller checks that cs is a non-empty draft, and publishes the events
// and summons that follow.
func SubmitChangeSet(ctx context.Context, st Store, cs *ChangeSet, ops []*ChangeSetOp) (SubmitResult, error) {
	return NewEngine(nil, nil, st).SubmitChangeSet(ctx, cs, ops)
}

// SubmitChangeSet retires replaced proposals and their pilots in the submission transaction.
func (e *Engine) SubmitChangeSet(ctx context.Context, cs *ChangeSet, ops []*ChangeSetOp) (SubmitResult, error) {
	var result SubmitResult
	err := e.withLockedProposal(ctx, e.store, cs.WorkspaceID, cs.ID, cs.Origin, func(engine *Engine, st Store, status ChangeSetStatus) error {
		if status != ChangeSetDraft {
			return fmt.Errorf("%w: change-set %q is %s", ErrSubmitRefused, cs.ID, status)
		}
		var err error
		result, err = engine.submitDraft(ctx, st, cs, ops)
		return err
	})
	if err != nil {
		return SubmitResult{ID: cs.ID}, err
	}
	return result, nil
}

func (e *Engine) submitDraft(ctx context.Context, st Store, cs *ChangeSet, ops []*ChangeSetOp) (SubmitResult, error) {
	res := SubmitResult{ID: cs.ID}
	if cs.Origin != "" {
		open, err := st.ListOpenChangeSetsByOrigin(ctx, cs.WorkspaceID, cs.Origin)
		if err != nil {
			return res, err
		}
		var replaced []*ChangeSet
		for _, prior := range open {
			if prior.ID == cs.ID {
				continue
			}
			priorOps, err := st.ListOps(ctx, cs.WorkspaceID, prior.ID)
			if err != nil {
				return res, err
			}
			if !replaces(cs, ops, prior, priorOps) {
				continue
			}
			if !res.Unchanged && prior.Status == ChangeSetInReview && SameOps(priorOps, ops) {
				res.ID, res.Unchanged = prior.ID, true
				continue
			}
			replaced = append(replaced, prior)
		}
		for _, prior := range replaced {
			events, err := e.SupersedeChangeSet(ctx, cs.WorkspaceID, st, *prior, res.ID)
			if err != nil {
				return res, fmt.Errorf("%w: %w", ErrSubmitRefused, err)
			}
			res.retirements = append(res.retirements, events...)
			res.retirements = append(res.retirements, MergeEvent{Type: EventChangeSetSuperseded, WorkspaceID: cs.WorkspaceID, ChangesetID: prior.ID})
			res.Superseded = append(res.Superseded, prior.ID)
		}
	}
	if res.Unchanged {
		events, err := e.AbandonChangeSet(ctx, cs.WorkspaceID, st, *cs)
		if err != nil {
			return res, fmt.Errorf("%w: %w", ErrSubmitRefused, err)
		}
		res.retirements = append(res.retirements, events...)
		return res, nil
	}
	if err := st.SetChangeSetStatus(ctx, cs.WorkspaceID, cs.ID, ChangeSetInReview); err != nil {
		return res, fmt.Errorf("%w: %w", ErrSubmitRefused, err)
	}
	return res, nil
}

// ChangeSetDigest is what an event about a change-set shows of it: its name,
// the number of its ops by op type, and who may read it.
type ChangeSetDigest struct {
	Name     string
	Ops      map[string]int
	Audience Audience
}

// DigestChangeSet counts a change-set's ops by op type.
func DigestChangeSet(name string, ops []*ChangeSetOp, audience Audience) *ChangeSetDigest {
	sum := &ChangeSetDigest{Name: name, Ops: map[string]int{}, Audience: audience}
	for _, op := range ops {
		if op != nil {
			sum.Ops[string(op.Op)]++
		}
	}
	return sum
}

// OneDecision marks the events of one act, such as a push of terms, as one decision
// and returns its id. The ones of a change-set are part of that one, and an event
// that names a decision keeps it. With no other event the id is empty.
func OneDecision(events []MergeEvent) string {
	decision := ""
	for i := range events {
		if events[i].ChangesetID != "" || events[i].DecisionID != "" {
			continue
		}
		if decision == "" {
			decision = id.New()
		}
		events[i].DecisionID = decision
	}
	return decision
}

// PlatformEvent is the platform event a knowledge event is published as. The
// data holds the address of the workspace (wsSlug), which a notification's link
// starts with, beside the ids the event names. fallbackActor
// attributes an event that names no actor, and summary, when set, adds the
// change-set's op counts, the project it is about, and its name where whoever
// reads the event may read the change-set (Audience.File), so the feed can show
// what the set holds.
func PlatformEvent(ev MergeEvent, source, wsSlug, fallbackActor string, summary *ChangeSetDigest, at time.Time) platev.Event {
	actor := ev.Actor
	if actor == "" {
		actor = fallbackActor
	}
	data := map[string]string{}
	put := func(k, v string) {
		if v != "" {
			data[k] = v
		}
	}
	put("workspace_slug", wsSlug)
	put("changeset_id", ev.ChangesetID)
	put("decision_id", ev.DecisionID)
	put("on_behalf_of", ev.OnBehalfOf)
	put("review_basis", string(ev.ReviewBasis))
	put("concept_id", ev.ConceptID)
	put("profile_id", ev.ProfileID)
	put("project_id", ev.ProjectID)
	put("stream", ev.Stream)
	if ev.NothingLeft {
		data["nothing_left"] = "true"
	}
	if ev.Change != nil {
		maps.Copy(data, ev.Change.Data())
	}
	if summary != nil {
		project, named := summary.Audience.File(ev.ProjectID)
		put("project_id", project)
		if named {
			put("changeset_name", summary.Name)
		}
		if len(summary.Ops) > 0 {
			if raw, err := json.Marshal(summary.Ops); err == nil {
				data["changeset_ops"] = string(raw)
			}
		}
	}
	resType, resID := EventResource(ev)
	return platev.Event{
		ID:           id.New(),
		Type:         ev.Type,
		Source:       source,
		WorkspaceID:  ev.WorkspaceID,
		Actor:        actor,
		Data:         data,
		ResourceType: resType,
		ResourceID:   resID,
		Timestamp:    at,
	}
}

// EventResource maps a knowledge event to the audit resource (type, ID) that
// best identifies what it touched.
func EventResource(ev MergeEvent) (resourceType, resourceID string) {
	switch {
	case ev.ConceptID != "":
		return "concept", ev.ConceptID
	case ev.ChangesetID != "":
		return "changeset", ev.ChangesetID
	case ev.ProfileID != "":
		return "voice_profile", ev.ProfileID
	default:
		return "", ""
	}
}
