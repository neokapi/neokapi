package blockstore_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	bwblockstore "github.com/neokapi/neokapi/bowrain/store/blockstore"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/blockstore/sqlitestore"
	"github.com/neokapi/neokapi/core/model"
)

// searchTexts is what a caller reads from a search: the locale and text of
// each hit.
func searchTexts(t *testing.T, store blockstore.Store, needle string) []textKey {
	t.Helper()
	return textKeysOf(keysOf(search(t, store, needle, blockstore.TextSearchOptions{})))
}

// The index follows every write: a rewritten source, a rewritten translation,
// a removed translation and a deleted block each change what a search finds,
// with nothing but the write itself.
func TestSearchBlockText_FollowsWrites(t *testing.T) {
	bs, cs, projectID := newPGStore(t)
	seedSearchCorpus(t, cs, projectID)
	ctx := t.Context()

	greeting := model.NewRunsBlock("greeting", []model.Run{model.TextR("The content store keeps choices")})
	greeting.Translatable = true
	greeting.SetTargetRuns("nb", []model.Run{model.TextR("Innholdslageret tar vare på valgene")})
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", docsCollection+".md", []*model.Block{greeting}))

	assert.Empty(t, searchTexts(t, bs, "content memory"), "the old source text is gone")
	assert.Empty(t, searchTexts(t, bs, "innholdsminnet"), "the old translation is gone")
	assert.Equal(t, []textKey{{Text: "The content store keeps choices"}}, searchTexts(t, bs, "content store"))
	assert.Equal(t, []textKey{{Locale: "nb", Text: "Innholdslageret tar vare på valgene"}}, searchTexts(t, bs, "innholdslageret"))

	// A status change leaves the text alone and the row with it.
	greetingID := storedID(t, cs, projectID, "greeting")
	exec := func(q string) {
		t.Helper()
		res, err := cs.SQLDB().ExecContext(ctx, q, projectID, greetingID)
		require.NoError(t, err)
		n, err := res.RowsAffected()
		require.NoError(t, err)
		require.Equal(t, int64(1), n, q)
	}
	exec(`UPDATE translations SET target_json = jsonb_set(target_json, '{status}', '"reviewed"') WHERE project_id = $1 AND block_id = $2`)
	assert.Len(t, searchTexts(t, bs, "innholdslageret"), 1)

	exec(`DELETE FROM translations WHERE project_id = $1 AND block_id = $2`)
	assert.Empty(t, searchTexts(t, bs, "innholdslageret"), "a removed translation is not found")
	assert.Len(t, searchTexts(t, bs, "content store"), 1, "removing a translation leaves its block's source")

	require.NoError(t, cs.DeleteBlock(ctx, projectID, "main", storedID(t, cs, projectID, "spanning")))
	assert.Empty(t, searchTexts(t, bs, "faithful"), "a deleted block is not found")

	// A block whose text is emptied keeps no row.
	var rows int
	empty := model.NewRunsBlock("greeting", []model.Run{model.TextR("")})
	empty.Translatable = true
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", docsCollection+".md", []*model.Block{empty}))
	require.NoError(t, cs.SQLDB().QueryRowContext(ctx,
		`SELECT count(*) FROM block_texts WHERE project_id = $1 AND block_id = $2 AND locale = ''`,
		projectID, greetingID).Scan(&rows))
	assert.Zero(t, rows)
	assert.Empty(t, searchTexts(t, bs, "content store"))
}

// storedID is the row id the store gave the block the reader called sourceID.
func storedID(t *testing.T, cs *bstore.PostgresStore, projectID, sourceID string) string {
	t.Helper()
	var id string
	require.NoError(t, cs.SQLDB().QueryRowContext(t.Context(),
		`SELECT id FROM blocks WHERE project_id = $1 AND stream = 'main' AND source_id = $2`,
		projectID, sourceID).Scan(&id))
	return id
}

// A search answers from its own project and stream: the same text in another
// project, or changed on a branch, is not found from here.
func TestSearchBlockText_StaysInItsProjectAndStream(t *testing.T) {
	bs, cs, projectID := newPGStore(t)
	seedSearchCorpus(t, cs, projectID)
	ctx := t.Context()

	other := "p-other"
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: other, Name: "Other", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
	}))
	twin := model.NewRunsBlock("greeting", []model.Run{model.TextR("The Content Memory keeps decisions in another project")})
	twin.Translatable = true
	require.NoError(t, cs.StoreBlocks(ctx, other, "main", []*model.Block{twin}))

	// A branch copies main's blocks under its own stream, and then differs.
	require.NoError(t, cs.CreateStream(ctx, &platstore.Stream{ProjectID: projectID, Name: "feature", Parent: "main"}))
	onBranch := model.NewRunsBlock("greeting", []model.Run{model.TextR("The Content Memory keeps branch decisions")})
	onBranch.Translatable = true
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "feature", docsCollection+".md", []*model.Block{onBranch}))

	assert.Equal(t, []textKey{{Text: "The Content Memory keeps decisions"}}, searchTexts(t, bs, "content memory"))
	assert.Empty(t, searchTexts(t, bs, "branch decisions"))

	branch := pgAdapter(t, cs, projectID, "feature")
	assert.Equal(t, []textKey{{Text: "The Content Memory keeps branch decisions"}}, searchTexts(t, branch, "content memory"))
	assert.Equal(t, []textKey{{Text: "faithful write-back"}}, searchTexts(t, branch, "faithful"),
		"a branch finds the text it was copied with")

	elsewhere := pgAdapter(t, cs, other, "main")
	assert.Equal(t, []textKey{{Text: "The Content Memory keeps decisions in another project"}}, searchTexts(t, elsewhere, "content memory"))
	assert.Empty(t, searchTexts(t, elsewhere, "faithful"))
}

// pgAdapter is the blockstore adapter over one project and stream of cs.
func pgAdapter(t *testing.T, cs *bstore.PostgresStore, projectID, stream string) blockstore.Store {
	t.Helper()
	bs, err := bwblockstore.New(bwblockstore.Options{
		ContentStore: cs,
		DB:           cs.SQLDB(),
		Dialect:      bwblockstore.PostgresDialect,
		ProjectID:    projectID,
		Stream:       stream,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = bs.Close() })
	return bs
}

// The migration that fills the index for blocks written before it finds every
// text the triggers would have indexed.
func TestTextIndexBackfill(t *testing.T) {
	bs, cs, projectID := newPGStore(t)
	seedSearchCorpus(t, cs, projectID)
	ctx := t.Context()

	needles := []string{"content memory", "valgene", "faithful write-back", "{name}", "many widgets", "vennligst", "decisions"}
	before := map[string][]textKey{}
	for _, n := range needles {
		before[n] = searchTexts(t, bs, n)
		require.NotEmpty(t, before[n], "needle %q", n)
	}

	_, err := cs.SQLDB().ExecContext(ctx, `DELETE FROM block_texts`)
	require.NoError(t, err)
	assert.Empty(t, searchTexts(t, bs, "decisions"), "the search reads the index")

	i := slices.IndexFunc(bstore.Migrations, func(m storage.Migration) bool { return m.Version == 80 })
	require.GreaterOrEqual(t, i, 0)
	_, err = cs.SQLDB().ExecContext(ctx, bstore.Migrations[i].SQL)
	require.NoError(t, err)

	for _, n := range needles {
		assert.ElementsMatch(t, before[n], searchTexts(t, bs, n), "needle %q", n)
	}
}

// A stored value that is not a run array (malformed JSON, an empty string,
// null, an object) fails neither the write that stores it nor the backfill; it
// has no text to index.
func TestTextIndex_SurvivesUnreadableRuns(t *testing.T) {
	_, cs, projectID := newPGStore(t)
	seedSearchCorpus(t, cs, projectID)
	ctx := t.Context()
	db := cs.SQLDB()

	for source, raw := range map[string]string{
		"greeting": `not json`, "spanning": ``, "placeholder": `null`, "plural": `{"text":"x"}`,
	} {
		_, err := db.ExecContext(ctx,
			`UPDATE blocks SET source_json = $3 WHERE project_id = $1 AND source_id = $2`, projectID, source, raw)
		require.NoError(t, err, "source %q", raw)
	}
	for i, target := range []string{`{}`, `{"runs":null}`, `{"runs":"text"}`, `{"runs":{"text":"x"}}`} {
		_, err := db.ExecContext(ctx,
			`UPDATE translations SET target_json = $2::jsonb WHERE project_id = $1`, projectID, target)
		require.NoError(t, err, "target %d %s", i, target)
	}

	var rows int
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT count(*) FROM block_texts WHERE project_id = $1`, projectID).Scan(&rows))
	assert.Equal(t, 2, rows, "only the two untouched sources keep text (toned, unrelated)")

	i := slices.IndexFunc(bstore.Migrations, func(m storage.Migration) bool { return m.Version == 80 })
	require.GreaterOrEqual(t, i, 0)
	_, err := db.ExecContext(ctx, `DELETE FROM block_texts`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, bstore.Migrations[i].SQL)
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT count(*) FROM block_texts WHERE project_id = $1`, projectID).Scan(&rows))
	assert.Equal(t, 2, rows)
}

// The server and a local kapi checkout answer the same query over the same
// blocks the same way: the server from its pg_trgm index, the checkout from
// its FTS5 trigram index (core/blockstore/sqlitestore).
func TestSearchBlockText_AgreesWithLocal(t *testing.T) {
	server, _ := newSearchStore(t)
	ctx := t.Context()

	local, err := sqlitestore.New(filepath.Join(t.TempDir(), "cache.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = local.Close() })
	_, ok := local.(blockstore.TextSearcher)
	require.True(t, ok, "the local cache answers from its own index")

	src, err := server.Begin(ctx)
	require.NoError(t, err)
	dst, err := local.Begin(ctx)
	require.NoError(t, err)
	for _, coll := range []string{docsCollection, notesCollection} {
		for b, err := range src.Blocks(blockstore.BlockFilter{Collection: coll}) {
			require.NoError(t, err)
			require.NoError(t, dst.PutBlock(coll, b))
		}
	}
	require.NoError(t, dst.Commit())
	src.Close()
	dst.Close()

	needles := []string{
		"content memory", "CONTENT MEMORY", "innholdsminnet", "faithful write-back", "write-b",
		"{name}", "hei", "many widgets", "widget", "vennligst", "decisions", "på", "e ",
		"quicksilver", `{"text"`, "100%", "a_b",
	}
	for _, n := range needles {
		for _, opts := range []blockstore.TextSearchOptions{
			{},
			{Locales: []string{blockstore.SourceLocale}},
			{Locales: []string{"nb"}},
			{Collection: notesCollection},
		} {
			got := keysOf(search(t, server, n, opts))
			want := keysOf(search(t, local, n, opts))
			// A local hit is a candidate its caller verifies; the server hands
			// back verified hits only. Compare what a caller keeps.
			want = slices.DeleteFunc(want, func(k hitKey) bool {
				return !strings.Contains(strings.ToLower(k.Text), strings.ToLower(n))
			})
			assert.ElementsMatch(t, want, got, "needle %q, options %+v", n, opts)
		}
	}
}
