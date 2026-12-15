package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/jobs"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// goneVoiceStore holds no profile, and answers as the platform's voice store
// does for an id it does not hold.
type goneVoiceStore struct{ coreprofile.Store }

func (goneVoiceStore) GetProfile(context.Context, string) (*coreprofile.VoiceProfile, error) {
	return nil, voicepg.ErrProfileNotFound
}

// A project whose voice binding names a profile the workspace no longer holds
// still takes edits, a translation's removal included. The checks at the point
// run without the voice and report the binding.
func TestApplyChanges_AnUnresolvedVoiceBindingDoesNotBlockAnEdit(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	srv.VoiceStore = goneVoiceStore{}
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
	assert.Contains(t, checks.VoiceUnresolved, `the project ("Z1pVh1Gp")`)

	found, err := jobs.VoiceFindings(t.Context(), b, checks)
	require.NoError(t, err)
	require.Len(t, found, 1, "the binding is reported where the voice findings are read")
	assert.Equal(t, jobs.VoiceUnresolvedCheck, found[0].Check)
	assert.False(t, found[0].Fails, "an unchecked voice says nothing about whether the content keeps to it")
	assert.False(t, jobs.FailsChecks(t.Context(), b, checks))

	rev := readTargetRevision(t, srv, pid, bid, "fr")
	rec, res := sendChanges(t, srv, pid, fullCaller, change.Set{Ops: []change.Op{{
		Kind: change.KindRemoveEdition, At: at("greetings.txt", bid, "fr"), IfMatch: rev, Body: &change.RemoveEdition{}}}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, change.SetApplied, res.Status)
	assert.False(t, getStoredBlock(t, cs, pid, bid).HasTarget("fr"))
}
