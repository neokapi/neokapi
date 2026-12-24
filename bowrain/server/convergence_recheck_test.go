package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// A change to the context marks the items it reaches with a check mark. The
// reconciler rechecks them with the checks at their point and no AI: an item
// that passes is cleared, and only the target that fails is drafted again.
func TestRecheck_OnlyTheFailingItemRedrafts(t *testing.T) {
	recheckOnlyTheFailingItem(t, "recheck", func(ctx context.Context, h *outageHarness, p string) {
		// The change reaches both items.
		h.s.convergence.markReach(ctx, []platgraph.ReachedItem{
			{ProjectID: p, Stream: "main", Item: "a.json"},
			{ProjectID: p, Stream: "main", Item: "b.json"},
		}, false)
	})
}

// A change to the voice or a decision marks every stream of the workspace's
// on-push projects. The whole-stream derive rechecks every item with no AI,
// and only the target that fails is drafted again.
func TestRecheck_AVoiceChangeRechecksTheWholeStream(t *testing.T) {
	recheckOnlyTheFailingItem(t, "voice-recheck", func(ctx context.Context, h *outageHarness, p string) {
		proj, err := h.cs.GetProject(ctx, p)
		require.NoError(t, err)
		h.s.convergence.markWorkspaceStreams(ctx, proj.WorkspaceID, "test")
	})
}

// A change to a project's voice binding through its properties names the
// setting in the project's recipe change, which marks the project's streams.
// The recheck then holds every item to the checks at its point.
func TestRecheck_AVoiceBindingChangeRechecksTheProject(t *testing.T) {
	recheckOnlyTheFailingItem(t, "binding-recheck", func(ctx context.Context, h *outageHarness, p string) {
		proj, err := h.cs.GetProject(ctx, p)
		require.NoError(t, err)
		change := platev.RecipeChange{
			Source:   "project",
			Settings: changedCheckSettings(nil, map[string]string{coreprofile.PropertyProfileID: "northsea"}),
		}
		require.NoError(t, h.s.markVoiceReach(platev.Event{
			ID: id.New(), Type: platev.EventRecipeChanged,
			WorkspaceID: proj.WorkspaceID, ProjectID: p, Data: change.Data(),
		}))
	})
}

func recheckOnlyTheFailingItem(t *testing.T, name string, change func(ctx context.Context, h *outageHarness, p string)) {
	t.Helper()
	h := newOutageHarness(t)
	ctx := context.Background()
	// A workspace of its own: a recheck acts only on a change that names one.
	p := h.projectIn(name, "ws-"+name)

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	first := h.awaitView(p)
	require.Equal(t, bstore.ConvergenceRunConverged, first.State)
	h.awaitSettled(p)

	// One of b.json's translations drops "Bravo", and the project then makes
	// "Bravo" a term that must stay as it is.
	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	var stored []*model.Block
	for _, sb := range blocks {
		if sb.Block.SourceText() == "Bravo sentence number 1" {
			sb.Block.SetTargetText(model.LocaleFrench, "Phrase numéro 1")
		}
		stored = append(stored, sb.Block)
	}
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, p, "main", "b.json", stored))
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	proj.Properties = map[string]string{"dnt_terms": "Bravo"}
	require.NoError(t, h.cs.UpdateProject(ctx, proj))

	var jobsBefore int
	require.NoError(t, h.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM translation_jobs WHERE project_id = $1`, p).Scan(&jobsBefore))
	callsBefore := theOutageFake.total()

	change(ctx, h, p)
	recheck := h.awaitView(p, first.ID)
	assert.Equal(t, triggerReconcile, recheck.Trigger)
	assert.Equal(t, bstore.ConvergenceRunConverged, recheck.State)
	h.awaitSettled(p)

	var jobs []string
	rows, err := h.db.QueryContext(ctx,
		`SELECT item_name FROM translation_jobs WHERE project_id = $1 ORDER BY created_at OFFSET $2`, p, jobsBefore)
	require.NoError(t, err)
	for rows.Next() {
		var item string
		require.NoError(t, rows.Scan(&item))
		jobs = append(jobs, item)
	}
	require.NoError(t, rows.Close())
	assert.Equal(t, []string{"b.json"}, jobs, "a.json passed its recheck and was not drafted")
	assert.Positive(t, theOutageFake.callsWith("Bravo sentence number 1"))
	assert.Equal(t, theOutageFake.callsWith("Bravo sentence number 1"), theOutageFake.total()-callsBefore,
		"only the failing translation is sent to the AI service")

	blocks, err = h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	for _, sb := range blocks {
		assert.Contains(t, sb.Block.TargetText(model.LocaleFrench), "Bravo", "every translation keeps the term")
	}
}

// The rows a recheck that fails turns into draft marks.
func TestViewWork_RecheckFailures(t *testing.T) {
	vw := &viewWork{rows: map[workKey]bstore.WorkRow{
		{"a.json", ""}:   {Item: "a.json", Kind: bstore.WorkCheck},
		{"b.json", "fr"}: {Item: "b.json", Locale: "fr", Kind: bstore.WorkCheck},
		{"c.json", "fr"}: {Item: "c.json", Locale: "fr", Kind: bstore.WorkDraft},
	}}
	got := vw.recheckFailures(map[string]map[string]int{
		"fr": {"a.json": 1, "b.json": 2, "c.json": 1, "d.json": 1},
		"de": {"a.json": 1, "b.json": 1},
	})
	assert.Equal(t, []bstore.WorkRow{
		{Item: "a.json", Locale: "de"}, {Item: "a.json", Locale: "fr"}, {Item: "b.json", Locale: "fr"},
	}, got, "a check mark of the item, in the language or in every language; a draft mark is left as it is")

	whole := &viewWork{rows: map[workKey]bstore.WorkRow{
		{"", "fr"}: {Locale: "fr", Kind: bstore.WorkCheck},
	}}
	assert.Equal(t, []bstore.WorkRow{{Item: "a.json", Locale: "fr"}},
		whole.recheckFailures(map[string]map[string]int{"fr": {"a.json": 1, "b.json": 0}, "de": {"a.json": 1}}),
		"a check mark of the whole stream covers each failing item in its language")
}

// The events that mark the workspace's streams for a recheck.
func TestChangesVoice(t *testing.T) {
	recorded := func(c platev.ContextChange) platev.Event {
		return platev.Event{Type: platev.EventContextRecorded, Data: c.Data()}
	}
	assert.True(t, changesVoice(platev.Event{Type: platev.EventVoiceProfileUpdated}))
	assert.True(t, changesVoice(platev.Event{Type: platev.EventVoiceRuleDemoted}))
	assert.True(t, changesVoice(recorded(platev.ContextChange{ItemKind: platev.ContextItemDecision})))
	assert.True(t, changesVoice(recorded(platev.ContextChange{ItemKind: platev.ContextItemVoiceRule})))
	assert.False(t, changesVoice(recorded(platev.ContextChange{ItemKind: platev.ContextItemTerm})),
		"a terms change is left to terms.changed")
	assert.False(t, changesVoice(recorded(platev.ContextChange{ItemKind: platev.ContextItemNote})))
	kept := platev.ContextCounts{platev.ContextItemTermRule: {platev.ContextOpKeep: 1, platev.ContextOpPropose: 1}}
	assert.True(t, changesVoice(recorded(platev.ContextChange{Counts: kept})))
	proposed := platev.ContextCounts{platev.ContextItemTermRule: {platev.ContextOpPropose: 1}}
	assert.False(t, changesVoice(recorded(platev.ContextChange{Counts: proposed})), "what waits for review changes no check")
	assert.False(t, changesVoice(platev.Event{Type: platev.EventPushCompleted}))

	recipe := func(c platev.RecipeChange) platev.Event {
		return platev.Event{Type: platev.EventRecipeChanged, Data: c.Data()}
	}
	assert.True(t, changesVoice(recipe(platev.RecipeChange{Settings: []platev.SettingChange{
		{Name: coreprofile.PropertyProfileID, Before: "", After: "northsea"},
	}})), "a voice binding")
	assert.True(t, changesVoice(recipe(platev.RecipeChange{Settings: []platev.SettingChange{
		{Name: platstore.TermRulesProperty, Before: "", After: "[]"},
	}})), "the recipe's term rules")
	assert.False(t, changesVoice(recipe(platev.RecipeChange{Settings: []platev.SettingChange{
		{Name: "translate_after", Before: "written", After: "none"},
	}})), "a setting no check reads")
	assert.False(t, changesVoice(recipe(platev.RecipeChange{Targets: &platev.TargetsChange{After: []string{"fr"}}})))
}

// The settings a properties update changed that the checks read, in a fixed
// order. A key left as it was, or one no check reads, is not named.
func TestChangedCheckSettings(t *testing.T) {
	before := map[string]string{coreprofile.PropertyProfileID: "a", platstore.TermRulesProperty: "x", "translate_after": "written"}
	after := map[string]string{
		coreprofile.PropertyProfileID: "b", platstore.TermRulesProperty: "x", "translate_after": "none",
		coreprofile.PropertyChannel: "app",
	}
	assert.Equal(t, []platev.SettingChange{
		{Name: coreprofile.PropertyProfileID, Before: "a", After: "b"},
		{Name: coreprofile.PropertyChannel, Before: "", After: "app"},
	}, changedCheckSettings(before, after))
	assert.Empty(t, changedCheckSettings(before, before))
}
