//go:build e2e

package source

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	bowrainconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
)

// A checkout approves a source in a workspace whose policy blocks
// self-approval, and pushes it to the live server. The pusher wrote the
// wording, so the server does not accept the approval from them: it sends it
// for review. The pusher cannot accept it themselves. A decline reaches the
// checkout in the next push's report, which drops its approval record.
func TestSourceApprovalE2E_APushedApprovalIsSentForReviewAndADeclineRetiresIt(t *testing.T) {
	s := newE2ESession(t)
	resp := s.call(t, http.MethodPut, "/api/v1/"+s.ws+"/sod", `{"mode":"block"}`)
	require.Equal(t, http.StatusOK, resp.code, resp.body)
	c := s.checkout(t)
	approveSource(t, c, arbSource, "farewell")

	first := pushReport(t, s, c)
	require.NotNil(t, first.Governance)
	assert.Equal(t, []venue.ProposedApprovals{{Locale: "en-US", Count: 1}}, first.Governance.Proposed)
	assert.Empty(t, first.Governance.Refusals)
	assert.True(t, holdsSourceApproval(t, c, "farewell"), "the checkout keeps its approval while a reviewer decides")

	proposal := openApproval(t, s, "Goodbye now")
	assert.True(t, proposal.WroteSource, "the push wrote the wording it approves")

	resp = s.call(t, http.MethodPost, "/api/v1/"+s.ws+"/"+s.pid+"/source-proposals/"+proposal.ID+"/decide",
		`{"decision":"approve","source_revision":"`+proposal.SourceRevision+`"}`)
	assert.Equal(t, http.StatusForbidden, resp.code, "the proposer does not accept their own approval: %s", resp.body)

	resp = s.call(t, http.MethodPost, "/api/v1/"+s.ws+"/"+s.pid+"/source-proposals/"+proposal.ID+"/decide",
		`{"decision":"reject","reason":"not final"}`)
	require.Equal(t, http.StatusOK, resp.code, resp.body)

	second := pushReport(t, s, c)
	require.NotNil(t, second.Governance)
	assert.Empty(t, second.Governance.Proposed, "a declined approval is not sent for review again")
	require.Len(t, second.Governance.Units, 1)
	assert.Equal(t, venue.RefusedSourceApprovalDeclined, second.Governance.Units[0].Reason)
	assert.Equal(t, proposal.Unit, second.Governance.Units[0].Unit)
	assert.Equal(t, 1, second.VerdictsRetired)
	assert.False(t, holdsSourceApproval(t, c, "farewell"), "the checkout drops the declined approval")

	third, err := c.Push(context.Background(), bowrainconn.PushOptions{})
	require.NoError(t, err)
	s.settle(t, c, third.PushID)
	assert.Nil(t, third.Governance, "nothing is left to send")
}

// approveSource approves the source of key in doc on the checkout, through
// its change service.
func approveSource(t *testing.T, c *BowrainSourceConnector, doc, key string) {
	t.Helper()
	ctx := context.Background()
	svc, err := c.app.ChangeService(ctx, host.ChangeServiceOptions{Project: c.project.RecipePath(), SourceLocale: "en-US"})
	require.NoError(t, err)
	var read change.BlockRead
	_, err = svc.ReadEach(ctx, change.ReadRequest{Doc: doc}, func(_ *model.Block, r change.BlockRead) error {
		if r.Ref.Block == key {
			read = r
		}
		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, read.Rev, "the checkout holds %s", key)
	res, err := svc.Apply(ctx, change.Set{Ops: []change.Op{{
		Kind: change.KindDecide, At: read.Ref, IfMatch: read.Rev,
		Body: &change.Decide{Outcome: change.OutcomeEstablish},
	}}}, change.Actor{Kind: change.ActorPerson})
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	require.True(t, holdsSourceApproval(t, c, key))
}

// holdsSourceApproval reports whether the checkout's record approves the
// source of key.
func holdsSourceApproval(t *testing.T, c *BowrainSourceConnector, key string) bool {
	t.Helper()
	st, err := c.workingStore(context.Background())
	require.NoError(t, err)
	units, err := st.All(context.Background())
	require.NoError(t, err)
	for _, u := range units {
		if u.Unit == key && u.SourceStatus == model.SourceStatusEstablished {
			return true
		}
	}
	return false
}

// pushReport pushes the checkout and waits for the worker.
func pushReport(t *testing.T, s e2eSession, c *BowrainSourceConnector) *bowrainconn.PushResult {
	t.Helper()
	res, err := c.Push(context.Background(), bowrainconn.PushOptions{})
	require.NoError(t, err)
	s.settle(t, c, res.PushID)
	return res
}

type e2eProposal struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	Unit           string `json:"unit"`
	OriginalSource string `json:"original_source"`
	SourceRevision string `json:"source_revision"`
	WroteSource    bool   `json:"wrote_source"`
}

// openApproval is the server's open proposed approval of the source text.
func openApproval(t *testing.T, s e2eSession, text string) e2eProposal {
	t.Helper()
	resp := s.call(t, http.MethodGet, "/api/v1/"+s.ws+"/"+s.pid+"/source-proposals", "")
	require.Equal(t, http.StatusOK, resp.code, resp.body)
	var list struct {
		Proposals []e2eProposal `json:"proposals"`
	}
	require.NoError(t, json.Unmarshal([]byte(resp.body), &list))
	for _, p := range list.Proposals {
		if p.Kind == "approve" && p.OriginalSource == text {
			return p
		}
	}
	t.Fatalf("no open approval of %q among %s", text, resp.body)
	return e2eProposal{}
}
