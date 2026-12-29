package contextnav

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/blockstore/sqlitestore"
	"github.com/neokapi/neokapi/core/kbf"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
)

func TestParseChanges(t *testing.T) {
	m, err := ParseMove("Docs=support/web")
	require.NoError(t, err)
	assert.Equal(t, Change{Kind: ChangeMove, Collection: "Docs", To: "support/web"}, m)
	v, err := ParseVoiceChange("defaults=pack:plain")
	require.NoError(t, err)
	assert.Equal(t, Change{Kind: ChangeVoice, Profile: DefaultsVoice, Voice: "pack:plain"}, v)
	r, err := ParseTermRule("berth = kaiplass")
	require.NoError(t, err)
	assert.Equal(t, Change{Kind: ChangeTermRule, Term: "berth", Replacement: "kaiplass"}, r)
	for _, bad := range []string{"", "Docs", "=x", "x="} {
		_, err := ParseMove(bad)
		require.Error(t, err, bad)
	}
	require.Error(t, Change{Kind: "rename"}.Validate())
}

func TestAddsTermRuleAt(t *testing.T) {
	c := Change{Kind: ChangeTermRule, Term: "a", Replacement: "b", Scope: "support", Locale: "nb-NO"}
	assert.True(t, c.AddsTermRuleAt("support", "nb_NO"), "locales compare canonically")
	assert.False(t, c.AddsTermRuleAt("app", "nb-NO"))
	assert.False(t, c.AddsTermRuleAt("support", "de"))
	assert.True(t, Change{Kind: ChangeTermRule}.AddsTermRuleAt("", "de"), "no scope and no language hold everywhere")
	assert.False(t, Change{Kind: ChangeMove}.AddsTermRuleAt("", "de"))
}

type fakeGovernance struct{ delta GovernanceDelta }

func (f fakeGovernance) ResolveChange(context.Context, Change, []DocumentRef) (*GovernanceDelta, error) {
	return &f.delta, nil
}

type fakeTallies struct{ t GoverningTallies }

func (f fakeTallies) GoverningTallies(context.Context) (GoverningTallies, error) { return f.t, nil }

// Impact grades each tally the way the staleness gate grades a record: a
// basis matching the fingerprint now goes stale when the change moves it, a
// basis matching neither is stale already, and an empty basis is unstamped.
// A file at a point of its own is graded at that point.
func TestImpactGradesTalliesAsTheGate(t *testing.T) {
	src := Sources{
		Venue: "the test",
		Governance: fakeGovernance{GovernanceDelta{
			Locales: []string{"nb"},
			Collections: []CollectionDelta{
				{Collection: "Docs", Fingerprints: map[string]FingerprintPair{"nb": {Before: "F", After: "G"}}},
				{Collection: "App", Fingerprints: map[string]FingerprintPair{"nb": {Before: "A", After: "A"}}},
			},
			Documents: map[string]map[string]FingerprintPair{"app/own.json": {"nb": {Before: "A", After: "H"}}},
		}},
		Approvals: fakeTallies{GoverningTallies{Drafts: true, Rows: []GoverningTally{
			{Collection: "Docs", Document: "docs/a.md", Locale: "nb", Basis: "F", Approvals: 3, Drafts: 2},
			{Collection: "Docs", Document: "docs/a.md", Locale: "nb", Basis: "OLD", Approvals: 1},
			{Collection: "Docs", Document: "docs/b.md", Locale: "nb", Basis: "", Approvals: 4},
			{Collection: "App", Document: "app/en.json", Locale: "nb", Basis: "A", Approvals: 5},
			{Collection: "App", Document: "app/own.json", Locale: "nb", Basis: "A", Approvals: 2},
		}}},
	}
	ans, err := Impact(t.Context(), src, Change{Kind: ChangeTermRule, Term: "x", Replacement: "y"})
	require.NoError(t, err)
	require.True(t, ans.Evaluated)
	require.Len(t, ans.Scopes, 2)
	app, docs := ans.Scopes[0], ans.Scopes[1]
	assert.Equal(t, "App", app.Collection)
	d := docs.Locales[0]
	assert.Equal(t, 3, d.WouldStale)
	assert.Equal(t, 2, *d.Drafts)
	assert.Equal(t, 1, d.AlreadyStale)
	assert.Equal(t, 4, d.Unstamped)
	a := app.Locales[0]
	assert.Equal(t, 7, a.Current)
	assert.Equal(t, 2, a.WouldStale, "the file at its own point moves; the rest of App does not")
	assert.True(t, app.Changed)
	assert.Equal(t, 5, ans.Totals.WouldStale)
	assert.Equal(t, 2, ans.Totals.Collections)
	assert.Contains(t, ans.Unavailable, "blocks and tokens: the test cannot count blocks.")
}

// An approval made before the words of a language beneath applied in the region
// is current. A change to such a word leaves it current, and a change to a word
// of the region makes it stale.
func TestImpactCountsAnApprovalWithoutTheWordsOfTheLanguageAsCurrent(t *testing.T) {
	for name, tc := range map[string]struct {
		change FingerprintPair
		stale  int
	}{
		"a word of the language": {PairOf(profile.Stamp{ContextFP: "F", OwnFP: "own"}, profile.Stamp{ContextFP: "G", OwnFP: "own"}), 1},
		"a word of the region":   {PairOf(profile.Stamp{ContextFP: "F", OwnFP: "own"}, profile.Stamp{ContextFP: "G", OwnFP: "own-2"}), 3},
	} {
		t.Run(name, func(t *testing.T) {
			ans, err := Impact(t.Context(), Sources{
				Governance: fakeGovernance{GovernanceDelta{Locales: []string{"fr-CA"}, Collections: []CollectionDelta{
					{Collection: "Docs", Fingerprints: map[string]FingerprintPair{"fr-CA": tc.change}},
				}}},
				Approvals: fakeTallies{GoverningTallies{Rows: []GoverningTally{
					{Collection: "Docs", Document: "docs/a.md", Locale: "fr-CA", Basis: "own", Approvals: 2},
					{Collection: "Docs", Document: "docs/a.md", Locale: "fr-CA", Basis: "F", Approvals: 1},
				}}},
			}, Change{Kind: ChangeTermRule, Term: "x", Replacement: "y"})
			require.NoError(t, err)
			got := ans.Scopes[0].Locales[0]
			assert.Equal(t, 3, got.Current)
			assert.Zero(t, got.AlreadyStale)
			assert.Equal(t, tc.stale, got.WouldStale)
			assert.Equal(t, FingerprintPair{Before: "F", After: "G"}, got.Fingerprint, "the answer has the two stamps in force")
		})
	}
}

// aRequestForEachDocument counts 1000 tokens for a document and one for a text.
type aRequestForEachDocument struct{ texts, documents map[string]bool }

func (c aRequestForEachDocument) Add(document string, b *model.Block) {
	c.documents[document], c.texts[b.ID] = true, true
}

func (c aRequestForEachDocument) Total() int { return 1000*len(c.documents) + len(c.texts) }

// Impact prices what goes stale with the counter of the venue, over as many
// texts as go stale, and with the source alone where the venue counts nothing.
func TestImpactPricesTheRequestsOfTheVenue(t *testing.T) {
	store, err := sqlitestore.New(filepath.Join(t.TempDir(), "blocks.db"))
	require.NoError(t, err)
	defer store.Close()
	sess, err := store.Begin(t.Context())
	require.NoError(t, err)
	for i := range 2 * impactSample {
		b := &blockstore.Block{ID: fmt.Sprint("b", i), Hash: fmt.Sprintf("h%03d", i), Translatable: true,
			Properties: kbf.BlockProperties{File: "docs/a.md"}}
		b.SetSourceRuns([]model.Run{{Text: &model.TextRun{Text: "Four tokens here"}}})
		require.NoError(t, sess.PutBlock("Docs", b))
	}
	require.NoError(t, sess.Commit())

	counted := func(collection, locale string) (DraftCounter, error) {
		assert.Equal(t, "Docs", collection)
		if locale != "nb" {
			return nil, nil
		}
		return aRequestForEachDocument{texts: map[string]bool{}, documents: map[string]bool{}}, nil
	}
	for name, tc := range map[string]struct {
		locale   string
		stale    int
		drafting bool
		want     int
	}{
		"a few texts":              {"nb", 4, true, 1004},
		"more texts than the read": {"nb", 150, true, 1650},
		"nothing stale":            {"nb", 0, true, 0},
		"a language without AI":    {"de", 4, true, 16},
		"a venue without a count":  {"nb", 4, false, 16},
	} {
		t.Run(name, func(t *testing.T) {
			src := Sources{
				Venue: "the test", Blocks: store,
				Governance: fakeGovernance{GovernanceDelta{Locales: []string{tc.locale}, Collections: []CollectionDelta{
					{Collection: "Docs", Fingerprints: map[string]FingerprintPair{tc.locale: {Before: "F", After: "G"}}},
				}}},
				Approvals: fakeTallies{GoverningTallies{Rows: []GoverningTally{
					{Collection: "Docs", Document: "docs/a.md", Locale: tc.locale, Basis: "F", Approvals: tc.stale},
				}}},
			}
			if tc.drafting {
				src.Drafting = func(_ context.Context, collection, locale string) (DraftCounter, error) {
					return counted(collection, locale)
				}
			}
			ans, err := Impact(t.Context(), src, Change{Kind: ChangeTermRule, Term: "x", Replacement: "y"})
			require.NoError(t, err)
			require.Len(t, ans.Scopes, 1)
			assert.Equal(t, 8*impactSample, ans.Scopes[0].SourceTokens, "the source of every text")
			assert.Equal(t, tc.want, ans.Scopes[0].Locales[0].TokenEstimate)
			assert.Equal(t, tc.want, ans.Totals.TokenEstimate)
		})
	}
}

func TestImpactOfAConstraintIsNotEvaluated(t *testing.T) {
	ans, err := Impact(t.Context(), Sources{}, Change{Kind: ChangeConstraint, Constraint: &ConstraintChange{Point: "a/b", Constraint: "max_length"}})
	require.NoError(t, err)
	assert.False(t, ans.Evaluated)
	assert.Equal(t, "impact cannot preview a constraint change. Existing constraints still apply when comparing governance", ans.Unsupported)
}
