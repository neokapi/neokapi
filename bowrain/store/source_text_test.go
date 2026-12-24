package store

import (
	"cmp"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// EachSourceText hands over the text of every translatable block of one stream,
// as model.RunsText reads it, by item and in the order each document is read.
func TestEachSourceText(t *testing.T) {
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	p := &platstore.Project{Name: "Texts", DefaultSourceLanguage: "en"}
	require.NoError(t, s.CreateProject(ctx, p))
	text := func(s string) model.Run { return model.Run{Text: &model.TextRun{Text: s}} }
	plural := []model.Run{{Plural: &model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{
		"one": {text("one hook")}, "other": {text("many hooks")},
	}}}}
	coded := []model.Run{
		text("Send the web "), {PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold", Data: "<b>"}}, text("hook"),
		{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold", Data: "</b>"}},
		{Ph: &model.PlaceholderRun{ID: "2", Type: "jsx:var", Data: "{when}", Equiv: "when"}},
	}
	block := func(id string, runs []model.Run) *model.Block {
		b := model.NewRunsBlock("", runs)
		b.ID, b.Name, b.Translatable = id, "name of "+id, true
		return b
	}
	code := block("code", []model.Run{text("the web hook code")})
	code.Translatable = false
	store := func(stream, item string, blocks ...*model.Block) {
		require.NoError(t, s.StoreItem(ctx, p.ID, stream, &platstore.Item{Name: item, Format: "markdown"}))
		require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, stream, item, blocks))
		require.NoError(t, s.SetBlockOrder(ctx, p.ID, stream, item, platstore.DocumentOrderKeys(blocks)))
	}
	store("main", "b.md", block("other", []model.Run{text("Another file")}))
	store("main", "a.md", block("z", coded), code, block("a", plural), block("m", []model.Run{text(`Say "<b>" & go`)}))
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "spring", Parent: "main"}))
	store("spring", "a.md", block("new", []model.Run{text("On another stream")}))

	var got []platstore.SourceText
	_, err = s.EachSourceText(ctx, platstore.SourceTextQuery{ProjectID: p.ID}, func(t platstore.SourceText) error {
		got = append(got, t)
		return nil
	})
	require.NoError(t, err)
	want := []platstore.SourceText{
		{ItemName: "a.md", SourceID: "name of z", Name: "name of z", Text: model.RunsText(coded)},
		{ItemName: "a.md", SourceID: "name of a", Name: "name of a", Text: model.RunsText(plural)},
		{ItemName: "a.md", SourceID: "name of m", Name: "name of m", Text: `Say "<b>" & go`},
		{ItemName: "b.md", SourceID: "name of other", Name: "name of other", Text: "Another file"},
	}
	for i := range got {
		assert.NotEmpty(t, got[i].ID)
		got[i].ID = ""
	}
	assert.Equal(t, want, got)

	for _, tc := range []struct {
		stream      string
		items, want []string
	}{
		{"main", []string{"b.md", "gone.md"}, []string{"Another file"}},
		{"main", []string{}, nil},
		{"spring", []string{"a.md"}, []string{model.RunsText(coded), model.RunsText(plural), `Say "<b>" & go`, "On another stream"}},
	} {
		var texts []string
		_, err := s.EachSourceText(ctx, platstore.SourceTextQuery{ProjectID: p.ID, Stream: tc.stream, Items: tc.items}, func(t platstore.SourceText) error {
			texts = append(texts, t.Text)
			return nil
		})
		require.NoError(t, err)
		assert.ElementsMatch(t, tc.want, texts, "%s %v", tc.stream, tc.items)
	}

	calls, enough := 0, errors.New("enough")
	mark, err := s.EachSourceText(ctx, platstore.SourceTextQuery{ProjectID: p.ID, Stream: "main"}, func(platstore.SourceText) error { calls++; return enough })
	require.ErrorIs(t, err, enough)
	assert.Equal(t, 1, calls, "an error ends the read")
	assert.Empty(t, mark, "and a part has no mark")
}

// sourceTexts reads the texts of query and their mark, and requires that the
// mark asked for alone is the same.
func sourceTexts(t *testing.T, s *PostgresStore, query platstore.SourceTextQuery) ([]platstore.SourceText, platstore.SourceMark) {
	t.Helper()
	var texts []platstore.SourceText
	mark, err := s.EachSourceText(t.Context(), query, func(text platstore.SourceText) error {
		texts = append(texts, text)
		return nil
	})
	require.NoError(t, err)
	alone, err := s.SourceTextMark(t.Context(), query)
	require.NoError(t, err)
	require.Equal(t, mark, alone)
	return texts, mark
}

// markedProject stores two documents of two texts each.
func markedProject(t *testing.T) (*PostgresStore, platstore.SourceTextQuery) {
	t.Helper()
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	p := &platstore.Project{Name: "Marks", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"de"}}
	require.NoError(t, s.CreateProject(t.Context(), p))
	for _, item := range []string{"a.md", "b.md"} {
		require.NoError(t, s.StoreItem(t.Context(), p.ID, "main", &platstore.Item{Name: item, Format: "markdown"}))
		blocks := []*model.Block{model.NewBlock("one", "The first text of "+item), model.NewBlock("two", "The second text of "+item)}
		require.NoError(t, s.StoreBlocksForItem(t.Context(), p.ID, "main", item, blocks))
		require.NoError(t, s.SetBlockOrder(t.Context(), p.ID, "main", item, platstore.DocumentOrderKeys(blocks)))
	}
	return s, platstore.SourceTextQuery{ProjectID: p.ID, Stream: "main"}
}

// A mark follows what EachSourceText hands over and its order, and nothing
// else. The test asks this of every column of blocks, so it fails when the read
// starts to use a column that the mark leaves out.
func TestSourceTextMark_FollowsEveryColumnOfTheRead(t *testing.T) {
	s, query := markedProject(t)
	ctx := t.Context()
	other := &platstore.Project{Name: "Other", DefaultSourceLanguage: "en"}
	require.NoError(t, s.CreateProject(ctx, other))
	texts, mark := sourceTexts(t, s, query)
	require.Len(t, texts, 4)
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := s.db.ExecContext(ctx, sql, args...)
		require.NoError(t, err)
	}
	exec(`CREATE TABLE blocks_as_stored AS TABLE blocks`)

	rows, err := s.db.QueryContext(ctx, `SELECT column_name, data_type FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'blocks'`)
	require.NoError(t, err)
	defer rows.Close()
	columns := map[string]string{}
	for rows.Next() {
		var name, kind string
		require.NoError(t, rows.Scan(&name, &kind))
		columns[name] = kind
	}
	require.NoError(t, rows.Err())

	another := map[string]string{
		"project_id": "'" + other.ID + "'", "position": "-1", "source_json": `'[{"text":"Another text"}]'`, "properties": `'{"note":"x"}'`,
		"text": "'zz'", "boolean": "FALSE", "integer": "7", "jsonb": `'[{"type":"term"}]'`,
		"timestamp with time zone": "now() + interval '1 day'", "xid8": "'1'",
	}
	var follows []string
	for column, kind := range columns {
		value := cmp.Or(another[column], another[kind])
		require.NotEmpty(t, value, "give another value for %s, a %s", column, kind)
		exec(`UPDATE blocks SET `+column+` = `+value+` WHERE id = $1`, texts[3].ID)
		gotTexts, gotMark := sourceTexts(t, s, query)
		assert.Equal(t, assert.ObjectsAreEqual(texts, gotTexts), mark == gotMark, "%s: the texts and their mark are the same together", column)
		if mark != gotMark {
			follows = append(follows, column)
		}
		exec(`DELETE FROM blocks`)
		exec(`INSERT INTO blocks SELECT * FROM blocks_as_stored`)
	}
	assert.ElementsMatch(t, []string{"project_id", "stream", "translatable", "item_name", "position", "id", "source_id", "name", "source_json"}, follows)
	_, again := sourceTexts(t, s, query)
	assert.Equal(t, mark, again)
}

// Each column is hashed by itself: a value that moves to the next column, and a
// column with no value, are other texts.
func TestSourceTextMark_KeepsColumnsApart(t *testing.T) {
	s, _ := markedProject(t)
	hashes := map[int64]string{}
	for _, row := range []string{
		`('a.md', 1, 'b', 'ab', 'c', '[]')`, `('a.md', 1, 'b', 'a', 'bc', '[]')`, `('a.md', 1, 'b', 'abc', '', '[]')`,
		`('a.md', 1, 'b', 'abc', NULL, '[]')`, `('a.md', 1, 'b', NULL, 'abc', '[]')`, `('a.md', 11, '', 'ab', 'c', '[]')`,
	} {
		var hash int64
		require.NoError(t, s.db.QueryRowContext(t.Context(),
			`SELECT `+sourceTextHash+` FROM (VALUES `+row+`) AS b(item_name, position, id, source_id, name, source_json)`).Scan(&hash))
		assert.Empty(t, hashes[hash], row)
		hashes[hash] = row
	}
}

// What a project's work writes: a translation, its approval and a block's
// access leave the mark, and each change to the source moves it.
func TestSourceTextMark_AfterEachWrite(t *testing.T) {
	s, query := markedProject(t)
	ctx, pid := t.Context(), query.ProjectID
	first := func() *venue.StoredBlock {
		blocks, err := s.ItemBlocks(ctx, pid, "main", "a.md", nil)
		require.NoError(t, err)
		return blocks[0]
	}
	write := func(change func(*model.Block)) func() error {
		return func() error {
			w, err := s.BeginBlockWrite(ctx, pid, "main")
			require.NoError(t, err)
			defer func() { _ = w.Rollback() }()
			before := first().Block
			held, err := w.Hold(ctx, "a.md", []string{before.ID})
			require.NoError(t, err)
			change(held[0].Block)
			require.NoError(t, w.Store(ctx, held))
			require.NoError(t, w.Commit())
			assert.NotEqual(t, before, first().Block)
			return nil
		}
	}
	coded := func(data string) []model.Run {
		return []model.Run{{Text: &model.TextRun{Text: "Read "}}, {Ph: &model.PlaceholderRun{ID: "1", Type: "jsx:var", Data: data, Equiv: "name"}}}
	}
	for _, tc := range []struct {
		what  string
		write func() error
		moves bool
	}{
		{"a draft", write(func(b *model.Block) { b.SetTargetText("de", "Der erste Text") }), false},
		{"its approval", write(func(b *model.Block) {
			b.StampTargetProvenance("de", model.TargetStatusEstablished, model.Origin{Kind: "human"})
		}), false},
		{"a block's access", func() error { return s.SetBlockAccess(ctx, pid, "main", first().Block.ID, "restricted", "ada") }, false},
		{"another project's text", func() error {
			p := &platstore.Project{Name: "Another", DefaultSourceLanguage: "en"}
			require.NoError(t, s.CreateProject(ctx, p))
			return s.StoreBlocksForItem(ctx, p.ID, "main", "a.md", []*model.Block{model.NewBlock("one", "Elsewhere")})
		}, false},
		{"another stream", func() error {
			require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: pid, Name: "spring", Parent: "main"}))
			return s.StoreBlocksForItem(ctx, pid, "spring", "a.md", []*model.Block{model.NewBlock("new", "On another stream")})
		}, false},
		{"a word", write(func(b *model.Block) { b.SetSourceText("The first text") }), true},
		{"a placeholder", write(func(b *model.Block) { b.SetSourceRuns(coded("{name}")) }), true},
		{"what the placeholder holds", write(func(b *model.Block) { b.SetSourceRuns(coded("{user.name}")) }), true},
		{"the order", func() error { return s.SetBlockOrder(ctx, pid, "main", "b.md", []string{"two", "one"}) }, true},
		{"one text for another", func() error {
			require.NoError(t, s.DeleteBlock(ctx, pid, "main", first().Block.ID))
			return s.StoreBlocksForItem(ctx, pid, "main", "a.md", []*model.Block{model.NewBlock("three", "The third text")})
		}, true},
		{"a document that goes", func() error { return s.DeleteItem(ctx, pid, "main", "b.md") }, true},
	} {
		_, before := sourceTexts(t, s, query)
		require.NoError(t, tc.write(), tc.what)
		_, after := sourceTexts(t, s, query)
		assert.Equal(t, tc.moves, before != after, tc.what)
	}
}

// The mark a read answers is that of the texts it handed over, when one of them
// is written while it runs.
func TestEachSourceText_MarksWhatItHandedOver(t *testing.T) {
	s, query := markedProject(t)
	texts, before := sourceTexts(t, s, query)
	var got []platstore.SourceText
	mark, err := s.EachSourceText(t.Context(), query, func(text platstore.SourceText) error {
		if got = append(got, text); len(got) == 1 {
			require.NoError(t, s.StoreBlocksForItem(t.Context(), query.ProjectID, "main", "b.md", []*model.Block{model.NewBlock("two", "Written meanwhile")}))
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, texts, got)
	assert.Equal(t, before, mark)
	now, after := sourceTexts(t, s, query)
	assert.NotEqual(t, texts, now)
	assert.NotEqual(t, before, after)
}
