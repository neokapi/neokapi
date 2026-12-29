package server

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// dashboardHarness is an estimateHarness whose six texts are all translated into
// French, one of them with its own text, and whose main stream has a decision. It
// has a second collection, Help, without a file.
type dashboardHarness struct{ *estimateHarness }

func newDashboardHarness(t *testing.T) *dashboardHarness {
	t.Helper()
	h := &dashboardHarness{newEstimateHarness(t)}
	for _, item := range []struct{ name, word string }{{"a.json", "Alpha"}, {"b.json", "Bravo"}} {
		for i := range 3 {
			source := fmt.Sprintf("%s sentence number %d", item.word, i)
			b := h.block(item.name, source)
			b.SetTargetText("fr", fmt.Sprintf("Une phrase %s, la %d", item.word, i))
			if item.word == "Alpha" && i == 0 {
				b.SetTargetText("fr", source)
			}
			h.write(b)
		}
	}
	h.decide("Alpha.1", venue.ReviewStateApproved, model.TargetStatusEstablished)
	require.NoError(t, h.cs.CreateCollection(t.Context(), &platstore.Collection{ProjectID: h.p, Name: "Help"}))
	return h
}

func (h *dashboardHarness) decide(unit, verdict string, status model.TargetStatus) {
	h.t.Helper()
	_, err := h.cs.UpsertUnitDecisions(h.t.Context(), h.p, "main", []venue.UnitDecision{{
		ItemName: "a.json", Unit: unit, Variant: "fr", Status: string(status),
		ReviewState: verdict, DecidedBy: "ada@bowrain.test", Updated: "2026-12-01T10:00:00Z",
	}})
	require.NoError(h.t, err)
}

// dashboard returns the counts as a request on s gets them.
func (h *dashboardHarness) dashboard(s *Server) *platstore.TranslationDashboardStats {
	h.t.Helper()
	stats, err := s.shipDashboardStats(h.t.Context(), h.proj(), "", h.ws)
	require.NoError(h.t, err)
	return stats
}

// counted counts the dashboard anew, on a server that keeps nothing.
func (h *dashboardHarness) counted() *platstore.TranslationDashboardStats {
	h.t.Helper()
	stats, err := h.another().shipStats(h.t.Context(), h.proj(), "main", h.ws)
	require.NoError(h.t, err)
	return stats
}

func (h *dashboardHarness) setProject(change func(p *platstore.Project)) {
	h.t.Helper()
	p := h.proj()
	if p.Properties == nil {
		p.Properties = map[string]string{}
	}
	change(p)
	require.NoError(h.t, h.cs.UpdateProject(h.t.Context(), p))
}

func (h *dashboardHarness) defaultCollection() *platstore.Collection {
	h.t.Helper()
	c, err := h.cs.GetDefaultCollection(h.t.Context(), h.p)
	require.NoError(h.t, err)
	return c
}

// dashboardChange is something that happens between two requests for the counts.
type dashboardChange struct {
	// numbers is true for one that changes the numbers of this project, and
	// stays for one after which the server goes on with the counts it has.
	numbers, stays bool
	change         func(t *testing.T, h *dashboardHarness)
}

// dashboardChanges are the changes of what the counts of a dashboard are made
// from, and of what they are not made from. No test announces one: the server
// that keeps the counts finds each in the database.
func dashboardChanges() map[string]dashboardChange {
	// The changes of an estimate reach the same tables.
	asEstimate := func(name string) func(*testing.T, *dashboardHarness) {
		c, ok := estimateChanges[name]
		if !ok {
			panic("no change " + name)
		}
		return func(t *testing.T, h *dashboardHarness) { c.change(t, h.estimateHarness) }
	}
	return map[string]dashboardChange{
		// Texts and files.
		"a push of a new text":          {numbers: true, change: asEstimate("a push of a new text")},
		"a push that removes a text":    {numbers: true, change: asEstimate("a push that removes a text")},
		"a push that removes a file":    {numbers: true, change: asEstimate("a push that removes a file")},
		"a push that retires a file":    {numbers: true, change: asEstimate("a push that retires a file")},
		"an original edited in the app": {numbers: true, change: asEstimate("an original edited in the app")},
		"a file in another collection": {numbers: true, change: func(_ *testing.T, h *dashboardHarness) {
			h.exec(`UPDATE items SET collection_id = (SELECT id FROM collections WHERE project_id = $1 AND name = 'Help')
				WHERE project_id = $1 AND name = 'b.json'`, h.p)
		}},

		// Translations.
		"a translation is written": {numbers: true, change: func(_ *testing.T, h *dashboardHarness) {
			h.translate("Alpha sentence number 0") // it had its original's text
		}},
		"a translation is removed": {numbers: true, change: func(_ *testing.T, h *dashboardHarness) {
			h.exec(`DELETE FROM translations WHERE project_id = $1 AND block_id = (SELECT id FROM blocks WHERE project_id = $1 AND source_id = 'Bravo.1')`, h.p)
		}},
		"a translation is emptied": {numbers: true, change: func(_ *testing.T, h *dashboardHarness) {
			b := h.block("b.json", "Bravo sentence number 1")
			b.SetTargetText("fr", "")
			h.write(b)
		}},

		// Decisions.
		"a translation is approved": {numbers: true, change: func(_ *testing.T, h *dashboardHarness) {
			b := h.block("a.json", "Alpha sentence number 2")
			b.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusEstablished))
			h.write(b)
			h.decide("Alpha.2", venue.ReviewStateApproved, model.TargetStatusEstablished)
		}},
		"a translation is rejected": {numbers: true, change: func(_ *testing.T, h *dashboardHarness) {
			h.decide("Alpha.2", venue.ReviewStateRejected, model.TargetStatusDraft)
		}},

		// Rules: terms, the voice and kapi.yaml.
		"a term that a translation must have": {numbers: true, change: func(t *testing.T, h *dashboardHarness) {
			require.NoError(t, h.terms().AddConcept(t.Context(), frenchFor("c-sentence", "sentence", "texte")))
		}},
		"a term changes": {numbers: true, change: func(t *testing.T, h *dashboardHarness) {
			tb := h.terms().(*sqlterms.PostgresStore)
			_, err := tb.UpdateConcept(t.Context(), frenchFor("c-word", "Bravo", "Bravissimo"), "", conceptRevision(t, tb, "c-word"))
			require.NoError(t, err)
		}},
		"a term is removed": {numbers: true, change: func(t *testing.T, h *dashboardHarness) {
			tb := h.terms().(*sqlterms.PostgresStore)
			require.NoError(t, tb.DeleteConceptAt(t.Context(), "c-word", conceptRevision(t, tb, "c-word")))
		}},
		"a new rule in the voice":         {numbers: true, change: asEstimate("a new rule in the voice")},
		"another voice for the workspace": {numbers: true, change: asEstimate("another voice for the workspace")},
		"another voice for the project": {numbers: true, change: func(_ *testing.T, h *dashboardHarness) {
			h.setProject(func(p *platstore.Project) { p.Properties[coreprofile.PropertyProfileID] = "strict" })
		}},
		"another voice for the stream": {numbers: true, change: func(t *testing.T, h *dashboardHarness) {
			st, err := h.cs.GetStream(t.Context(), h.p, "main")
			require.NoError(t, err)
			st.Properties = map[string]string{coreprofile.PropertyProfileID: "strict"}
			require.NoError(t, h.cs.UpdateStream(t.Context(), st))
		}},
		"another voice for a collection": {numbers: true, change: func(t *testing.T, h *dashboardHarness) {
			c := h.defaultCollection()
			c.ConnectorConfig = map[string]string{coreprofile.PropertyProfileID: "strict"}
			require.NoError(t, h.cs.UpdateCollection(t.Context(), c))
		}},
		"a rule in kapi.yaml": {numbers: true, change: func(t *testing.T, h *dashboardHarness) {
			rules, err := coreprofile.RecipeTermRules{ByLocale: map[string][]coreprofile.TermRule{"fr": {{Term: "sentence", Replacement: "texte"}}}}.Encode()
			require.NoError(t, err)
			h.setProject(func(p *platstore.Project) { p.Properties[platstore.TermRulesProperty] = rules })
		}},
		"a text that is never translated": {numbers: true, change: func(_ *testing.T, h *dashboardHarness) {
			h.setProject(func(p *platstore.Project) { p.Properties["dnt_terms"] = "Alpha sentence number 0" })
		}},
		"another governance document": {change: asEstimate("another governance document")},

		// Settings and languages.
		"a new language": {numbers: true, change: asEstimate("a new language")},
		"a language is removed": {numbers: true, change: func(_ *testing.T, h *dashboardHarness) {
			h.setProject(func(p *platstore.Project) { p.TargetLanguages = nil })
		}},
		"another gate in the settings": {change: asEstimate("another gate")},
		"a collection has another name": {numbers: true, change: func(t *testing.T, h *dashboardHarness) {
			c := h.defaultCollection()
			c.Name = "Everything"
			require.NoError(t, h.cs.UpdateCollection(t.Context(), c))
		}},
		"another place for a collection": {numbers: true, change: asEstimate("a changed collection")},

		// The counts are not made from these.
		"nothing":                       {stays: true, change: func(*testing.T, *dashboardHarness) {}},
		"a finding on a text":           {change: asEstimate("a finding on a text")}, // the write stores the text again
		"a new context file":            {stays: true, change: asEstimate("a new context file")},
		"an import into content memory": {stays: true, change: asEstimate("an import into content memory")},
		"a push to a pull request": {stays: true, change: func(_ *testing.T, h *dashboardHarness) {
			h.overlayWith(h.p, "pr-7", "a.json")
		}},
		"a push to another project": {stays: true, change: func(_ *testing.T, h *dashboardHarness) { h.projectIn("another", h.ws) }},
	}
}

// frenchFor is a concept whose French term each translation of its English one
// must have.
func frenchFor(id, english, french string) termtypes.Concept {
	return termtypes.Concept{ID: id, Terms: []termtypes.Term{
		{Text: english, Locale: "en", Status: model.TermPreferred}, {Text: french, Locale: "fr", Status: model.TermPreferred},
	}}
}

// The request after a change has the counts a server without any would count,
// also on a server that heard nothing of the change. The counts stay when the
// change touches nothing they are made from.
func TestKeptDashboard_AfterEachChange(t *testing.T) {
	for name, tc := range dashboardChanges() {
		t.Run(name, func(t *testing.T) {
			h := newDashboardHarness(t)
			require.NoError(t, h.terms().AddConcept(t.Context(), frenchFor("c-word", "Bravo", "Bravo")))
			first := h.dashboard(h.s)
			require.Same(t, first, h.dashboard(h.s), "nothing changed")
			require.Equal(t, h.counted(), first)
			require.Zero(t, localeByCode(t, first.LocaleStats, "fr").CheckPendingBlocks)

			tc.change(t, h)

			second := h.dashboard(h.s)
			assert.Equal(t, h.counted(), second)
			assert.Same(t, second, h.dashboard(h.s))
			switch {
			case tc.stays:
				assert.Same(t, first, second, "the counts are not made from it")
			case tc.numbers:
				assert.NotEqual(t, first, second, "the change is meant to change the numbers")
			default:
				assert.NotSame(t, first, second)
			}
		})
	}
}

// dashboardTables are the tables the counts of a dashboard are made from, each
// with what finds a change of it.
var dashboardTables = map[string]string{
	"blocks": "content", "translations": "content", "unit_decisions": "content", "items": "content",
	"projects": "content", "streams": "content", "collections": "content", "project_governance": "content",
	"tb_concepts": "terms", "tb_terms": "terms", "tb_revision": "terms",
	"voice_profiles": "voices", "voice_profile_renames": "voices",
	"workspaces":           "voice",
	"tb_schema_migrations": "the release",
	// A verdict follows from the content and the rules. Its text's notes are
	// loaded with the text, and a change of a note judges nothing again.
	"ship_verdicts": "the content and the rules", "annotations": "none",
}

// Counts from a table nothing compares would stay past a change of it. So a new
// read needs an entry here, a mark that finds a change of the table, and a
// change in dashboardChanges.
func TestKeptDashboard_ComparesEveryTableItReads(t *testing.T) {
	h := newDashboardHarness(t)
	require.NoError(t, h.terms().AddConcept(t.Context(), frenchFor("c-word", "sentence", "texte")))
	h.setProject(func(p *platstore.Project) { p.Properties[coreprofile.PropertyProfileID] = "strict" })
	c := h.defaultCollection()
	c.ConnectorConfig = map[string]string{coreprofile.PropertyProfileID: "house"}
	require.NoError(t, h.cs.UpdateCollection(t.Context(), c))

	s := h.another()
	proj := h.proj()
	sent := pgtest.Queries(t, h.db, func() {
		_, err := s.shipStats(t.Context(), proj, "main", h.ws)
		require.NoError(t, err)
	})
	read := map[string]string{}
	for _, statement := range sent {
		for _, m := range readTable.FindAllStringSubmatch(statement, -1) {
			read[strings.ToLower(m[1])] = statement
		}
	}
	for _, table := range []string{"blocks", "unit_decisions", "ship_verdicts", "tb_concepts", "voice_profiles", "workspaces", "annotations"} {
		require.Contains(t, read, table)
	}
	for table, statement := range read {
		if dashboardTables[table] == "" && h.isTable(table) {
			assert.Fail(t, "nothing finds a change of "+table, statement)
		}
	}
}

// A request with kept counts reads no text and no translation, and writes
// nothing.
func TestKeptDashboard_AReadTakesFewStatements(t *testing.T) {
	h := newDashboardHarness(t)
	first := h.dashboard(h.s)
	var second *platstore.TranslationDashboardStats
	proj := h.proj()
	sent := pgtest.Queries(t, h.db, func() {
		var err error
		second, err = h.s.shipDashboardStats(t.Context(), proj, "main", h.ws)
		require.NoError(t, err)
	})
	assert.Same(t, first, second)
	assert.Less(t, len(sent), 12)
	for _, statement := range sent {
		assert.NotRegexp(t, `(?i)\b(insert|update|delete)\b`, statement)
		if strings.Contains(statement, "blocks") || strings.Contains(statement, "translations") {
			assert.Contains(t, statement, "count(*)", "it compares the rows and reads none")
		}
	}
}

// changedWhileCounted runs change while the texts of a stream are counted.
type changedWhileCounted struct {
	*bstore.PostgresStore
	change func()
}

func (s *changedWhileCounted) GetBlockStats(ctx context.Context, projectID, stream string) ([]platstore.BlockStatRow, error) {
	rows, err := s.PostgresStore.GetBlockStats(ctx, projectID, stream)
	if change := s.change; change != nil {
		s.change = nil
		change()
	}
	return rows, err
}

// A change during the count is in the counts of the next request.
func TestKeptDashboard_AChangeDuringTheCount(t *testing.T) {
	for _, name := range []string{"a push of a new text", "a translation is removed", "a term changes", "another voice for the project", "a new language"} {
		t.Run(name, func(t *testing.T) {
			h := newDashboardHarness(t)
			require.NoError(t, h.terms().AddConcept(t.Context(), frenchFor("c-word", "Bravo", "Bravo")))
			h.s.ContentStore = &changedWhileCounted{PostgresStore: h.cs, change: func() { dashboardChanges()[name].change(t, h) }}
			h.dashboard(h.s)
			assert.Equal(t, h.counted(), h.dashboard(h.s))
		})
	}
}

// A decision on a retired file is in no number of the dashboard, so the counts
// stay after a change of it. The counts with it are new when the file returns.
func TestKeptDashboard_ADecisionOnARetiredFile(t *testing.T) {
	h := newDashboardHarness(t)
	decided := h.block("a.json", "Alpha sentence number 1")
	push := func(change func(tx platstore.PushApplier) error) {
		t.Helper()
		require.NoError(t, h.cs.ApplyPush(t.Context(), change))
	}
	push(func(tx platstore.PushApplier) error {
		_, err := tx.RetireItems(t.Context(), h.p, []string{"a.json"})
		return err
	})
	first := h.dashboard(h.s)
	require.Equal(t, h.counted(), first)

	for _, verdict := range []string{venue.ReviewStateRejected, venue.ReviewStateApproved, venue.ReviewStateRejected} {
		h.exec(`UPDATE unit_decisions SET review_state = $2 WHERE project_id = $1 AND item_name = 'a.json'`, h.p, verdict)
		assert.Equal(t, first, h.counted(), verdict)
		assert.Same(t, first, h.dashboard(h.s), verdict)
	}
	h.exec(`DELETE FROM unit_decisions WHERE project_id = $1 AND item_name = 'a.json'`, h.p)
	assert.Equal(t, first, h.counted(), "without the decision")
	assert.Same(t, first, h.dashboard(h.s), "without the decision")

	push(func(tx platstore.PushApplier) error {
		if err := tx.StoreItem(t.Context(), h.p, "main", &platstore.Item{Name: "a.json", Format: "json", ItemType: "file"}); err != nil {
			return err
		}
		blocks := []*model.Block{decided}
		if _, err := tx.ReturnItem(t.Context(), h.p, "a.json", blocks); err != nil {
			return err
		}
		return tx.StoreBlocksForItem(t.Context(), h.p, "main", "a.json", blocks)
	})
	second := h.dashboard(h.s)
	assert.Equal(t, h.counted(), second)
	assert.NotEqual(t, first, second, "the file is back")
}

// The languages come from the project as it is when the count begins, and not
// from an older one that the request has read.
func TestKeptDashboard_ReadsTheProjectAfterTheState(t *testing.T) {
	h := newDashboardHarness(t)
	older := h.proj()
	h.setProject(func(p *platstore.Project) { p.TargetLanguages = append(p.TargetLanguages, "de") })
	stats, err := h.s.shipDashboardStats(t.Context(), older, "main", h.ws)
	require.NoError(t, err)
	assert.Equal(t, h.counted(), stats)
	assert.Same(t, stats, h.dashboard(h.s))
}

// While translations wait for a pass, the counts end after a few seconds: the
// pass can be on another server. The end of a pass on this one ends them at once.
func TestKeptDashboard_WhileTranslationsWaitForAPass(t *testing.T) {
	h := newDashboardHarness(t)
	const texts = shipJudgeInline + 200
	blocks := make([]*model.Block, 0, texts)
	for i := range texts {
		blocks = append(blocks, pendingFrBlock(fmt.Sprintf("many%d", i), fmt.Sprintf("Hello %d", i), fmt.Sprintf("Bonjour %d", i)))
	}
	require.NoError(t, h.cs.StoreItem(t.Context(), h.p, "main", &platstore.Item{Name: "many.json", Format: "json", ItemType: "file"}))
	require.NoError(t, h.cs.StoreBlocksForItem(t.Context(), h.p, "main", "many.json", blocks))
	s := h.s
	s.shipJudge = &shipJudge{s: s, db: h.db.DB, kick: make(chan struct{}, 1)}
	key := dashboardKey{h.ws, h.p, "main"}
	read := func() *platstore.TranslationDashboardStats { return h.dashboard(s) }
	waiting := func(stats *platstore.TranslationDashboardStats) int {
		return localeByCode(t, stats.LocaleStats, "fr").CheckPendingBlocks
	}

	first := read()
	require.Equal(t, texts+6, waiting(first))
	require.Same(t, first, read())
	entry, ok := s.keptDashboards.of(key)
	require.True(t, ok)
	assert.WithinDuration(t, time.Now().Add(dashboardPendingTTL), entry.until, dashboardPendingTTL)

	entry.until = time.Now().Add(-time.Millisecond)
	s.keptDashboards.keepWithin(keptLimits{all: maxKeptDashboards, one: maxKeptDashboard, unused: keptDashboardFor}, key, entry, 1)
	second := read()
	assert.NotSame(t, first, second, "their time is over")

	w, _ := s.shipJudge.next()
	more, err := s.shipJudge.slice(t.Context(), w)
	require.NoError(t, err)
	require.False(t, more)
	third := read()
	assert.Zero(t, waiting(third), "the pass ended")
	entry, ok = s.keptDashboards.of(key)
	require.True(t, ok)
	assert.True(t, entry.until.IsZero(), "nothing waits, so only a change ends these counts")
}

// The counts of one stream are not those of another, and main is one stream
// whether a request names it or not.
func TestKeptDashboard_IsOfOneStream(t *testing.T) {
	h := newDashboardHarness(t)
	h.overlayWith(h.p, "pr-7", "a.json")
	main := h.dashboard(h.s)
	overlay, err := h.s.shipDashboardStats(t.Context(), h.proj(), "pr-7", h.ws)
	require.NoError(t, err)
	assert.NotEqual(t, main.TotalBlocks, overlay.TotalBlocks)
	named, err := h.s.shipDashboardStats(t.Context(), h.proj(), "main", h.ws)
	require.NoError(t, err)
	assert.Same(t, main, named)
}

// A server whose terms have no revision counts for each request.
func TestKeptDashboard_CountsEachTimeWithoutAMark(t *testing.T) {
	h := newDashboardHarness(t)
	h.s.wsStores.pgDB = nil
	h.s.wsStores.termsFactory = func() terms.Store { return &testTermStore{terms.NewInMemoryStore()} }
	first := h.dashboard(h.s)
	assert.NotSame(t, first, h.dashboard(h.s))
	_, ok := h.s.keptDashboards.of(dashboardKey{h.ws, h.p, "main"})
	assert.False(t, ok)
}

// The size of kept counts grows with the files and with their languages, so the
// limits hold for a stream of many files.
func TestDashboardSize(t *testing.T) {
	languages := make([]platstore.LocaleTranslationStats, 4)
	stats := &platstore.TranslationDashboardStats{LocaleStats: languages}
	stats.ItemStats = slices.Repeat([]platstore.ItemTranslationStats{{ItemName: "docs/a.md", Locales: languages}}, 100)
	hundred := dashboardSize(stats)
	assert.Greater(t, hundred, 100*4*200, "a language of a file takes more than 200 bytes")
	stats.ItemStats = slices.Repeat(stats.ItemStats, 10)
	assert.InDelta(t, 10*hundred, dashboardSize(stats), float64(hundred))
}
