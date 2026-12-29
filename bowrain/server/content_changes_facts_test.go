package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// An agent's edit that changes a value lands, and the result has a finding with
// both values. What a person types is not compared, and neither is a
// translation.
func TestApplyChanges_ReportsAValueThatAnAgentChanged(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Check in takes 40 seconds.")
	b.SetTargetText("fr", "L'enregistrement prend 40 secondes.")
	pid, ids := seedReviewProject(t, cs, []*model.Block{b})
	bid := ids["Check in takes 40 seconds."]
	facts := func(res *change.Result) []string {
		var out []string
		for _, d := range res.Docs {
			for _, f := range d.Findings {
				if !f.Fails {
					out = append(out, f.Rule+" "+f.Message)
				}
			}
		}
		return out
	}
	source := func(text string) change.Set {
		return change.Set{Mode: change.ModePreview, Ops: []change.Op{setText(at("greetings.txt", bid, ""), sourceRev(t, cs, pid, bid), text)}}
	}

	svc, _, err := srv.mcpChangeService(t.Context(), "u1", "", pid, "main")
	require.NoError(t, err)
	agent := change.Actor{Kind: change.ActorAgent, Name: "claude"}
	res, err := svc.Apply(t.Context(), source("You check in within 30 seconds."), agent)
	require.NoError(t, err)
	require.Equal(t, change.SetPreviewed, res.Status, "%+v", res.Ops)
	assert.Equal(t, []string{`facts.number "40 seconds" is now "30 seconds"`}, facts(res))

	res, err = svc.Apply(t.Context(), change.Set{Mode: change.ModePreview, Ops: []change.Op{
		setText(at("greetings.txt", bid, "fr"), targetRev(t, cs, pid, bid, "fr"), "L'enregistrement prend 30 secondes.")}}, agent)
	require.NoError(t, err)
	require.Equal(t, change.SetPreviewed, res.Status, "%+v", res.Ops)
	assert.Empty(t, facts(res), "a translation is not compared")

	rec, typed := sendChanges(t, srv, pid, fullCaller, source("You check in within 30 seconds."))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, facts(&typed), "a person's own edit is not compared")
}
