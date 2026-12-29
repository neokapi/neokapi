package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// The route and the agent tool both answer an edit that leaves out a link and
// bold with a finding for each, and the edit lands.
func TestApplyChanges_ReportsRemovedFormatting(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceRuns([]model.Run{
		model.TextR("Read the "),
		model.PcOpenR(model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: "<a>"}), model.TextR("guide"), model.PcCloseR(model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "</a>"}),
		model.TextR(" before you "),
		model.PcOpenR(model.PcOpenRun{ID: "2", Type: "fmt:bold", Data: "<b>"}), model.TextR("order"), model.PcCloseR(model.PcCloseRun{ID: "2", Type: "fmt:bold", Data: "</b>"}),
		model.TextR("."),
	})
	pid, ids := seedReviewProject(t, cs, []*model.Block{b})
	bid := ids["Read the guide before you order."]
	require.NotEmpty(t, bid)
	set := func(mode change.Mode) change.Set {
		return change.Set{Mode: mode, Ops: []change.Op{setText(at("greetings.txt", bid, ""), sourceRev(t, cs, pid, bid), "Read the guide before you order.")}}
	}
	want := []change.Finding{
		{Rule: change.RuleFormattingRemoved, Message: `hyperlink on "guide" is no longer in the text (<x id="1"/>)`},
		{Rule: change.RuleFormattingRemoved, Message: `bold on "order" is no longer in the text (<x id="2"/>)`},
	}

	svc, _, err := srv.mcpChangeService(t.Context(), "u1", "", pid, "main")
	require.NoError(t, err)
	res, err := svc.Apply(t.Context(), set(change.ModePreview), change.Actor{Kind: change.ActorAgent, Name: "claude"})
	require.NoError(t, err)
	require.Equal(t, change.SetPreviewed, res.Status, "%+v", res.Ops)
	assert.Equal(t, want, res.Ops[0].Findings)

	rec, typed := sendChanges(t, srv, pid, fullCaller, set(""))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, change.SetApplied, typed.Status, "%+v", typed.Ops)
	assert.Equal(t, want, typed.Ops[0].Findings)
}
