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
	bstore "github.com/neokapi/neokapi/bowrain/store"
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

// A project that was settled before the store recorded which wording a text was
// judged at is not held as a whole: a run judges its texts itself, with no push,
// and drafts them. The rows of b.json have no source revision either, as rows the
// store has not written since it began to keep one.
func TestSettleSource_AProjectSettledBeforeIsNotHeld(t *testing.T) {
	h := newOutageHarness(t)
	ctx := t.Context()
	p := h.project("settled-before")
	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	require.Equal(t, bstore.ConvergenceRunConverged, h.awaitView(p).State)
	h.awaitSettled(p)

	res, err := h.db.ExecContext(ctx, `UPDATE blocks SET properties = (properties::jsonb - $2)::text,
		source_revision = CASE WHEN item_name = 'b.json' THEN '' ELSE source_revision END WHERE project_id = $1`, p, platstore.PropSettledRevision)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 6, n)
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	proj.TargetLanguages = append(proj.TargetLanguages, model.LocaleGerman)
	require.NoError(t, h.cs.UpdateProject(ctx, proj))

	run := h.await(h.start(h.s, p).ID)
	assert.Equal(t, bstore.ConvergenceRunConverged, run.State, "%s %s %v", run.StallReason, run.Error, h.viewMessages(run.ID))
	assert.Zero(t, run.BlockedOnSource)
	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main"})
	require.NoError(t, err)
	require.Len(t, blocks, 6)
	for _, sb := range blocks {
		assert.True(t, sb.Block.HasTarget(model.LocaleGerman), sb.Block.SourceText())
		assert.True(t, platstore.SourceSettled(sb), "judged at the wording it has")
	}
}

// A run that cannot read the rules drafts nothing they have not judged. One that
// was held stays held, a new one waits, and so does one that was ready and has
// changed since: its old verdict says nothing about the words it has now. The next
// run that reads the rules lets go of what is fine.
func TestSettleSource_RulesThatCannotBeReadReleaseNothing(t *testing.T) {
	s, cs, tb := sourceWordsHarness(t)
	ctx := t.Context()
	require.NoError(t, tb.AddConcept(ctx, forbidsWord("c-account", "account", false)))
	storeSourceItem(t, cs, "p", "held.json", srcBlk{"held", "Log in at the account page.", model.SourceStatusNew})
	storeSourceItem(t, cs, "p", "ready.json", srcBlk{"ready", "Open the page.", model.SourceStatusNew})
	storeSourceItem(t, cs, "p", "changed.json", srcBlk{"changed", "Close the page.", model.SourceStatusNew})
	require.Equal(t, 1, settleWords(t, s).BlockedOnSource)

	editStoredBlockSource(t, cs, "p", "changed", "Close the account page.")
	storeSourceItem(t, cs, "p", "new.json", srcBlk{"new", "Print the page.", model.SourceStatusNew})
	readable := s.wsStores
	s.wsStores = newWorkspaceStores()
	s.wsStores.termsFactory = func() terms.Store { return &unreadableTerms{&testTermStore{tb}} }
	_, err := s.convergence.settleSource(ctx, "p", "main")
	require.ErrorIs(t, err, errTermsUnread)
	run := &bstore.ConvergenceRun{ID: "run-unread", ProjectID: "p", Stream: "main"}
	var said []string
	s.convergence.runSettleSource(ctx, run, convergence.NewEmitter(func(ev convergence.Event) { said = append(said, ev.Message) }), nil, true)
	assert.Contains(t, said[len(said)-1], "could not be checked")
	ready, held := gatedItems(t, s, "changed.json", "held.json", "new.json", "ready.json")
	assert.Equal(t, []string{"ready.json"}, ready)
	assert.Equal(t, []string{"changed.json", "held.json", "new.json"}, held)

	s.wsStores = readable
	settleWords(t, s)
	ready, held = gatedItems(t, s, "changed.json", "held.json", "new.json", "ready.json")
	assert.Equal(t, []string{"new.json", "ready.json"}, ready)
	assert.Equal(t, []string{"changed.json", "held.json"}, held, "the word it changed to is forbidden")
}

// The rules at one document's place cannot be read, and the others' can. Its
// text has changed since it was judged, so it waits, and the others go on.
func TestSettleSource_OnePlaceThatCannotBeReadHoldsItsOwnTexts(t *testing.T) {
	s, cs, _ := sourceWordsHarness(t)
	voices := &editorFakeVoiceStore{profiles: map[string]*coreprofile.VoiceProfile{"plain": {ID: "plain", Name: "Plain"}}}
	s.VoiceStore = voices
	seedCheckPoint(t, cs, "p", "bound", "plain", "bound.txt", "Open the page.")
	storeSourceItem(t, cs, "p", "free.json", srcBlk{"free", "Close the page.", model.SourceStatusNew})
	require.Zero(t, settleWords(t, s).BlockedOnSource)

	editStoredBlockSource(t, cs, "p", "b-bound", "Open the other page.")
	editStoredBlockSource(t, cs, "p", "free", "Close the other page.")
	s.VoiceStore = voiceOutOfReach{voices}
	assert.Equal(t, 1, settleWords(t, s).BlockedOnSource)
	ready, held := gatedItems(t, s, "bound.txt", "free.json")
	assert.Equal(t, []string{"free.json"}, ready)
	assert.Equal(t, []string{"bound.txt"}, held)

	s.VoiceStore = voices
	assert.Zero(t, settleWords(t, s).BlockedOnSource)
}

// gatedItems is how a run divides project p's documents: those it drafts, and
// those it holds.
func gatedItems(t *testing.T, s *Server, items ...string) (ready, held []string) {
	t.Helper()
	ready, held, err := s.convergence.gateItemsBySource(t.Context(), "p", "main", items)
	require.NoError(t, err)
	return ready, held
}

// voiceOutOfReach is a voice store whose voices cannot be read.
type voiceOutOfReach struct{ *editorFakeVoiceStore }

func (voiceOutOfReach) GetProfile(context.Context, string) (*coreprofile.VoiceProfile, error) {
	return nil, errors.New("the voices are out of reach")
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
