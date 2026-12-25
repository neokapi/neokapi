package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// forbidsWord is a concept with one term that is not to be used.
func forbidsWord(id, text string, advisory bool) termtypes.Concept {
	return termtypes.Concept{ID: id, Advisory: advisory, Terms: []termtypes.Term{
		{Text: text, Locale: "en", Status: model.TermForbidden},
	}}
}

// A run sends no text with a forbidden word to the AI service. The texts beside
// it are drafted, a translation it has already stays, and an advisory rule holds
// nothing. Once the word is allowed again, the next run drafts the rest and
// nobody has to ask for it, though no text has an edge to a term that is gone.
func TestForbiddenWord_HoldsTheOriginalUntilItIsAllowed(t *testing.T) {
	h := newOutageHarness(t)
	ctx := t.Context()
	const ws = "ws-forbidden-word"
	p := h.projectIn("forbidden-word", ws)
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(ctx, forbidsWord("c-bravo", "Bravo", false)))
	require.NoError(t, tb.AddConcept(ctx, forbidsWord("c-one", "Alpha sentence number 1", false)))
	require.NoError(t, tb.AddConcept(ctx, forbidsWord("c-advice", "sentence", true)))
	h.s.wsStores = newWorkspaceStores()
	h.s.wsStores.termsFactory = func() terms.Store { return &testTermStore{tb} }
	g := platgraph.NewSQLGraphStore(h.db.Pool())
	require.NoError(t, g.EnsureGraph(ctx))
	h.s.GraphStore = g

	const kept = "Une phrase qui existe"
	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	var stored []*model.Block
	for _, sb := range blocks {
		if sb.Block.SourceText() == "Bravo sentence number 0" {
			sb.Block.SetTargetText(model.LocaleFrench, kept)
		}
		stored = append(stored, sb.Block)
	}
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, p, "main", "b.json", stored))

	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	est, err := jobs.EstimateConvergence(ctx, h.cs, nil, nil, h.s.sourceRules(proj), proj, "main")
	require.NoError(t, err)
	assert.Equal(t, 4, est.Source.Held, "three with Bravo and one more")

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	first := h.awaitView(p)
	assert.Equal(t, 4, first.BlockedOnSource, "the run holds what the estimate said")
	assert.Equal(t, 2, h.frenchTargets(p, "Alpha"))
	assert.Equal(t, 1, h.frenchTargets(p, "Bravo"), "the translation that was there stays")
	assert.Zero(t, theOutageFake.callsWith("Bravo"))
	assert.Zero(t, theOutageFake.callsWith("Alpha sentence number 1"))
	require.Eventually(t, func() bool { return h.leaseOf(p, "main") == "" }, 30*time.Second, 50*time.Millisecond)
	assert.Equal(t, []string{"b.json/fr"}, h.held(p, convergence.StallSourceNotReady))

	require.NoError(t, tb.DeleteConcept(ctx, "c-bravo"))
	require.NoError(t, tb.DeleteConcept(ctx, "c-one"))
	require.NoError(t, h.s.markTermsReach(platev.Event{
		ID: id.New(), Type: platev.EventTermsChanged, WorkspaceID: ws, Data: map[string]string{"concept_ids": "c-bravo,c-one"},
	}))
	h.awaitView(p, first.ID)
	h.awaitSettled(p)
	assert.Equal(t, 3, h.frenchTargets(p, "Alpha"))
	assert.Equal(t, 3, h.frenchTargets(p, "Bravo"))
	assert.Zero(t, theOutageFake.callsWith("Bravo sentence number 0"), "the text that had a translation is not drafted")
}

// A text whose rules cannot be read is not settled: one that was held stays
// held, and one nobody has judged waits for the next run.
func TestSettleSource_RulesThatCannotBeReadReleaseNothing(t *testing.T) {
	s, cs, tb := sourceWordsHarness(t)
	require.NoError(t, tb.AddConcept(t.Context(), forbidsWord("c-account", "account", false)))
	storeSourceItem(t, cs, "p", "a.json", srcBlk{"held", "Log in at the account page.", model.SourceStatusNew})
	assert.Equal(t, 1, settleWords(t, s).BlockedOnSource)

	storeSourceItem(t, cs, "p", "b.json", srcBlk{"new", "Open the account page.", model.SourceStatusNew})
	s.wsStores = newWorkspaceStores()
	s.wsStores.termsFactory = func() terms.Store { return &unreadableTerms{&testTermStore{tb}} }
	_, err := s.convergence.settleSource(t.Context(), "p", "main")
	require.ErrorIs(t, err, errTermsUnread)
	producible, held, err := s.convergence.gateItemsBySource(t.Context(), "p", "main", []string{"a.json", "b.json"})
	require.NoError(t, err)
	assert.Empty(t, producible)
	assert.Equal(t, []string{"a.json", "b.json"}, held)
}

// The hold goes when the word is corrected in the text, and comes when a rule is
// made for a word it uses. A voice pattern that fails holds as a word does. A
// voice that is bound and cannot be found holds nothing, and neither does any
// rule where the project translates without waiting.
func TestSettleSource_TheWordingRulesInForceHold(t *testing.T) {
	s, cs, tb := sourceWordsHarness(t)
	ctx := t.Context()
	storeSourceItem(t, cs, "p", "a.json",
		srcBlk{"one", "Log in at the account page.", model.SourceStatusNew},
		srcBlk{"two", "Simply open the page.", model.SourceStatusNew})
	assert.Zero(t, settleWords(t, s).BlockedOnSource)

	require.NoError(t, tb.AddConcept(ctx, forbidsWord("c-account", "account", false)))
	assert.Equal(t, 1, settleWords(t, s).BlockedOnSource, "the new rule")
	editStoredBlockSource(t, cs, "p", "one", "Log in at the profile page.")
	assert.Zero(t, settleWords(t, s).BlockedOnSource, "the corrected word")

	s.VoiceStore = &editorFakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{"plain": {
		ID: "plain", Name: "Plain", Style: coreprofile.StyleRules{ProhibitedPatterns: []coreprofile.Pattern{{Regex: `(?i)\bsimply\b`, Fails: true}}},
	}}}
	bind := func(props map[string]string) {
		proj, err := cs.GetProject(ctx, "p")
		require.NoError(t, err)
		proj.Properties = props
		require.NoError(t, cs.UpdateProject(ctx, proj))
	}
	bind(map[string]string{coreprofile.PropertyProfileID: "plain"})
	assert.Equal(t, 1, settleWords(t, s).BlockedOnSource, "the voice's pattern")
	bind(map[string]string{coreprofile.PropertyProfileID: "gone"})
	assert.Zero(t, settleWords(t, s).BlockedOnSource, "a voice that cannot be found says nothing about a text")
	bind(map[string]string{coreprofile.PropertyProfileID: "plain", platstore.TranslateAfterProperty: "none"})
	assert.Equal(t, settleResult{Level: model.TranslateAfterNone}, settleWords(t, s))
}

// sourceWordsHarness is sourceFirstHarness with project p in a workspace that
// has the terms store it returns.
func sourceWordsHarness(t *testing.T) (*Server, *sqlitestore.SQLiteStore, *terms.InMemoryStore) {
	t.Helper()
	s, cs, _ := sourceFirstHarness(t)
	require.NoError(t, cs.CreateProject(t.Context(), &platstore.Project{
		ID: "p", Name: "p", WorkspaceID: "ws-words", DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages: []model.LocaleID{model.LocaleFrench},
	}))
	tb := terms.NewInMemoryStore()
	s.wsStores = newWorkspaceStores()
	s.wsStores.termsFactory = func() terms.Store { return &testTermStore{tb} }
	return s, cs, tb
}

// settleWords settles project p's main stream.
func settleWords(t *testing.T, s *Server) settleResult {
	t.Helper()
	res, err := s.convergence.settleSource(t.Context(), "p", "main")
	require.NoError(t, err)
	return res
}

var errTermsUnread = errors.New("the terms are out of reach")

// unreadableTerms is a terms store whose concepts cannot be read.
type unreadableTerms struct{ *testTermStore }

func (*unreadableTerms) Concepts(context.Context) ([]termtypes.Concept, error) {
	return nil, errTermsUnread
}
