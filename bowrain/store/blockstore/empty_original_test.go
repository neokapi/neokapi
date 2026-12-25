package blockstore_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	corestore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// An empty original has nothing to translate, with and without an empty
// translation beside it. Every count of the store agrees with
// model.Block.AsksForTranslation, which the loop asks.
func TestAnEmptyOriginalHasNothingToTranslate(t *testing.T) {
	text := func(s string) []model.Run { return []model.Run{{Text: &model.TextRun{Text: s}}} }
	plural := func(s string) []model.Run {
		return []model.Run{{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{model.PluralOther: text(s)}}}}
	}
	originals := map[string][]model.Run{
		"word":            text("Save"),
		"number":          text("409"),
		"mark":            text("—"),
		"bracket":         text(`"]`),
		"code":            {{Ph: &model.PlaceholderRun{ID: "1", Data: "{count}"}}},
		"code and spaces": {{Text: &model.TextRun{Text: " "}}, {Ph: &model.PlaceholderRun{ID: "1", Data: "{count}"}}},
		"plural":          plural("files"),
		"no runs":         {},
		"empty":           text(""),
		"two empty runs":  {{Text: &model.TextRun{Text: ""}}, {Text: &model.TextRun{Text: ""}}},
		"space":           text(" \t\n\r"),
		"no-break space":  text("\u00a0"),
		"wide spaces":     text("\u2003\u2028\u3000"),
		"kept as written": text("kapi"),
		"NUL in a code":   {{Ph: &model.PlaceholderRun{ID: "1", Data: "\x00"}}},
		"NUL":             text("\x00"),
	}
	eachBackend(t, func(t *testing.T, b backend) {
		ctx := t.Context()
		want := 0
		for name, runs := range originals {
			mb := model.NewRunsBlock("tu1", runs)
			mb.Translatable = name != "kept as written"
			mb.SetTargetRuns("de", []model.Run{})
			if mb.AsksForTranslation() {
				want++
			}
			require.NoError(t, b.content.StoreBlocksForItem(ctx, b.projectID, "main", name, []*model.Block{mb}))
		}
		require.Equal(t, 9, want)
		// A row from before the column holds no word count.
		_, err := b.db.ExecContext(ctx, "UPDATE blocks SET word_count = NULL WHERE item_name = 'NUL in a code'")
		require.NoError(t, err)

		stats, err := b.content.GetBlockStats(ctx, b.projectID, "main")
		require.NoError(t, err)
		require.Len(t, stats, len(originals))
		for _, s := range stats {
			mb := model.NewRunsBlock("tu1", originals[s.ItemName])
			mb.Translatable = s.ItemName != "kept as written"
			assert.Equal(t, mb.AsksForTranslation(), s.Translatable, "%q", s.ItemName)
			assert.Empty(t, s.TargetLocales, "%q", s.ItemName)
		}

		for _, locale := range []model.LocaleID{"de", "fr"} {
			q := platstore.BlockQuery{ProjectID: b.projectID, Stream: "main", TargetLocale: string(locale)}
			counts, err := b.content.CountBlocks(ctx, q)
			require.NoError(t, err)
			assert.Equal(t, platstore.BlockCounts{Total: len(originals), Translatable: want, NotStarted: want}, counts)
			q.Status = platstore.BlockStatusNotStarted
			listed, err := b.content.GetBlocks(ctx, q)
			require.NoError(t, err)
			assert.Len(t, listed, want)
		}

		// A search reads each original too.
		found, err := b.content.CountBlocks(ctx, platstore.BlockQuery{ProjectID: b.projectID, Stream: "main", Text: "save"})
		require.NoError(t, err)
		assert.Equal(t, 1, found.Total)
		each, err := b.content.CountBlocksEach(ctx, platstore.BlockQuery{ProjectID: b.projectID, Stream: "main"}, [][]string{{"save"}, {"409", "files"}})
		require.NoError(t, err)
		assert.Equal(t, []int{1, 1}, each)

		coverage, err := b.content.(platstore.CollectionCoverageStore).CountCollectionCoverage(ctx, b.projectID, "main", []string{"de"})
		require.NoError(t, err)
		require.Len(t, coverage, 1)
		assert.Equal(t, want, coverage[0].Blocks)

		lister, ok := b.content.(*corestore.PostgresStore)
		if !ok {
			return
		}
		page, err := lister.ListDocuments(ctx, platstore.DocumentQuery{ProjectID: b.projectID, Stream: "main", Locale: "de", Limit: 50})
		require.NoError(t, err)
		assert.Equal(t, passage.Counts{All: want, Untranslated: want}, page.Counts)
		texts := 0
		for _, d := range page.Documents {
			texts += d.Texts
		}
		assert.Equal(t, want, texts)
		owed, err := lister.ListDocuments(ctx, platstore.DocumentQuery{ProjectID: b.projectID, Stream: "main", Locale: "de", Standing: passage.StandingUntranslated, Limit: 50})
		require.NoError(t, err)
		assert.Equal(t, want, owed.Total)
		assert.False(t, slices.ContainsFunc(owed.Documents, func(d platstore.DocumentRow) bool { return d.Name == "empty" }))
		narrowed, err := lister.NarrowItem(ctx, platstore.ItemNarrowing{ProjectID: b.projectID, Stream: "main", ItemName: "empty", Locale: "de"})
		require.NoError(t, err)
		assert.Equal(t, passage.Counts{All: 1}, narrowed.Counts)
	})
}
