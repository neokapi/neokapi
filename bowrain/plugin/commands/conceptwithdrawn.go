package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// opDigest names a proposed operation by its type and payload. A push plans
// the same operation from the same edit, so an unchanged edit has the same
// digest on every push.
func opDigest(op apiclient.ChangeSetOpInput) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d:%s", len(op.Op), op.Op)
	_, _ = h.Write(op.Payload)
	return hex.EncodeToString(h.Sum(nil))
}

// changesetSource reads a change-set of the workspace.
type changesetSource interface {
	GetChangeset(ctx context.Context, id string) (*apiclient.ChangeSetDetail, error)
}

// maxSupersessions bounds how far withdrawnProposal follows a change-set
// to the one that replaced it.
const maxSupersessions = 16

// withdrawnProposal is the record of what the checkout proposed, brought up
// to what became of the change-set it last proposed in: when a reviewer
// abandoned it, or rejected it, its operations join Withdrawn. A missing
// change-set changes nothing.
func withdrawnProposal(ctx context.Context, client changesetSource, rec *bproject.TermsProposal) (*bproject.TermsProposal, error) {
	if rec == nil {
		return nil, nil
	}
	out := &bproject.TermsProposal{ChangesetID: rec.ChangesetID, Ops: slices.Clone(rec.Ops), Withdrawn: slices.Clone(rec.Withdrawn)}
	id := rec.ChangesetID
	for range maxSupersessions {
		if id == "" {
			return out, nil
		}
		cs, err := client.GetChangeset(ctx, id)
		if err != nil {
			var se *apiclient.StatusError
			if errors.As(err, &se) && se.StatusCode == http.StatusNotFound {
				return out, nil
			}
			return nil, fmt.Errorf("read change-set %s: %w", id, err)
		}
		switch {
		case cs.Status == "superseded" && cs.SupersededBy != "":
			id = cs.SupersededBy
			continue
		case cs.Status == "abandoned" || cs.Status == "draft" && rejected(cs.Reviews):
			for _, d := range out.Ops {
				if !slices.Contains(out.Withdrawn, d) {
					out.Withdrawn = append(out.Withdrawn, d)
				}
			}
			out.ChangesetID, out.Ops = "", nil
		}
		return out, nil
	}
	return out, nil
}

// rejected reports whether the latest review of a change-set rejects it.
func rejected(reviews []apiclient.ChangeSetReview) bool {
	latest := -1
	for i, r := range reviews {
		if latest < 0 || !r.CreatedAt.Before(reviews[latest].CreatedAt) {
			latest = i
		}
	}
	return latest >= 0 && reviews[latest].Verdict == "reject"
}

// leaveOutWithdrawn removes from the push's proposal each operation a
// reviewer declined, and keeps in rec.Withdrawn only those the checkout
// still plans: an edit made after the decision plans another operation,
// which the push proposes.
func leaveOutWithdrawn(edits *apiclient.TermsEdits, rec *bproject.TermsProposal) {
	if rec == nil || len(rec.Withdrawn) == 0 {
		return
	}
	if edits == nil || edits.Proposal == nil {
		rec.Withdrawn = nil
		return
	}
	var kept []apiclient.ChangeSetOpInput
	var still []string
	for _, op := range edits.Proposal.Ops {
		d := opDigest(op)
		if slices.Contains(rec.Withdrawn, d) {
			still = append(still, d)
			continue
		}
		kept = append(kept, op)
	}
	rec.Withdrawn = still
	edits.Proposal.Ops = kept
	if len(kept) == 0 {
		edits.Proposal = nil
	}
}

// proposalAfterPush is rec once the server confirmed a push of edits: the
// change-set it proposed in, and the operations it proposed.
func proposalAfterPush(rec *bproject.TermsProposal, edits *apiclient.TermsEdits, outcome *venue.PushTermsOutcome) *bproject.TermsProposal {
	out := &bproject.TermsProposal{}
	if rec != nil {
		out.Withdrawn = slices.Clone(rec.Withdrawn)
	}
	if outcome != nil && outcome.ChangesetID != "" && edits != nil && edits.Proposal != nil {
		out.ChangesetID = outcome.ChangesetID
		for _, op := range edits.Proposal.Ops {
			out.Ops = append(out.Ops, opDigest(op))
		}
	}
	if out.ChangesetID == "" && len(out.Withdrawn) == 0 {
		return nil
	}
	return out
}
