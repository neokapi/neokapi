package termspush

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// proposalOrigin starts the origin of every push proposal.
const proposalOrigin = "kapi-push/concepts"

// Origin is the origin of the proposals one person pushes from one project.
func Origin(projectID, actor string) string {
	return proposalOrigin + "/" + projectID + "/" + actor
}

// IsOrigin reports an origin the server gives push proposals. No client may
// name one.
func IsOrigin(origin string) bool {
	return len(origin) > len(proposalOrigin) && origin[:len(proposalOrigin)+1] == proposalOrigin+"/"
}

// Propose puts the governed changes of a push in review as one change-set:
// those its context ledger leaves waiting (Params.Held) and those the client
// proposed. It runs after the push's ordinary changes are in the terms store,
// so a deletion is pinned to the concept as the push left it.
//
// The person's open proposal from the same project is replaced by one that
// holds its changes and the new ones, and a new change of the same term
// takes the older one's place. A change that an approved change-set already
// holds is not proposed twice, and neither is one a reviewer rejected, until
// it is a different change.
//
// The report names too what waits for a person and is in no change-set
// (admission.Held.Rules).
func Propose(ctx context.Context, st Stores, p Params, in *apiclient.TermsProposal, res *Result) error {
	if err := proposeOps(ctx, st, p, in, res); err != nil {
		return err
	}
	res.Outcome.Waiting = append(res.Outcome.Waiting, p.Held.Rules...)
	return nil
}

func proposeOps(ctx context.Context, st Stores, p Params, in *apiclient.TermsProposal, res *Result) error {
	var ops []knowledge.ChangeSetOp
	name, description := "Terms pushed for review", ""
	if in != nil {
		for _, o := range in.Ops {
			ops = append(ops, knowledge.ChangeSetOp{Op: knowledge.OpType(o.Op), Payload: o.Payload, BaseRev: o.BaseRev})
		}
		if in.Name != "" {
			name, description = in.Name, in.Description
		}
	}
	ops, err := knowledge.CombineOps(ops, p.Held.Ops)
	if err != nil || len(ops) == 0 {
		return err
	}
	if st.Knowledge == nil {
		return errors.New("terms: governed edits need the workspace's knowledge store, which is unavailable")
	}
	if p.WorkspaceID == "" {
		return errors.New("terms: governed edits need a workspace")
	}
	engine := knowledge.NewEngine(nil, st.Terms, st.Knowledge)
	return engine.InProposal(ctx, p.WorkspaceID, Origin(p.ProjectID, p.Actor), func(engine *knowledge.Engine, ks knowledge.Store) error {
		return propose(ctx, engine, ks, st, p, name, description, ops, res)
	})
}

func propose(ctx context.Context, engine *knowledge.Engine, ks knowledge.Store, st Stores, p Params, name, description string, ops []knowledge.ChangeSetOp, res *Result) error {
	origin := Origin(p.ProjectID, p.Actor)
	sets, err := ks.ListChangeSetsByOrigin(ctx, p.WorkspaceID, origin)
	if err != nil {
		return err
	}
	var open *knowledge.ChangeSet
	var openOps []knowledge.ChangeSetOp
	for _, cs := range sets {
		held, err := opsOf(ctx, ks, p.WorkspaceID, cs.ID)
		if err != nil {
			return err
		}
		switch cs.Status {
		case knowledge.ChangeSetInReview:
			open, openOps = cs, held
		case knowledge.ChangeSetApproved:
			var rest []knowledge.ChangeSetOp
			for _, op := range ops {
				if containsOp(held, op) {
					res.Outcome.Waiting = append(res.Outcome.Waiting, waitingTerm(op, cs.ID))
					res.Outcome.ChangesetID, res.Outcome.ChangesetUnchanged = cs.ID, true
					continue
				}
				rest = append(rest, op)
			}
			ops = rest
		case knowledge.ChangeSetDraft, knowledge.ChangeSetAbandoned, knowledge.ChangeSetSuperseded:
			rejected, err := wasRejected(ctx, ks, p.WorkspaceID, cs.ID)
			if err != nil {
				return err
			}
			if !rejected {
				continue
			}
			var rest []knowledge.ChangeSetOp
			for _, op := range ops {
				if containsOp(held, op) {
					res.Outcome.Declined = append(res.Outcome.Declined, waitingTerm(op, cs.ID))
					continue
				}
				rest = append(rest, op)
			}
			ops = rest
		}
	}
	if len(ops) == 0 {
		return nil
	}
	for i := range ops {
		// A deletion is of the concept as the push found it.
		if err := knowledge.PinDeleteRevision(ctx, st.Terms, &ops[i]); err != nil {
			return err
		}
	}
	all, err := knowledge.CombineOps(openOps, ops)
	if err != nil {
		return err
	}
	// A relation to a concept nobody is asked to review, because its creation
	// was declined, cannot take effect.
	all = withoutOrphans(all, p.Waits)
	if len(all) == 0 {
		return nil
	}
	held := knowledge.HeldOps{ProjectID: p.ProjectID, Ops: slices.Clone(p.Held.IDs)}
	if open != nil && open.Held != nil {
		held.Ops = append(held.Ops, open.Held.Ops...)
	}
	slices.Sort(held.Ops)
	held.Ops = slices.Compact(held.Ops)

	for _, op := range ops {
		if containsOp(all, op) {
			res.Outcome.Waiting = append(res.Outcome.Waiting, waitingTerm(op, ""))
		}
	}

	cs := &knowledge.ChangeSet{
		WorkspaceID: p.WorkspaceID, Name: name, Description: description,
		Status: knowledge.ChangeSetDraft, Origin: origin, CreatedBy: p.Actor, Held: &held,
	}
	if err := ks.CreateChangeSet(ctx, cs); err != nil {
		return fmt.Errorf("create change-set: %w", err)
	}
	stored := make([]*knowledge.ChangeSetOp, 0, len(all))
	for _, op := range all {
		op.WorkspaceID, op.ChangesetID, op.CreatedBy, op.Seq = p.WorkspaceID, cs.ID, p.Actor, 0
		if err := ks.AppendOp(ctx, &op); err != nil {
			return fmt.Errorf("append change-set operation %q: %w", op.Op, err)
		}
		stored = append(stored, &op)
	}
	submitted, err := engine.SubmitChangeSet(ctx, cs, stored)
	if err != nil {
		return fmt.Errorf("submit change-set: %w", err)
	}
	for i := range res.Outcome.Waiting {
		if res.Outcome.Waiting[i].ChangesetID == "" {
			res.Outcome.Waiting[i].ChangesetID = submitted.ID
		}
	}
	res.Outcome.ConceptsProposed = len(all)
	res.Outcome.ChangesetID = submitted.ID
	res.Outcome.ChangesetUnchanged = submitted.Unchanged
	res.Digest = knowledge.DigestChangeSet(cs.Name, stored)
	changeset := func(t knowledge.EventType) {
		res.Events = append(res.Events, knowledge.MergeEvent{
			Type: t, WorkspaceID: p.WorkspaceID, ChangesetID: cs.ID, Actor: p.Actor, OnBehalfOf: p.OnBehalfOf,
		})
	}
	if submitted.Unchanged {
		res.Events = append(res.Events, submitted.RetirementEvents(p.Actor, p.OnBehalfOf)...)
		return ks.SetChangeSetHeld(ctx, p.WorkspaceID, submitted.ID, held)
	}
	changeset(knowledge.EventChangeSetCreated)
	res.Events = append(res.Events, submitted.RetirementEvents(p.Actor, p.OnBehalfOf)...)
	changeset(knowledge.EventChangeSetSubmitted)
	res.Submitted = cs
	res.Governed, _ = knowledge.ChangeSetIsGoverned(all)
	return nil
}

// withoutOrphans drops each relation to a concept that is not in force and
// that ops do not create.
func withoutOrphans(ops []knowledge.ChangeSetOp, waits func(string) bool) []knowledge.ChangeSetOp {
	if waits == nil {
		return ops
	}
	created := map[string]bool{}
	for _, op := range ops {
		if op.Op == knowledge.OpConceptCreate {
			created[waitingTerm(op, "").ConceptID] = true
		}
	}
	return slices.DeleteFunc(ops, func(op knowledge.ChangeSetOp) bool {
		var body knowledge.RelationAddPayload
		if op.Op != knowledge.OpRelationAdd || json.Unmarshal(op.Payload, &body) != nil {
			return false
		}
		orphan := func(id string) bool { return waits(id) && !created[id] }
		return orphan(body.Relation.SourceID) || orphan(body.Relation.TargetID)
	})
}

func opsOf(ctx context.Context, ks knowledge.Store, workspaceID, id string) ([]knowledge.ChangeSetOp, error) {
	held, err := ks.ListOps(ctx, workspaceID, id)
	if err != nil {
		return nil, fmt.Errorf("read change-set %s: %w", id, err)
	}
	out := make([]knowledge.ChangeSetOp, 0, len(held))
	for _, op := range held {
		out = append(out, *op)
	}
	return out, nil
}

func wasRejected(ctx context.Context, ks knowledge.Store, workspaceID, id string) (bool, error) {
	reviews, err := ks.ListReviews(ctx, workspaceID, id)
	if err != nil {
		return false, fmt.Errorf("read the reviews of change-set %s: %w", id, err)
	}
	return slices.ContainsFunc(reviews, func(r *knowledge.ChangeSetReview) bool { return r.Verdict == knowledge.VerdictReject }), nil
}

// containsOp reports an op that makes the same change. A deletion is the same
// whichever version of the concept it was pinned to.
func containsOp(ops []knowledge.ChangeSetOp, op knowledge.ChangeSetOp) bool {
	return slices.ContainsFunc(ops, func(o knowledge.ChangeSetOp) bool { return knowledge.SameChange(o, op) })
}

// waitingTerm says what an op is about, for the push's report.
func waitingTerm(op knowledge.ChangeSetOp, changesetID string) venue.WaitingTerm {
	var body struct {
		ConceptID string `json:"concept_id"`
		Text      string `json:"text"`
		Term      struct {
			Text string `json:"text"`
		} `json:"term"`
		Concept struct {
			ID    string `json:"id"`
			Terms []struct {
				Text string `json:"text"`
			} `json:"terms"`
		} `json:"concept"`
	}
	out := venue.WaitingTerm{Change: string(op.Op), ChangesetID: changesetID}
	if json.Unmarshal(op.Payload, &body) != nil {
		return out
	}
	out.ConceptID, out.Term = body.ConceptID, body.Text
	if out.ConceptID == "" {
		out.ConceptID = body.Concept.ID
	}
	if out.Term == "" {
		out.Term = body.Term.Text
	}
	if out.Term == "" && len(body.Concept.Terms) > 0 {
		out.Term = body.Concept.Terms[0].Text
	}
	return out
}
