package store_test

import (
	"cmp"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/venue"
)

// documentsFixture stores four documents on main and one on another stream.
// The first letters of a text say how its French and Norwegian stand: x is
// untranslated, w waits, r is rejected and a is approved.
func documentsFixture(t *testing.T) (*bstore.PostgresStore, string) {
	t.Helper()
	s, err := bstore.NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	p := &platstore.Project{Name: "Documents", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr", "nb"}}
	require.NoError(t, s.CreateProject(ctx, p))
	for id, config := range map[string]map[string]string{"help": nil, "notes": {platstore.CollectionConfigSourceOnly: "true"}} {
		require.NoError(t, s.CreateCollection(ctx, &platstore.Collection{ID: id, ProjectID: p.ID, Name: id, Kind: platstore.CollectionUploaded, ConnectorConfig: config}))
	}
	store := func(stream string, item platstore.Item, texts ...string) {
		t.Helper()
		item.Format = "markdown"
		require.NoError(t, s.StoreItem(ctx, p.ID, stream, &item))
		var blocks []*model.Block
		for _, text := range texts {
			b := model.NewBlock(text, "Two words "+text)
			b.Name, b.Translatable = text, text != "code"
			for i, locale := range []model.LocaleID{"fr", "nb"} {
				if text == "code" || text[i] == 'x' {
					continue
				}
				b.SetTargetText(locale, "Texte "+text)
				b.StampTargetProvenance(locale, model.TargetStatusTranslated, model.Origin{Kind: model.OriginAI})
			}
			blocks = append(blocks, b)
		}
		require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, stream, item.Name, blocks))
		rows, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: stream, ItemName: item.Name})
		require.NoError(t, err)
		var decisions []venue.UnitDecision
		for _, row := range rows {
			for i, locale := range []string{"fr", "nb"} {
				state, status := venue.ReviewStateRejected, model.TargetStatusDraft
				switch row.SourceID[i] {
				case 'a':
					state, status = venue.ReviewStateApproved, model.TargetStatusEstablished
				case 'r':
				default:
					continue
				}
				decisions = append(decisions, venue.UnitDecision{ItemName: item.Name, Unit: row.SourceID, Variant: locale, Status: string(status), ReviewState: state,
					DecidedBy: "u-ada", Revision: model.EditionRevision(row.Block, model.Variant(model.LocaleID(locale))), Basis: row.SourceRevision})
			}
		}
		_, err = s.UpsertUnitDecisions(ctx, p.ID, stream, decisions)
		require.NoError(t, err)
		// An approval sets the status of the translation it approves.
		for _, d := range decisions {
			if d.ReviewState == venue.ReviewStateApproved {
				i := slices.IndexFunc(blocks, func(b *model.Block) bool { return b.Name == d.Unit })
				blocks[i].StampTargetProvenance(model.LocaleID(d.Variant), model.TargetStatusEstablished, model.Origin{Kind: model.OriginAI})
			}
		}
		require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, stream, item.Name, blocks))
	}
	store("main", platstore.Item{Name: "docs/guide/start.md", CollectionID: "help"}, "xx1", "wx2", "wa3", "ra4", "aa5", "code")
	store("main", platstore.Item{Name: "docs/guide/Install.md", CollectionID: "help"}, "aa1", "ax2")
	store("main", platstore.Item{Name: "docs/i18n/App.kbf.json", Properties: map[string]string{platstore.ItemPropSourcePath: "docs/src/App.tsx"}}, "ww1", "rx2")
	store("main", platstore.Item{Name: "docs/notes.md", CollectionID: "notes"}, "xx1", "xx2")
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "spring", Parent: "main"}))
	return s, p.ID
}

func TestListDocuments(t *testing.T) {
	s, project := documentsFixture(t)
	const start, install, app, notes = "docs/guide/start.md", "docs/guide/Install.md", "docs/i18n/App.kbf.json", "docs/notes.md"
	fr := passage.Counts{All: 9, Untranslated: 1, Waiting: 3, Rejected: 2}
	waiting := map[string]int{"fr": 3, "nb": 1}
	for _, tt := range []struct {
		name   string
		q      platstore.DocumentQuery
		names  []string
		total  int
		base   string
		counts passage.Counts
		// waiting is nil where it is that of every document.
		waiting map[string]int
	}{
		{name: "every document, in the order of the paths shown", names: []string{install, start, notes, app}, total: 4, base: "docs/"},
		{name: "a page", q: platstore.DocumentQuery{Limit: 2, Offset: 1}, names: []string{start, notes}, total: 4, base: "docs/"},
		{name: "past the end", q: platstore.DocumentQuery{Offset: 9}, names: []string{}, total: 4, base: "docs/"},
		{name: "a collection", q: platstore.DocumentQuery{Collections: []string{"help"}}, names: []string{install, start}, total: 2, base: "docs/guide/", waiting: map[string]int{"fr": 2}},
		{name: "in no collection", q: platstore.DocumentQuery{Collections: []string{""}}, names: []string{app}, total: 1, base: "docs/src/", waiting: map[string]int{"fr": 1, "nb": 1}},
		{name: "words of the path shown", q: platstore.DocumentQuery{Words: []string{"app", "SRC"}}, names: []string{app}, total: 1, base: "docs/src/", waiting: map[string]int{"fr": 1, "nb": 1}},
		{name: "a pattern is words", q: platstore.DocumentQuery{Words: []string{"%"}}, names: []string{}, waiting: map[string]int{}},
		{name: "a language", q: platstore.DocumentQuery{Locale: "fr"}, names: []string{install, start, notes, app}, total: 4, base: "docs/", counts: fr},
		{name: "waiting", q: platstore.DocumentQuery{Locale: "fr", Standing: passage.StandingWaiting}, names: []string{start, app}, total: 2, base: "docs/", counts: fr},
		{name: "untranslated", q: platstore.DocumentQuery{Locale: "nb", Standing: passage.StandingUntranslated}, names: []string{install, start, app}, total: 3, base: "docs/", counts: passage.Counts{All: 9, Untranslated: 4, Waiting: 1}},
		{name: "rejected", q: platstore.DocumentQuery{Locale: "fr", Standing: passage.StandingRejected, Collections: []string{"help"}}, names: []string{start}, total: 1, base: "docs/guide/", counts: passage.Counts{All: 7, Untranslated: 1, Waiting: 2, Rejected: 1}, waiting: map[string]int{"fr": 2}},
		{name: "another stream", q: platstore.DocumentQuery{Stream: "spring", Words: []string{"nothing"}}, names: []string{}, waiting: map[string]int{}},
	} {
		tt.q.ProjectID, tt.q.SourceOnly, tt.q.Limit = project, []string{"notes"}, cmp.Or(tt.q.Limit, 10)
		got, err := s.ListDocuments(t.Context(), tt.q)
		require.NoError(t, err, tt.name)
		names := []string{}
		for _, d := range got.Documents {
			names = append(names, d.Name)
		}
		if tt.waiting == nil {
			tt.waiting = waiting
		}
		assert.Equal(t, tt.names, names, tt.name)
		assert.Equal(t, tt.total, got.Total, tt.name)
		assert.Equal(t, tt.base, got.Base, tt.name)
		assert.Equal(t, tt.counts, got.Counts, tt.name)
		assert.Equal(t, tt.waiting, got.Waiting, tt.name)
	}

	one, err := s.ListDocuments(t.Context(), platstore.DocumentQuery{ProjectID: project, Words: []string{"start"}, Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, []platstore.DocumentRow{{Name: start, Path: start, Format: "markdown", CollectionID: "help", Texts: 5, Words: 15}}, one.Documents)

	for _, q := range []platstore.DocumentQuery{{Standing: passage.StandingWaiting}, {Locale: "fr", Standing: "lost"}} {
		q.ProjectID = project
		_, err := s.ListDocuments(t.Context(), q)
		require.Error(t, err)
	}
}

// The numbers in the list are the ones the page of each document shows.
func TestCountStandings_AsTheDocumentCounts(t *testing.T) {
	s, project := documentsFixture(t)
	page, err := s.ListDocuments(t.Context(), platstore.DocumentQuery{ProjectID: project, Limit: 10})
	require.NoError(t, err)
	names := []string{}
	for _, d := range page.Documents {
		names = append(names, d.Name)
	}
	got, err := s.CountStandings(t.Context(), project, "main", names, []string{"fr", "nb"})
	require.NoError(t, err)
	rejected := 0
	for _, d := range page.Documents {
		for _, locale := range []string{"fr", "nb"} {
			own, err := s.NarrowItem(t.Context(), platstore.ItemNarrowing{ProjectID: project, ItemName: d.Name, Locale: locale})
			require.NoError(t, err)
			n := got[d.Name][locale]
			// All of a document also has the texts nobody translates.
			counts := passage.Counts{All: own.Counts.All, Untranslated: d.Texts - n.Translated, Waiting: n.Waiting, Rejected: n.Rejected}
			assert.Equal(t, own.Counts, counts, "%s in %s", d.Name, locale)
			rejected += n.Rejected
		}
	}
	assert.Equal(t, 2, rejected)

	none, err := s.CountStandings(t.Context(), project, "main", nil, []string{"fr"})
	require.NoError(t, err)
	assert.Empty(t, none)
}
