package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// A translation is outdated once its source has changed. Whoever approves it
// says that it holds for the source as it is now, so it is outdated no longer.
func TestReadPassage_AnApprovalBringsATranslationUpToDate(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := plansProject(t, s, wsID)
	key := plansBlock(t, s, projID, "p-2").SourceID
	unit := func() passage.Unit {
		t.Helper()
		p := readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf(plansDoc, key, "fr"), Extent: passage.ExtentDocument})
		for _, u := range p.Units {
			if u.Ref.Block == key {
				require.NotNil(t, u.Edition)
				return u
			}
		}
		require.Fail(t, "the document has no text "+key)
		return passage.Unit{}
	}
	proj, err := s.ContentStore.GetProject(t.Context(), projID)
	require.NoError(t, err)
	// The page of a document and a read of its blocks say the same.
	french := func() passage.Text {
		t.Helper()
		e := *unit().Edition
		page, err := s.streamReadService(proj, "main").Read(t.Context(), change.ReadRequest{Doc: plansDoc, Blocks: []string{key}})
		require.NoError(t, err)
		assert.Equal(t, e.Stale, page.Blocks[0].Editions["fr"].Stale)
		return e
	}
	source := func() string { return unit().Source.Rev }
	send := func(user string, op change.Op) {
		t.Helper()
		rec, res := sendChanges(t, s, projID, changeCaller{user: user, perms: platauth.PermAll, ws: wsID}, change.Set{Ops: []change.Op{op}})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, change.SetApplied, res.Status, rec.Body.String())
	}
	standing := func() [2]bool { x := french(); return [2]bool{x.Waiting, x.Stale} }

	fr, en := at(plansDoc, key, "fr"), at(plansDoc, key, "")
	send("translator", setText(fr, french().Rev, "Rien ici."))
	assert.Equal(t, [2]bool{true, false}, standing(), "a new translation waits")
	send("reviewer", decide(fr, french().Rev, change.OutcomeEstablish))
	assert.Equal(t, [2]bool{false, false}, standing(), "approved")

	send("writer", setText(en, source(), "Nothing to see here."))
	assert.Equal(t, [2]bool{true, true}, standing(), "the approval was of the old source")
	again := decide(fr, french().Rev, change.OutcomeEstablish)
	again.Basis = source()
	send("reviewer", again)
	assert.Equal(t, [2]bool{false, false}, standing(), "approved again, for the new source")

	send("writer", setText(en, source(), "Nothing at all."))
	assert.Equal(t, [2]bool{true, true}, standing())
	send("reviewer", decide(fr, french().Rev, change.OutcomeReject))
	assert.Equal(t, [2]bool{false, true}, standing(), "a rejection says nothing about the new source, and ends the wait for a reviewer")
	send("translator", setText(fr, french().Rev, "Rien du tout."))
	assert.Equal(t, [2]bool{true, false}, standing(), "a translation of the new source")

	// A translation that comes in with a file records no source. The decision on
	// the earlier wording names an earlier one, and is not about it.
	send("reviewer", decide(fr, french().Rev, change.OutcomeEstablish))
	send("writer", setText(en, source(), "Nothing whatsoever."))
	b := plansBlock(t, s, projID, "p-2").Block
	require.True(t, b.SetDerivation(model.Variant("fr"), nil))
	require.NoError(t, s.ContentStore.StoreBlocks(t.Context(), projID, "main", []*model.Block{b}))
	assert.True(t, unit().Edition.Stale, "the wording approved for the earlier source")
	b.SetTargetText("fr", "Rien de rien.")
	require.NoError(t, s.ContentStore.StoreBlocks(t.Context(), projID, "main", []*model.Block{b}))
	assert.False(t, unit().Edition.Stale, "a wording nobody decided on")
}
