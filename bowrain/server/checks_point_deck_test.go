package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host/reviewdeck"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// TestReviewDeck_FailsATranslationWhereADeriveFailsIt: the review deck and a
// convergence derive hold a translation to the same checks, the ones at its
// item's point. The same French target sits in two collections: the voice
// bound on one forbids a word in its source, and the voice on the other
// forbids nothing. A word in the source counts against the source alone, so
// each path passes both. A term rule the recipe then declares fails both, and
// both paths say so.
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

	assertOneVerdict(ctx, t, srv, proj, map[string]bool{"strict.txt": false, "open.txt": false})
	checks, err := srv.newPointChecks(ctx, proj, "main").resolve(ctx, "strict.txt", proj.DefaultSourceLanguage)
	require.NoError(t, err)
	b := model.NewBlock("b", source)
	b.Translatable = true
	onSource, err := jobs.SourceFindings(ctx, b, checks)
	require.NoError(t, err)
	require.Len(t, onSource, 1, "the word is a finding on the source")
	assert.True(t, onSource[0].Fails)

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

// A translation that breaks a rule that only reports is one to read closer, with
// the rule in the counts and its message on the card. One that breaks a rule
// that fails needs the desk.
func TestReviewDeck_ARuleThatOnlyReports(t *testing.T) {
	for name, tc := range map[string]struct {
		status   model.TermStatus
		advisory bool
		group    reviewdeck.DeckGroup
		failing  int
		standing platstore.TermCompliance
		note     string
	}{
		"a forbidden word": {model.TermForbidden, false, reviewdeck.DeckDesk, 1, platstore.TermComplianceViolation, "uses a term the terms store rejects, or misses one it requires"},
		"an advisory word": {model.TermForbidden, true, reviewdeck.DeckCloser, 0, platstore.TermComplianceCompliant, `"dings" is not to be used in nb; use "duppeditt"`},
		"a retired term":   {model.TermDeprecated, false, reviewdeck.DeckCloser, 0, platstore.TermComplianceCompliant, `"dings" is retired in nb; use "duppeditt"`},
	} {
		t.Run(name, func(t *testing.T) {
			tb := terms.NewInMemoryStore()
			require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-dings", Advisory: tc.advisory, Terms: []termtypes.Term{
				{Text: "gadget", Locale: "en", Status: model.TermPreferred},
				{Text: "duppeditt", Locale: "nb", Status: model.TermPreferred},
				{Text: "dings", Locale: "nb", Status: tc.status},
			}}))
			b := model.NewBlock("b1", "The key is a chip.")
			b.Translatable = true
			b.SetTargetText("nb", "Nøkkelen er en dings.")
			policy := reviewdeck.DeckPolicy{}.WithDefaults()
			facts := deckFactsFor(t.Context(), &venue.StoredBlock{Block: b, ItemName: "a.txt"},
				platstore.ReviewDeckEntry{BlockID: "b1", ItemName: "a.txt", Locale: "nb"}, "nb",
				jobs.PointChecks{SourceLocale: "en", TargetLocale: "nb", Terms: tb}, nil, nil, policy, deckPolicyKey(policy))

			assert.Equal(t, string(tc.group), facts.Group)
			assert.Equal(t, 1, facts.Findings)
			assert.Equal(t, tc.failing, facts.Failing)
			assert.Equal(t, tc.standing, facts.TermCompliance)
			require.Len(t, facts.Rules, 1)
			assert.Equal(t, "dings", facts.Rules[0].Subject)
			assert.Equal(t, tc.failing > 0, facts.Rules[0].Fails)

			gate := newTermGate("en", termSnapshot{terms: tb})
			assert.Equal(t, []deckNote{{Kind: "term", Text: tc.note}}, (&Server{}).deckNotes(t.Context(), b, "a.txt", "nb", facts, gate, &platstore.Project{}, nil))
			assert.Equal(t, tc.failing == 0, blockApproveBlocker(t.Context(), b, "a.txt", "nb", gate) == approveBlockerNone,
				"a rule that only reports keeps no translation from automatic approval")
		})
	}
}
