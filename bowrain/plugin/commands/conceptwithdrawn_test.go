package commands

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// changesets is a workspace's change-sets as GetChangeset answers them.
type changesets map[string]*apiclient.ChangeSetDetail

func (c changesets) GetChangeset(_ context.Context, id string) (*apiclient.ChangeSetDetail, error) {
	if cs, ok := c[id]; ok {
		return cs, nil
	}
	return nil, apiclient.NewStatusError("changeset", http.StatusNotFound, nil)
}

// forbidOp is the governed operation a push plans from forbidding text.
func forbidOp(t *testing.T, id, text string) apiclient.ChangeSetOpInput {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"concept_id": id, "term": map[string]string{"text": text, "locale": "en", "status": "forbidden"}})
	require.NoError(t, err)
	return apiclient.ChangeSetOpInput{Op: "term.add", Payload: raw}
}

// planned is a push's terms edits holding ops as its proposal.
func planned(ops ...apiclient.ChangeSetOpInput) *apiclient.TermsEdits {
	return &apiclient.TermsEdits{Proposal: &apiclient.TermsProposal{Name: "kapi push", Ops: ops}}
}

// pushAs runs one push's planning against the change-sets server holds, as
// conceptEdits and recordProposal do, and returns what the push proposed and
// the record it saves. proposedIn is the change-set the server answers with.
func pushAs(t *testing.T, server changesets, rec *bproject.TermsProposal, edits *apiclient.TermsEdits, proposedIn string) (*apiclient.TermsEdits, *bproject.TermsProposal) {
	t.Helper()
	rec, err := withdrawnProposal(t.Context(), server, rec)
	require.NoError(t, err)
	leaveOutWithdrawn(edits, rec)
	if edits.Empty() {
		edits = nil
	}
	var outcome *venue.PushTermsOutcome
	if edits != nil && edits.Proposal != nil {
		outcome = &venue.PushTermsOutcome{ChangesetID: proposedIn, ConceptsProposed: len(edits.Proposal.Ops)}
	}
	return edits, proposalAfterPush(rec, edits, outcome)
}

// A change-set a reviewer abandoned is not proposed again by a push with no
// change: the push carries no proposal, so no change-set opens. An edit made
// after the abandon is proposed, and only it.
func TestPushAfterAnAbandonProposesOnlyNewEdits(t *testing.T) {
	ban := forbidOp(t, "c-1", "banword")
	server := changesets{}

	sent, rec := pushAs(t, server, nil, planned(ban), "cs-1")
	require.NotNil(t, sent)
	require.Equal(t, "cs-1", rec.ChangesetID)

	server["cs-1"] = &apiclient.ChangeSetDetail{ID: "cs-1", Status: "in_review"}
	sent, rec = pushAs(t, server, rec, planned(ban), "cs-1")
	require.NotNil(t, sent, "while it is in review, a push proposes it as before")

	server["cs-1"].Status = "abandoned"
	sent, rec = pushAs(t, server, rec, planned(ban), "cs-2")
	assert.Nil(t, sent, "the abandoned edit is not proposed again")
	require.NotNil(t, rec)
	assert.Empty(t, rec.ChangesetID)
	assert.Len(t, rec.Withdrawn, 1)

	again, rec := pushAs(t, server, rec, planned(ban), "cs-2")
	assert.Nil(t, again, "nor on the push after that")

	other := forbidOp(t, "c-2", "otherword")
	sent, rec = pushAs(t, server, rec, planned(ban, other), "cs-3")
	require.NotNil(t, sent)
	assert.Equal(t, []apiclient.ChangeSetOpInput{other}, sent.Proposal.Ops, "only the edit made after the abandon")
	assert.Equal(t, "cs-3", rec.ChangesetID)

	// Once the checkout changes the declined edit, the record lets it go.
	changed := forbidOp(t, "c-1", "banwords")
	sent, rec = pushAs(t, server, rec, planned(changed, other), "cs-4")
	require.NotNil(t, sent)
	assert.Len(t, sent.Proposal.Ops, 2)
	assert.Empty(t, rec.Withdrawn)
}

// A change-set a reviewer rejected back to its author counts as declined; one
// that was replaced is followed to the change-set that replaced it.
func TestPushAfterARejectionFollowsWhatReplacedTheProposal(t *testing.T) {
	ban := forbidOp(t, "c-1", "banword")
	now := time.Now()
	server := changesets{
		"cs-1": {ChangeSet: apiclient.ChangeSet{ID: "cs-1", Status: "superseded", SupersededBy: "cs-2"}},
		"cs-2": {ChangeSet: apiclient.ChangeSet{ID: "cs-2", Status: "draft"}, Reviews: []apiclient.ChangeSetReview{
			{Verdict: "approve", CreatedAt: now.Add(-time.Hour)}, {Verdict: "reject", CreatedAt: now},
		}},
	}
	rec := &bproject.TermsProposal{ChangesetID: "cs-1", Ops: []string{opDigest(ban)}}
	sent, rec := pushAs(t, server, rec, planned(ban), "cs-3")
	assert.Nil(t, sent)
	assert.Equal(t, []string{opDigest(ban)}, rec.Withdrawn)

	// A change-set the server no longer holds declines nothing.
	gone := &bproject.TermsProposal{ChangesetID: "cs-9", Ops: []string{opDigest(ban)}}
	sent, _ = pushAs(t, server, gone, planned(ban), "cs-3")
	assert.NotNil(t, sent)
}
