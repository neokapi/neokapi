package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host/reviewdeck"
	"github.com/neokapi/neokapi/terms"
)

// TestReviewDeck_FailsATranslationWhereADeriveFailsIt: the review deck and a
// convergence derive hold a translation to the same checks, the ones at its
// item's point. The same French target sits in two collections: the voice
// bound on one forbids a word in it, and the voice on the other forbids
// nothing. Each path fails the first and passes the second. A term rule the
// recipe then declares fails the second on both paths too.
func TestReviewDeck_FailsATranslationWhereADeriveFailsIt(t *testing.T) {
	ctx := t.Context()
	srv, cs, _ := newOriginTestServer(t)
	srv.wsStores.termsFactory = func() terms.Store {
		return &testTermStore{terms.NewInMemoryStore()}
	}
	proj := seedOriginProject(t, cs, "one-verdict")
	seedCheckStream(t, cs, proj.ID, "main")
	srv.VoiceStore = &editorFakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{
		"bp-strict": (&coreprofile.VoiceProfile{ID: "bp-strict", Name: "Strict"}).Carry("voice file",
			[]coreprofile.TermRule{{Term: "cheap", Replacement: "affordable"}}),
		"bp-open": {ID: "bp-open", Name: "Open"},
	}}
	const source = "the cheap software is ready"
	seedCheckPoint(t, cs, proj.ID, "strict-docs", "bp-strict", "strict.txt", source)
	seedCheckPoint(t, cs, proj.ID, "open-docs", "bp-open", "open.txt", source)

	assertOneVerdict(ctx, t, srv, proj, map[string]bool{"strict.txt": true, "open.txt": false})

	declared, err := coreprofile.RecipeTermRules{All: []coreprofile.TermRule{
		{Term: "software", Replacement: "programme"},
	}}.Encode()
	require.NoError(t, err)
	platstore.ApplyRecipeSettings(proj, venue.ProjectSettings{venue.SettingTermRules: declared})
	require.NoError(t, cs.UpdateProject(ctx, proj))

	assertOneVerdict(ctx, t, srv, proj, map[string]bool{"strict.txt": true, "open.txt": true})
}

// assertOneVerdict checks each item's one French translation on the derive's
// path and on the deck's, and wants both to give the verdict named.
func assertOneVerdict(ctx context.Context, t *testing.T, srv *Server, proj *platstore.Project, want map[string]bool) {
	t.Helper()
	const loc = model.LocaleID("fr")
	derive := srv.newPointChecks(ctx, proj, "main")
	deck := srv.newPointChecks(ctx, proj, "main")
	gate := testGate(t, srv, proj, proj.WorkspaceID, loc)
	policy := reviewdeck.DeckPolicy{}.WithDefaults()

	for item, wantFail := range want {
		stored, err := srv.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: "main", ItemName: item})
		require.NoError(t, err)
		require.Len(t, stored, 1)
		b := stored[0].Block

		derived := derive.verdict(ctx, item, b, loc).Failing != ""
		entry := platstore.ReviewDeckEntry{BlockID: b.ID, ItemName: item, Locale: string(loc)}
		facts := deckFactsFor(ctx, stored[0], entry, loc, deck.checks(ctx, item, loc), gate, nil, policy, deckPolicyKey(policy))

		assert.Equal(t, wantFail, derived, "the derive's verdict on %s", item)
		assert.Equal(t, derived, facts.Failing > 0,
			"the deck's verdict on %s matches the derive's (%d failing findings, rules %+v)", item, facts.Failing, facts.Rules)
	}
}
