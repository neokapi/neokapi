package blockstore_test

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
)

// benchWords is the vocabulary the benchmark corpus is drawn from: ordinary
// documentation prose, so the trigram index holds the spread of grams a real
// project gives it.
var benchWords = strings.Fields(`the a of to and in is for on with that this by
	from as are be it or at your you can not when each file block text project
	stream push pull check review term voice profile recipe collection target
	source locale language edition placeholder format reader writer flow tool
	run decision context graph memory content index search query result page
	server client command option value field record history change update write`)

// seedBenchCorpus stores n blocks of ten to thirty words each, every other one
// with a Norwegian target. "quicksilver" occurs in ten of them; "memory" in
// about one block in five.
func seedBenchCorpus(b *testing.B, n int) blockstore.Store {
	b.Helper()
	bs, cs, projectID := newPGStore(b)
	ctx := b.Context()
	require.NoError(b, cs.CreateCollection(ctx, &platstore.Collection{
		ID: "pages", ProjectID: projectID, Name: "pages", Kind: "uploaded", Stream: "main",
	}))
	rng := rand.New(rand.NewPCG(1, 2))
	sentence := func() string {
		words := make([]string, 10+rng.IntN(21))
		for i := range words {
			words[i] = benchWords[rng.IntN(len(benchWords))]
		}
		return strings.Join(words, " ")
	}
	const perItem = 2_000
	for start := 0; start < n; start += perItem {
		item := fmt.Sprintf("page-%04d.md", start/perItem)
		require.NoError(b, cs.StoreItem(ctx, projectID, "main", &platstore.Item{Name: item, CollectionID: "pages"}))
		blocks := make([]*model.Block, 0, perItem)
		for i := start; i < min(start+perItem, n); i++ {
			text := sentence()
			if i%(n/10) == 7 {
				text += " quicksilver"
			}
			blk := model.NewRunsBlock(fmt.Sprintf("b%07d", i), []model.Run{model.TextR(text)})
			blk.Translatable = true
			if i%2 == 0 {
				blk.SetTargetRuns("nb", []model.Run{model.TextR("Norsk " + sentence())})
			}
			blocks = append(blocks, blk)
		}
		require.NoError(b, cs.StoreBlocksForItem(ctx, projectID, "main", item, blocks))
	}
	return bs
}

// BenchmarkEachBlockText measures a text search on a project of realistic
// size: a full visit of a common term (what the occurrence graph does), of a
// rare one, and the first page of hits for the common term (what a search box
// does).
//
//	BOWRAIN_TEST_POSTGRES_URL=... go test -tags fts5 -run '^$' -bench EachBlockText -benchtime 3x ./store/blockstore/
func BenchmarkEachBlockText(b *testing.B) {
	for _, n := range []int{50_000, 100_000} {
		b.Run(fmt.Sprintf("blocks=%d", n), func(b *testing.B) {
			bs := seedBenchCorpus(b, n)
			visit := func(b *testing.B, needle string) {
				for b.Loop() {
					hits := 0
					require.NoError(b, blockstore.EachText(b.Context(), bs, needle, blockstore.TextSearchOptions{},
						func(blockstore.TextHit) error { hits++; return nil }))
					b.ReportMetric(float64(hits), "hits")
				}
			}
			b.Run("visit/common", func(b *testing.B) { visit(b, "memory") })
			b.Run("visit/rare", func(b *testing.B) { visit(b, "quicksilver") })
			b.Run("page/common", func(b *testing.B) {
				for b.Loop() {
					page, err := blockstore.SearchTextPage(b.Context(), bs, "memory", blockstore.TextSearchOptions{Limit: 50})
					require.NoError(b, err)
					require.Len(b, page.Hits, 50)
				}
			})
		})
	}
}
