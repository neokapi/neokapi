package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// A project whose voice binding names a profile the workspace does not hold
// still takes edits, a save and a translation's removal alike. The checks at
// the point run without the voice, report the binding as a failing finding,
// and each response carries it.
func TestApplyChanges_AnUnresolvedVoiceBindingDoesNotBlockAnEdit(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	vs, err := voicepg.NewPostgresVoiceStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	srv.VoiceStore = vs
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Hello")
	b.SetTargetText("fr", "Bonjour")
	pid, ids := seedReviewProject(t, cs, []*model.Block{b})
	bid := ids["Hello"]

	proj, err := cs.GetProject(t.Context(), pid)
	require.NoError(t, err)
	if proj.Properties == nil {
		proj.Properties = map[string]string{}
	}
	proj.Properties[coreprofile.PropertyProfileID] = "Z1pVh1Gp"
	require.NoError(t, cs.UpdateProject(t.Context(), proj))

	checks, err := srv.checksAtPoint(t.Context(), pid, "main", "greetings.txt", proj.WorkspaceID, "acme", "fr")
	require.NoError(t, err, "a binding the workspace does not hold is not an operational failure")
	assert.Nil(t, checks.Voice)
	assert.Contains(t, checks.VoiceUnresolved, `"Z1pVh1Gp" bound at the project`)

	found, err := jobs.VoiceFindings(t.Context(), b, checks)
	require.NoError(t, err)
	require.Len(t, found, 1, "the binding is reported where the voice findings are read")
	assert.Equal(t, jobs.VoiceUnresolvedCheck, found[0].Check)
	assert.True(t, found[0].Fails, "content not judged against the voice bound for it does not pass")
	assert.True(t, jobs.FailsChecks(t.Context(), b, checks))
	assert.False(t, jobs.Redraftable(t.Context(), b, checks), "no draft changes a binding")

	carriesTheBinding := func(res change.Result) {
		t.Helper()
		require.NotEmpty(t, res.Docs)
		var rules []string
		for _, f := range res.Docs[0].Findings {
			rules = append(rules, f.Rule)
			if f.Rule == jobs.VoiceUnresolvedCheck+".voice" {
				assert.True(t, f.Fails)
				assert.Contains(t, f.Message, "Z1pVh1Gp")
				return
			}
		}
		t.Fatalf("the response does not carry the unresolved binding; findings: %v", rules)
	}

	rev := readTargetRevision(t, srv, pid, bid, "fr")
	rec, res := sendChanges(t, srv, pid, fullCaller, change.Set{Ops: []change.Op{
		setText(at("greetings.txt", bid, "fr"), rev, "Bonjour à tous")}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, change.SetApplied, res.Status)
	carriesTheBinding(res)
	assert.Equal(t, "Bonjour à tous", getStoredBlock(t, cs, pid, bid).TargetText("fr"))

	rev = readTargetRevision(t, srv, pid, bid, "fr")
	rec, res = sendChanges(t, srv, pid, fullCaller, change.Set{Ops: []change.Op{{
		Kind: change.KindRemoveEdition, At: at("greetings.txt", bid, "fr"), IfMatch: rev, Body: &change.RemoveEdition{}}}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, change.SetApplied, res.Status)
	carriesTheBinding(res)
	assert.False(t, getStoredBlock(t, cs, pid, bid).HasTarget("fr"))
}
