package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/knowledge"
)

// proposeGovernedChange opens a change-set holding ops and submits it for review.
// A path that otherwise writes concepts directly uses it for a governed change,
// such as a concept created with its do-not-translate flag. Nothing the ops
// describe is written until a reviewer approves the change-set and it merges,
// and reviewers are summoned as for a change-set submitted through the API.
func (s *Server) proposeGovernedChange(ctx context.Context, wsSlug, wsID, actor, name string, ops []knowledge.ChangeSetOp) (*knowledge.ChangeSet, error) {
	if s.KnowledgeStore == nil {
		return nil, errKnowledgeUnavailable
	}
	if len(ops) == 0 {
		return nil, errors.New("a proposal needs at least one op")
	}
	for i := range ops {
		if err := knowledge.ValidateOp(ops[i]); err != nil {
			return nil, err
		}
		if err := s.pinDeleteRevision(ctx, wsSlug, &ops[i]); err != nil {
			return nil, err
		}
	}
	governed, err := knowledge.ChangeSetIsGoverned(ops)
	if err != nil {
		return nil, err
	}

	cs := &knowledge.ChangeSet{WorkspaceID: wsID, Name: name, Status: knowledge.ChangeSetDraft, CreatedBy: actor}
	if err := s.KnowledgeStore.CreateChangeSet(ctx, cs); err != nil {
		return nil, fmt.Errorf("open change-set: %w", err)
	}
	for _, op := range ops {
		op.WorkspaceID, op.ChangesetID, op.CreatedBy = wsID, cs.ID, actor
		if err := s.KnowledgeStore.AppendOp(ctx, &op); err != nil {
			return nil, fmt.Errorf("add op to change-set %s: %w", cs.ID, err)
		}
	}
	if err := s.KnowledgeStore.SetChangeSetStatus(ctx, wsID, cs.ID, knowledge.ChangeSetInReview); err != nil {
		return nil, fmt.Errorf("submit change-set %s: %w", cs.ID, err)
	}
	cs.Status = knowledge.ChangeSetInReview

	s.publishKnowledgeEventsIn(ctx, wsSlug, actor, []knowledge.MergeEvent{
		changesetEvent(knowledge.EventChangeSetCreated, wsID, cs.ID, actor),
		changesetEvent(knowledge.EventChangeSetSubmitted, wsID, cs.ID, actor),
	})
	s.summonChangeSetReviewersIn(context.WithoutCancel(ctx), wsSlug, s.ownOrigin(), cs, len(ops), governed)
	return cs, nil
}

// proposeConcept proposes a new concept in a change-set of its own with the name,
// and returns the change-set's id with the concept as it is proposed there. Where a
// change-set with that name is in review and adds the same concept, it is that one,
// and no second one is opened.
func (s *Server) proposeConcept(ctx context.Context, wsSlug, wsID, actor, name string, concept termtypes.Concept) (string, termtypes.Concept, error) {
	if s.KnowledgeStore == nil {
		return "", concept, errKnowledgeUnavailable
	}
	open, err := s.KnowledgeStore.ListChangeSets(ctx, wsID, knowledge.ChangeSetInReview)
	if err != nil {
		return "", concept, err
	}
	for _, cs := range open {
		if cs.Name != name {
			continue
		}
		ops, err := s.KnowledgeStore.ListOps(ctx, wsID, cs.ID)
		if err != nil {
			return "", concept, err
		}
		if len(ops) != 1 || ops[0].Op != knowledge.OpConceptCreate {
			continue
		}
		var there knowledge.ConceptCreatePayload
		if json.Unmarshal(ops[0].Payload, &there) != nil {
			continue
		}
		same := concept
		same.ID = there.Concept.ID
		if terms.SameConcept(same, there.Concept) {
			return cs.ID, there.Concept, nil
		}
	}
	op, err := conceptCreateOp(concept)
	if err != nil {
		return "", concept, err
	}
	cs, err := s.proposeGovernedChange(ctx, wsSlug, wsID, actor, name, []knowledge.ChangeSetOp{op})
	if err != nil {
		return "", concept, err
	}
	return cs.ID, concept, nil
}

// pinDeleteRevision records on a concept.delete op the revision of the
// concept it would delete (knowledge.PinDeleteRevision), read from the
// workspace's terms store.
func (s *Server) pinDeleteRevision(ctx context.Context, wsSlug string, op *knowledge.ChangeSetOp) error {
	if op.Op != knowledge.OpConceptDelete || s.wsStores == nil {
		return nil
	}
	tb, err := s.wsStores.getTerms(ctx, wsSlug)
	if err != nil {
		return err
	}
	return knowledge.PinDeleteRevision(ctx, tb, op)
}

// conceptCreateOp is the op that proposes creating concept.
func conceptCreateOp(concept termtypes.Concept) (knowledge.ChangeSetOp, error) {
	payload, err := json.Marshal(knowledge.ConceptCreatePayload{Concept: concept})
	if err != nil {
		return knowledge.ChangeSetOp{}, fmt.Errorf("encode concept %s: %w", concept.ID, err)
	}
	return knowledge.ChangeSetOp{Op: knowledge.OpConceptCreate, Payload: payload}, nil
}
