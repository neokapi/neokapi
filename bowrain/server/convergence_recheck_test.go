package server

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
)

// A change to the context marks the items it reaches with a check mark. The
// reconciler rechecks them with the checks at their point and no AI: an item
// that passes is cleared, and only the target that fails is drafted again.
func TestRecheck_OnlyTheFailingItemRedrafts(t *testing.T) {
	recheckOnlyTheFailingItem(t, "recheck", func(ctx context.Context, h *outageHarness, p string) {
		// The change reaches both items.
		h.s.convergence.markReach(ctx, []reachedItems{{streamKey: streamKey{p, "main"}, items: []string{"a.json", "b.json"}}}, nil)
	})
}

// A change to the voice or a decision marks every stream of the workspace's
// on-push projects. The whole-stream derive rechecks every item with no AI,
// and only the target that fails is drafted again. The decision then says how many
// translations were checked for it, and which one was drafted again and waits.
func TestRecheck_AVoiceChangeRechecksTheWholeStream(t *testing.T) {
	h, p := recheckOnlyTheFailingItem(t, "voice-recheck", func(ctx context.Context, h *outageHarness, p string) {
		proj, err := h.cs.GetProject(ctx, p)
		require.NoError(t, err)
		h.s.convergence.markWorkspaceStreams(ctx, proj.WorkspaceID, "test", bstore.Decision{ID: "the-voice", Everything: true, At: time.Now()})
	})
	ctx := t.Context()
	scope := []bstore.LedToScope{{ProjectID: p, Stream: "main", Reviews: []string{"fr"}}}
	led, err := h.s.ConvergenceRunStore.WhatDecisionsLedTo(ctx, scope, []string{"the-voice"})
	require.NoError(t, err)
	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main"})
	require.NoError(t, err)
	assert.Equal(t, bstore.LedTo{Checked: len(blocks), Drafted: 1, Waiting: 1}, led["the-voice"])
	texts, _, err := h.s.ConvergenceRunStore.TextsOfDecision(ctx, scope, "the-voice", bstore.LedToDrafted, 10, 0)
	require.NoError(t, err)
	require.Len(t, texts, 1)
	for _, sb := range blocks {
		if sb.Block.ID == texts[0].BlockID {
			assert.Equal(t, "Bravo sentence number 1", sb.Block.SourceText())
		}
	}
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

func recheckOnlyTheFailingItem(t *testing.T, name string, change func(ctx context.Context, h *outageHarness, p string)) (*outageHarness, string) {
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
	return h, p
}

// A change set publishes each term it changed and then that it merged. The burst is
// one decision, about the terms it changed. An edit of its own is another, and one
// that names no term is about every text.
func TestTermsChange_NamesTheDecisionsBehindIt(t *testing.T) {
	s, _ := newTestServer(t)
	r := &termsGraphRefresher{s: s, wake: make(chan struct{}, 1), workspaces: map[string]string{}, concepts: map[string]map[string]bool{},
		slugs: map[string]struct{}{}, decisions: map[string]map[string]*bstore.Decision{}}
	at := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	for _, ev := range []platev.Event{
		{ID: "e1", Type: knowledge.EventConceptUpdated, Data: map[string]string{"concept_id": "use", "changeset_id": "cs1"}},
		{ID: "e2", Type: knowledge.EventConceptUpdated, Data: map[string]string{"concept_id": "cart", "changeset_id": "cs1"}},
		{ID: "e3", Type: knowledge.EventChangeSetMerged, Data: map[string]string{"changeset_id": "cs1", "ops": "2"}},
		{ID: "e4", Type: knowledge.EventConceptUpdated, Data: map[string]string{"concept_id": "use"}},
		{ID: "e5", Type: knowledge.EventChangeSetMerged, Data: map[string]string{"changeset_id": "cs2", "ops": "1"}},
		{ID: "e6", Type: knowledge.EventConceptCreated, Data: map[string]string{"concept_id": "plan", "decision_id": "kept"}},
		{ID: "e7", Type: knowledge.EventConceptCreated, Data: map[string]string{"concept_id": "trip", "decision_id": "kept"}},
	} {
		ev.WorkspaceID, ev.Timestamp = "ws1", at
		require.NoError(t, r.hear(ev))
	}
	told := make(chan platev.Event, 1)
	s.EventBus.Subscribe(platev.EventTermsChanged, func(ev platev.Event) { told <- ev })
	s.publishTermsChanged("ws1", "", r.concepts["ws1"], r.decisions["ws1"])
	var got []bstore.Decision
	require.NoError(t, json.Unmarshal([]byte((<-told).Data["decisions"]), &got))
	assert.ElementsMatch(t, []bstore.Decision{
		{ID: "cs1", Concepts: []string{"use", "cart"}, At: at}, {ID: "e4", Concepts: []string{"use"}, At: at}, {ID: "cs2", Everything: true, At: at},
		{ID: "kept", Concepts: []string{"plan", "trip"}, At: at},
	}, got)
}

// A view counts a checked translation for each decision it answers, and one that
// fails for the last decision that made it fail. A decision about terms answers
// for the texts that use them, and one about the voice for every text it marks.
func TestViewDecisions_Note(t *testing.T) {
	text := func(item, id, key string) *venue.StoredBlock {
		b := model.NewBlock(id, "Send the web hook")
		b.SetTargetText("fr", "Envoyer")
		return &venue.StoredBlock{Block: b, ItemName: item, ContentHash: key}
	}
	decision := func(id string, at int64, items string, uses map[string][]string, concepts ...string) *viewDecision {
		return &viewDecision{ID: id, At: time.Unix(at, 0), Concepts: concepts, Everything: len(concepts) == 0,
			items: map[string]bool{items: true}, uses: uses, counted: map[workKey]bool{}, now: map[workKey]bool{}, run: bstore.DecisionRun{Decision: id}}
	}
	voice := decision("voice", 1, "a.md", nil)
	hook := decision("hook", 2, "a.md", map[string][]string{"k1": {""}, "k2": {"fr"}, "k3": {"de"}}, "c-hook")
	again := decision("again", 3, "", map[string][]string{"k1": {""}}, "c-hook", "c-other")
	led := &viewDecisions{}
	led.add([]*viewDecision{hook, voice, again})

	broken := jobs.PointVerdict{Failing: "Terminology", TermRule: platstore.RuleTally{ConceptID: "c-hook", Fails: true}}
	worded := jobs.PointVerdict{Failing: "Voice", Findings: []check.Finding{{Fails: true, Metadata: map[string]string{"concept_id": "c-hook"}}}}
	other := jobs.PointVerdict{Failing: "Placeholders"}
	led.note(text("a.md", "one", "k1"), "fr", broken, true)
	led.note(text("a.md", "two", "k2"), "fr", worded, false)
	led.note(text("a.md", "three", "k3"), "fr", other, false)
	led.note(text("a.md", "four", "k3"), "fr", other, true)
	led.note(text("b.md", "five", "k1"), "fr", jobs.PointVerdict{}, false)
	led.note(text("a.md", "six", "k1"), "de", broken, true)

	failed := func(d *viewDecision) (ids []string) {
		for _, r := range d.failed {
			ids = append(ids, r.BlockID)
		}
		return ids
	}
	assert.Equal(t, 2, again.run.Checked, "one and five")
	assert.Equal(t, 3, hook.run.Checked, "one, two and five")
	assert.Equal(t, 4, voice.run.Checked, "every text of a.md; one with no translation is not checked")
	assert.Equal(t, []string{"one"}, failed(again), "the last decision about the term has it")
	assert.Equal(t, []string{"two"}, failed(hook))
	assert.Equal(t, []string{"four"}, failed(voice), "a voice answers for what is drafted again")

	advised := jobs.PointVerdict{Failing: "Placeholders", TermRule: platstore.RuleTally{ConceptID: "c-hook"}}
	assert.True(t, hook.madeFail(broken, false))
	assert.False(t, hook.madeFail(advised, false), "a term that only reports made nothing fail")

	// The next derive of the view does not count the same document twice.
	led.endDerive()
	led.note(text("a.md", "one", "k1"), "fr", jobs.PointVerdict{}, false)
	assert.Equal(t, 2, again.run.Checked)
}

// Somebody decides faster than a view runs. The view counts for the latest
// maxDecisions, and says of the others that they were checked with later ones.
func TestRecheck_CountsForTheLatestDecisions(t *testing.T) {
	ctx := t.Context()
	h := newOutageHarness(t)
	p := h.project("many")
	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	first := h.awaitView(p)
	require.Equal(t, bstore.ConvergenceRunConverged, first.State)
	h.awaitSettled(p)

	at := time.Now()
	var made []bstore.Decision
	var ids []string
	for i := range maxDecisions + 5 {
		made = append(made, bstore.Decision{ID: fmt.Sprintf("d%02d", i), Everything: true, At: at.Add(time.Duration(i) * time.Second)})
		ids = append(ids, made[i].ID)
	}
	h.s.convergence.markReach(ctx, []reachedItems{{streamKey: streamKey{p, "main"}, items: []string{"a.json"}}}, made)
	h.awaitView(p, first.ID)
	h.awaitSettled(p)

	led, err := h.runs.WhatDecisionsLedTo(ctx, []bstore.LedToScope{{ProjectID: p, Stream: "main"}}, ids)
	require.NoError(t, err)
	assert.Len(t, led, len(ids))
	for i, id := range ids {
		assert.Equal(t, i < 5, led[id].Uncounted, id)
		assert.Equal(t, i >= 5, led[id].Checked > 0, id)
	}
	left, err := h.runs.DecisionsToCheck(ctx, p, "main", ids)
	require.NoError(t, err)
	assert.Empty(t, left)

	// A change to the terms names them itself, and the marks only the latest.
	named := latestDecisions(slices.Clone(made))
	require.Len(t, named, len(made))
	assert.Equal(t, "d24", named[0].ID)
	assert.NotContains(t, decisionIDs(named), "d04")
	for i := range named {
		named[i].ID, named[i].At = "again-"+named[i].ID, named[i].At.Add(time.Hour)
		ids[i] = named[i].ID
	}
	seen := []string{}
	for _, r := range h.runsOf(p) {
		seen = append(seen, r.ID)
	}
	h.s.convergence.markReach(ctx, []reachedItems{{streamKey: streamKey{p, "main"}, items: []string{"a.json"}}}, named)
	h.awaitView(p, seen...)
	h.awaitSettled(p)
	led, err = h.runs.WhatDecisionsLedTo(ctx, []bstore.LedToScope{{ProjectID: p, Stream: "main"}}, ids)
	require.NoError(t, err)
	assert.Equal(t, bstore.LedTo{Uncounted: true}, led["again-d04"])
	assert.Positive(t, led["again-d05"].Checked)

	// One that comes while the view runs takes the place of the earliest.
	l := &viewDecisions{}
	for i := range maxDecisions + 1 {
		l.add([]*viewDecision{{Decision: made[i]}})
	}
	assert.Equal(t, []string{"d00"}, l.uncounted)
	assert.Equal(t, "d20", l.open[0].ID)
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
