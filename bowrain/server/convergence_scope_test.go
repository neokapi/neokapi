package server

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pushOf is the event a completed push of the named items on main publishes.
func pushOf(projectID string, items ...string) platev.Event {
	return platev.Event{
		ID: id.New(), Type: platev.EventPushCompleted, ProjectID: projectID, Source: "push",
		Data: map[string]string{"stream": "main", "items": strings.Join(items, ",")},
	}
}

// awaitView waits for a view of the project other than those in seen to end,
// and returns it.
func (h *outageHarness) awaitView(projectID string, seen ...string) *bstore.ConvergenceRun {
	h.t.Helper()
	var got *bstore.ConvergenceRun
	require.Eventually(h.t, func() bool {
		for _, r := range h.runsOf(projectID) {
			if r.State != bstore.ConvergenceRunRunning && !slices.Contains(seen, r.ID) {
				got = r
				return true
			}
		}
		return false
	}, 30*time.Second, 50*time.Millisecond)
	return got
}

// viewMessages returns the log messages of a view's events.
func (h *outageHarness) viewMessages(runID string) []string {
	h.t.Helper()
	_, payloads, err := h.runs.ListEvents(context.Background(), runID, 0)
	require.NoError(h.t, err)
	var out []string
	for _, p := range payloads {
		var ev convergence.Event
		require.NoError(h.t, json.Unmarshal(p, &ev))
		if ev.Message != "" {
			out = append(out, ev.Message)
		}
	}
	return out
}

// workLeft returns the project's needs-work rows on main, as item/locale.
func (h *outageHarness) workLeft(projectID string) []string {
	h.t.Helper()
	rows, err := h.db.QueryContext(context.Background(),
		`SELECT item, locale FROM convergence_work WHERE project_id = $1 AND stream = 'main' ORDER BY item, locale`, projectID)
	require.NoError(h.t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var item, locale string
		require.NoError(h.t, rows.Scan(&item, &locale))
		out = append(out, item+"/"+locale)
	}
	require.NoError(h.t, rows.Err())
	return out
}

// awaitSettled waits until the project's main stream has no needs-work rows
// and no view holds its lease: the last view has settled the set.
func (h *outageHarness) awaitSettled(projectID string) {
	h.t.Helper()
	require.Eventually(h.t, func() bool {
		return len(h.workLeft(projectID)) == 0 && h.leaseOf(projectID, "main") == ""
	}, 30*time.Second, 50*time.Millisecond, "work left: %v", h.workLeft(projectID))
}

// A push that changes one item settles, derives and drafts that item alone,
// once the stream has had a view that derived the whole of it.
func TestScope_AChangeToOneItemConvergesThatItemAlone(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("scoped")

	// The first push names both items. The stream has had no whole pass, so
	// the view derives the whole stream.
	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	first := h.awaitView(p)
	require.Equal(t, bstore.ConvergenceRunConverged, first.State)
	require.Equal(t, 3, h.frenchTargets(p, "Alpha"))
	require.Equal(t, 3, h.frenchTargets(p, "Bravo"))
	assert.Equal(t, 6, first.Standing[0].Units, "the first view derives the whole stream")
	// The view settles the needs-work set after it records its outcome.
	h.awaitSettled(p)
	due, err := h.runs.FullPassDue(ctx, p, "main", time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.False(t, due, "the whole pass is recorded")

	// b.json's middle block changes. Only its new wording reaches the AI
	// service.
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, p, "main", "b.json", []*model.Block{
		model.NewBlock("Bravo.0", "Bravo sentence number 0"),
		model.NewBlock("Bravo.1", "Bravo sentence rewritten"),
		model.NewBlock("Bravo.2", "Bravo sentence number 2"),
	}))
	before := theOutageFake.total()
	require.NoError(t, h.s.startOnPushRun(pushOf(p, "b.json"), "push"))
	second := h.awaitView(p, first.ID)

	assert.Equal(t, bstore.ConvergenceRunConverged, second.State)
	require.Len(t, second.Standing, 1)
	assert.Equal(t, 3, second.Standing[0].Units, "the view derives b.json alone")
	assert.Contains(t, h.viewMessages(second.ID), `Settled the source of 1 item(s) in this run, not the whole project: 3 block(s) checked, 0 below translate_after "written".`)
	assert.Positive(t, theOutageFake.callsWith("Bravo sentence rewritten"))
	assert.Equal(t, theOutageFake.callsWith("Bravo sentence rewritten"), theOutageFake.total()-before,
		"nothing but the changed block is sent to the AI service")
	assert.Equal(t, 3, h.frenchTargets(p, "Bravo"))
	h.awaitSettled(p) // the view cleared the row it answered

	var jobsForA int
	require.NoError(t, h.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM translation_jobs WHERE project_id = $1 AND item_name = 'a.json'`, p).Scan(&jobsForA))
	assert.Equal(t, 1, jobsForA, "a.json was drafted by the first view alone")
}

// A stream whose last whole pass is older than fullPassEvery gets one: the
// next view derives the whole stream, whatever its rows name.
func TestScope_AStaleStreamGetsAWholePass(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("stale")
	require.NoError(t, h.runs.RecordFullPass(ctx, p, "main", time.Now().Add(-fullPassEvery-time.Minute)))

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json"), "push"))
	view := h.awaitView(p)
	require.Equal(t, bstore.ConvergenceRunConverged, view.State)
	assert.Equal(t, 6, view.Standing[0].Units, "the whole stream")
	assert.Equal(t, 3, h.frenchTargets(p, "Bravo"), "b.json, which no mark named, is drafted")
}

// targetsIn counts the project's blocks on main that hold a target in the
// language.
func (h *outageHarness) targetsIn(projectID string, locale model.LocaleID) int {
	h.t.Helper()
	blocks, err := h.cs.GetBlocks(h.t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	require.NoError(h.t, err)
	n := 0
	for _, b := range blocks {
		if b.Block != nil && b.Block.HasTarget(locale) {
			n++
		}
	}
	return n
}

// Rows that name a language the project no longer targets choose no scope.
// The project moves from French to German after edits marked French work on
// both items: the next view derives the whole stream in German, and clears
// the French rows no derive will answer.
func TestScope_RowsOfARemovedLanguageDoNotScopeTheView(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("retarget")

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	first := h.awaitView(p)
	require.Equal(t, bstore.ConvergenceRunConverged, first.State)
	h.awaitSettled(p)

	// Edits to the French targets mark French work on each item, as the
	// change API does.
	require.NoError(t, h.runs.MarkWork(ctx, p, "main", []bstore.WorkMark{
		{Item: "a.json", Locale: "fr", Kind: bstore.WorkDraft, Read: true},
		{Item: "b.json", Locale: "fr", Kind: bstore.WorkDraft, Read: true},
	}))
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	proj.TargetLanguages = []model.LocaleID{model.LocaleGerman}
	require.NoError(t, h.cs.UpdateProject(ctx, proj))

	run, opened, err := h.s.convergence.StartRun(ctx, p, "main", "cli", nil)
	require.NoError(t, err)
	require.True(t, opened)
	view := h.await(run.ID)
	require.Equal(t, bstore.ConvergenceRunConverged, view.State)
	require.Len(t, view.Standing, 1)
	assert.Equal(t, 6, view.Standing[0].Units, "the view derives the whole stream in German")
	assert.Equal(t, 6, h.targetsIn(p, model.LocaleGerman), "every block is drafted in German")
	h.awaitSettled(p) // the French rows are cleared
}

// The rows a view answers, and the owed rows it writes, from its last derive.
func TestViewWork_Settle(t *testing.T) {
	row := func(item, locale string) bstore.WorkRow {
		return bstore.WorkRow{Item: item, Locale: locale, Kind: bstore.WorkDraft, State: bstore.WorkNeedsWork, Generation: 1}
	}
	view := func(full bool, rows ...bstore.WorkRow) *viewWork {
		vw := &viewWork{rows: map[workKey]bstore.WorkRow{}}
		for _, r := range rows {
			vw.rows[workKey{r.Item, r.Locale}] = r
		}
		vw.full = full
		return vw
	}
	items := func(rows []bstore.WorkRow) []string {
		var out []string
		for _, r := range rows {
			out = append(out, r.Item+"/"+r.Locale)
		}
		slices.Sort(out)
		return out
	}

	t.Run("some items", func(t *testing.T) {
		person := row("p.json", "fr")
		person.State = bstore.WorkNeedsPerson
		vw := view(false, row("a.json", "fr"), row("b.json", "fr"), row("c.json", ""), row("d.json", ""), person)
		vw.derivedAs(false, []string{"fr", "de"}, true,
			map[string]map[string]bool{"fr": {"a.json": true, "p.json": true}, "de": {"d.json": true}}, false)
		answered, owed := vw.settle()
		assert.Equal(t, []string{"b.json/fr", "c.json/"}, items(answered),
			"current rows go; owed rows and a person's work stay")
		assert.Equal(t, []string{"d.json/de"}, items(owed), "d.json is owed in German alone")
	})

	t.Run("some languages", func(t *testing.T) {
		vw := view(false, row("a.json", "fr"), row("a.json", "de"), row("c.json", ""))
		vw.derivedAs(false, []string{"fr"}, false, map[string]map[string]bool{}, false)
		answered, owed := vw.settle()
		assert.Equal(t, []string{"a.json/fr"}, items(answered), "rows in a language not derived stay")
		assert.Empty(t, owed)
	})

	t.Run("the whole stream", func(t *testing.T) {
		vw := view(true, row("", ""))
		vw.derivedAs(true, []string{"fr"}, true, map[string]map[string]bool{"fr": {"x.json": true}}, false)
		answered, owed := vw.settle()
		assert.Equal(t, []string{"/"}, items(answered), "the row naming every item is answered")
		assert.Equal(t, []string{"x.json/fr"}, items(owed), "by a row for each owed item")
	})

	t.Run("owed work no item names", func(t *testing.T) {
		vw := view(true, row("", ""), row("a.json", "fr"))
		vw.derivedAs(true, []string{"fr"}, true, map[string]map[string]bool{}, true)
		answered, owed := vw.settle()
		assert.Equal(t, []string{"a.json/fr"}, items(answered))
		assert.Equal(t, []string{"/"}, items(owed), "the stream stays whole")
	})

	t.Run("more owed work than a view derives by item", func(t *testing.T) {
		owedFr := map[string]bool{}
		for i := range maxScopeRows + 1 {
			owedFr[strings.Repeat("x", 1+i%7)+id.New()] = true
		}
		vw := view(true, row("", ""))
		vw.derivedAs(true, []string{"fr"}, true, map[string]map[string]bool{"fr": owedFr}, false)
		answered, owed := vw.settle()
		assert.Empty(t, answered)
		assert.Equal(t, []string{"/"}, items(owed))
	})

	t.Run("a derive of some items does not answer the whole stream", func(t *testing.T) {
		vw := view(false, row("", ""))
		vw.derivedAs(false, []string{"fr"}, true, map[string]map[string]bool{}, false)
		answered, _ := vw.settle()
		assert.Empty(t, answered)
	})
}

// A push to a manual project starts no view but marks the items it changed,
// so the next run a member starts derives those items alone and clears their
// rows.
func TestScope_AManualProjectsPushMarksWorkForTheNextRun(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("manual-marks")

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	first := h.awaitView(p)
	require.Equal(t, bstore.ConvergenceRunConverged, first.State)
	h.awaitSettled(p)
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	proj.ConvergePolicy = platstore.ConvergePolicyManual
	require.NoError(t, h.cs.UpdateProject(ctx, proj))

	require.NoError(t, h.cs.StoreBlocksForItem(ctx, p, "main", "b.json", []*model.Block{
		model.NewBlock("Bravo.0", "Bravo sentence number 0"),
		model.NewBlock("Bravo.1", "Bravo sentence rewritten"),
		model.NewBlock("Bravo.2", "Bravo sentence number 2"),
	}))
	push := pushOf(p, "b.json")
	require.NoError(t, h.s.startOnPushRun(push, "push"))
	assert.Equal(t, []string{"b.json/"}, h.workLeft(p), "the push marks the item it changed")
	assert.Equal(t, 1, h.runCount(p), "a manual project starts no view")
	require.NoError(t, h.s.startOnPushRun(push, "push"))
	assert.Equal(t, 1, h.runCount(p), "a redelivered push starts no view either")

	run, opened, err := h.s.convergence.StartRun(ctx, p, "main", "cli", nil)
	require.NoError(t, err)
	require.True(t, opened)
	view := h.await(run.ID)
	require.Equal(t, bstore.ConvergenceRunConverged, view.State)
	require.Len(t, view.Standing, 1)
	assert.Equal(t, 3, view.Standing[0].Units, "the run derives b.json alone")
	assert.Positive(t, theOutageFake.callsWith("Bravo sentence rewritten"))
	h.awaitSettled(p) // the run cleared the row it answered
}

// A run reports how many texts of a language are translated while its jobs
// work. The count is the dashboard's: a source-only collection is left
// out, and a view of some items counts those items.
func TestLocaleTranslatedBlocks_CountsWhatTheDashboardCounts(t *testing.T) {
	h := newOutageHarness(t)
	ctx := t.Context()
	cs := h.s.ContentStore
	p := h.project("translated-count")
	require.NoError(t, cs.CreateCollection(ctx, &platstore.Collection{ID: "notes", ProjectID: p, Name: "notes", Kind: platstore.CollectionUploaded,
		ConnectorConfig: map[string]string{platstore.CollectionConfigSourceOnly: "true"}}))
	add := func(item, collection string, translated, open int) {
		require.NoError(t, cs.StoreItem(ctx, p, "main", &platstore.Item{Name: item, Format: "json", CollectionID: collection}))
		blocks := make([]*model.Block, translated+open)
		for i := range blocks {
			blocks[i] = model.NewBlock(id.New(), "A sentence of "+item)
			if i < translated {
				blocks[i].SetTargetText("fr", "Une phrase")
			}
		}
		require.NoError(t, cs.StoreBlocksForItem(ctx, p, "main", item, blocks))
	}
	add("c.json", "", 3, 1)
	add("d.json", "", 2, 0)
	add("notes.json", "notes", 4, 0)
	proj, err := cs.GetProject(ctx, p)
	require.NoError(t, err)

	stats, err := editorGetDashboardStats(ctx, cs, proj, "main")
	require.NoError(t, err)
	assert.Equal(t, 5, localeByCode(t, stats.LocaleStats, "fr").TranslatedBlocks)
	translated, err := h.s.convergence.localeTranslatedBlocks(ctx, proj, "main", "fr")
	require.NoError(t, err)
	assert.Equal(t, 5, translated)

	some := withViewWork(ctx, &viewWork{rows: map[workKey]bstore.WorkRow{{"c.json", ""}: {Item: "c.json", Kind: bstore.WorkDraft}}})
	translated, err = h.s.convergence.localeTranslatedBlocks(some, proj, "main", "fr")
	require.NoError(t, err)
	assert.Equal(t, 3, translated)
}
