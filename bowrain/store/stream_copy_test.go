package store

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
)

func TestStream_KeepsTheOrderOfTheTexts(t *testing.T) {
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	p := &platstore.Project{Name: "Order", DefaultSourceLanguage: "en"}
	require.NoError(t, s.CreateProject(ctx, p))
	want := []string{"Prices", "Adult", "Child", "Hours", "Monday", "Friday", "Sunday"}
	blocks := make([]*model.Block, len(want))
	for i, text := range want {
		blocks[i] = &model.Block{ID: text, Name: text, Type: "p", Translatable: true}
		if text == "Prices" || text == "Hours" {
			blocks[i].Type = "heading"
		}
		blocks[i].SetSourceText(text)
	}
	require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "a.html", Format: "html", ItemType: "file"}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "a.html", blocks))
	require.NoError(t, s.SetBlockOrder(ctx, p.ID, "main", "a.html", platstore.DocumentOrderKeys(blocks)))
	read := func(stream string) []string {
		got, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: stream, ItemName: "a.html", Order: platstore.BlockOrderDocument})
		require.NoError(t, err)
		var texts []string
		for _, b := range got {
			texts = append(texts, b.Block.SourceText())
		}
		return texts
	}
	require.Equal(t, want, read("main"))
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
	assert.Equal(t, want, read("draft"), "a branch")
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "pr", Parent: "main", Kind: platstore.StreamKindOverlay}))
	require.NoError(t, s.CopyItemsFromParent(ctx, p.ID, "pr", []string{"a.html"}))
	assert.Equal(t, want, read("pr"), "an overlay")
	_, err = s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
	require.NoError(t, err)
	assert.Equal(t, want, read("main"), "the parent after a merge")
}

// Columns of the copied tables that a new stream does not take, with why. Add a
// new column to branchStreamCopies, or name it here.
var notCopiedIntoAStream = map[string]map[string]string{
	"items": {"retired_at": "a retired item is not copied"},
}

func TestStream_CopiesEveryColumn(t *testing.T) {
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	for _, c := range branchStreamCopies {
		copied := strings.Split(strings.ReplaceAll(c.columns+","+c.branchOnly, " ", ""), ",")
		rows, err := s.db.QueryContext(t.Context(),
			`SELECT column_name FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1`, c.table)
		require.NoError(t, err)
		var columns []string
		for rows.Next() {
			var name string
			require.NoError(t, rows.Scan(&name))
			columns = append(columns, name)
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
		require.NotEmpty(t, columns, c.table)
		for _, name := range columns {
			if name == "stream" || name == "written_xid" || name == c.stamp || notCopiedIntoAStream[c.table][name] != "" {
				continue
			}
			assert.Contains(t, copied, name, "%s.%s", c.table, name)
		}
	}
}

// textOnMain is a project of two files on main, each with one text of the
// file's name.
func textOnMain(t *testing.T) (*PostgresStore, *platstore.Project) {
	t.Helper()
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	p := &platstore.Project{Name: "Copy", DefaultSourceLanguage: "en"}
	require.NoError(t, s.CreateProject(t.Context(), p))
	for _, name := range []string{"a.html", "b.html"} {
		b := &model.Block{ID: name, Name: name, Translatable: true}
		b.SetSourceText(name)
		require.NoError(t, s.StoreItem(t.Context(), p.ID, "main", &platstore.Item{Name: name, Format: "html", ItemType: "file"}))
		require.NoError(t, s.StoreBlocksForItem(t.Context(), p.ID, "main", name, []*model.Block{b}))
	}
	return s, p
}

// rowsOf is every row a stream holds in a table, whole, without the columns
// that say which stream it is and when it was copied.
func rowsOf(t *testing.T, s *PostgresStore, projectID, stream, table string, without ...string) []string {
	t.Helper()
	without = append(without, "stream", "updated_at", "written_xid")
	rows, err := s.db.QueryContext(t.Context(),
		`SELECT (to_jsonb(r) - $3::text[])::text FROM `+table+` r WHERE project_id = $1 AND stream = $2 ORDER BY 1`, projectID, stream, without)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var row string
		require.NoError(t, rows.Scan(&row))
		out = append(out, row)
	}
	require.NoError(t, rows.Err())
	return out
}

func TestStream_KeepsADecisionWhole(t *testing.T) {
	s, p := textOnMain(t)
	ctx := t.Context()
	// A value of its own in every column, those added later included.
	columns, err := s.db.QueryContext(ctx,
		`SELECT column_name, data_type FROM information_schema.columns
		 WHERE table_schema = current_schema() AND table_name = 'unit_decisions' AND column_name <> ALL($1)`,
		[]string{"project_id", "stream", "item_name", "written_xid", "updated_at"})
	require.NoError(t, err)
	names, values := "project_id, stream, item_name", "$1, 'main', 'a.html'"
	for columns.Next() {
		var name, kind string
		require.NoError(t, columns.Scan(&name, &kind))
		value, ok := map[string]string{
			"text": "'" + name + "'", "integer": "7", "boolean": "TRUE",
			"jsonb": `'["` + name + `"]'`, "timestamp with time zone": "'2026-12-01T09:00:00Z'",
		}[kind]
		require.True(t, ok, "give %s (%s) a value", name, kind)
		names, values = names+", "+name, values+", "+value
	}
	require.NoError(t, columns.Err())
	require.NoError(t, columns.Close())
	_, err = s.db.ExecContext(ctx, `INSERT INTO unit_decisions (`+names+`) VALUES (`+values+`)`, p.ID)
	require.NoError(t, err)

	want := rowsOf(t, s, p.ID, "main", "unit_decisions")
	require.Len(t, want, 1)
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
	assert.Equal(t, want, rowsOf(t, s, p.ID, "draft", "unit_decisions"), "a branch")

	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "pr", Parent: "main", Kind: platstore.StreamKindOverlay}))
	require.NoError(t, s.CopyItemsFromParent(ctx, p.ID, "pr", []string{"a.html"}))
	reviewed := []string{"reviewed_by", "reviewed_at"}
	assert.Equal(t, rowsOf(t, s, p.ID, "main", "unit_decisions", reviewed...), rowsOf(t, s, p.ID, "pr", "unit_decisions", reviewed...), "an overlay")
	of, err := s.DecisionProvenance(ctx, p.ID, "pr")
	require.NoError(t, err)
	for _, d := range of {
		assert.Empty(t, d.ReviewedBy, "nobody decided on the overlay")
		assert.Zero(t, d.ReviewedAt, "nobody decided on the overlay")
	}

	_, err = s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
	require.NoError(t, err)
	assert.Equal(t, want, rowsOf(t, s, p.ID, "main", "unit_decisions"), "the parent after a merge")
}

func TestMergeStream_KeepsWhatHappenedOnTheParent(t *testing.T) {
	s, p := textOnMain(t)
	ctx := t.Context()
	for _, q := range []string{
		`INSERT INTO block_history (project_id, stream, block_id, locale, change_type, text, author, created_at)
			VALUES ($1, 'main', 'a.html', 'nb', 'target_added', 'en', 'ida', '2026-12-01T09:00:00Z')`,
		`INSERT INTO proposed_source_changes (id, workspace_id, project_id, stream, item_name, block_id, kind, original_source, proposed_source, status, unit)
			VALUES ('fix', '', $1, 'main', 'a.html', 'a.html', 'text', 'a.html', 'better', 'open', 'a.html')`,
		`INSERT INTO block_conflicts (id, project_id, stream, block_id, field, status, server_revision)
			VALUES ('both', $1, 'main', 'b.html', 'source', 'open', 'r2')`,
	} {
		_, err := s.db.ExecContext(ctx, q, p.ID)
		require.NoError(t, err)
	}
	history, proposals, conflicts := rowsOf(t, s, p.ID, "main", "block_history"), rowsOf(t, s, p.ID, "main", "proposed_source_changes"), rowsOf(t, s, p.ID, "main", "block_conflicts")
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
	_, err := s.db.ExecContext(ctx, `INSERT INTO block_history (project_id, stream, block_id, locale, change_type, text, author, created_at)
		VALUES ($1, 'draft', 'a.html', 'nb', 'target_modified', 'to', 'ola', '2026-12-02T09:00:00Z')`, p.ID)
	require.NoError(t, err)

	_, err = s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
	require.NoError(t, err)
	assert.Subset(t, rowsOf(t, s, p.ID, "main", "block_history"), history)
	assert.Equal(t, proposals, rowsOf(t, s, p.ID, "main", "proposed_source_changes"))
	assert.Equal(t, conflicts, rowsOf(t, s, p.ID, "main", "block_conflicts"))
	got, err := s.GetBlockHistory(ctx, p.ID, "main", "a.html", "nb", 0)
	require.NoError(t, err)
	var texts []string
	for _, h := range got {
		texts = append(texts, h.Text+" by "+h.Author)
	}
	assert.Equal(t, []string{"to by ola", "en by ida"}, texts, "the branch's edits follow the parent's")

	_, err = s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
	require.ErrorContains(t, err, "has moved since", "a branch merges once")
}

func TestMergeStream_LapsesAnApprovalOfAReplacedSource(t *testing.T) {
	s, p := textOnMain(t)
	ctx := t.Context()
	_, err := s.db.ExecContext(ctx, `INSERT INTO proposed_source_changes (id, workspace_id, project_id, stream, item_name, block_id, kind, unit, source_revision)
		SELECT 'approve ' || item_name, '', project_id, stream, item_name, id, 'approve', source_id, source_revision FROM blocks WHERE project_id = $1`, p.ID)
	require.NoError(t, err)
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
	_, err = s.db.ExecContext(ctx, `UPDATE blocks SET source_revision = 'other' WHERE project_id = $1 AND stream = 'draft' AND item_name = 'a.html'`, p.ID)
	require.NoError(t, err)
	_, err = s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
	require.NoError(t, err)
	var statuses string
	require.NoError(t, s.db.QueryRowContext(ctx, `SELECT string_agg(id || ' ' || status, ', ' ORDER BY id) FROM proposed_source_changes WHERE project_id = $1`, p.ID).Scan(&statuses))
	assert.Equal(t, "approve a.html lapsed, approve b.html open", statuses)
}

// What people proposed on a stream, and what its pushes left open, comes to the
// parent with the texts it is about. The parent keeps its own beside it.
func TestMergeStream_BringsTheQuestionsOfTheStream(t *testing.T) {
	s, p := textOnMain(t)
	ctx := t.Context()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := s.db.ExecContext(ctx, q, append([]any{p.ID}, args...)...)
		require.NoError(t, err)
	}
	conflict := func(id, stream, block, status, wording string) {
		t.Helper()
		exec(`INSERT INTO block_conflicts (id, project_id, stream, block_id, field, status, server_revision, pushed_revision, pushed_source)
			VALUES ($2, $1, $3, $4, 'source', $5, 'r', $6, $7)`, id, stream, block, status, id, `[{"text":"`+wording+`"}]`)
	}
	var a, b, unit, held string
	require.NoError(t, s.db.QueryRowContext(ctx, `SELECT a.id, b.id, a.source_id, a.source_revision FROM blocks a JOIN blocks b USING (project_id, stream)
		WHERE a.project_id = $1 AND a.item_name = 'a.html' AND b.item_name = 'b.html'`, p.ID).Scan(&a, &b, &unit, &held))
	propose := func(id, stream, kind, status, revision, wording string) {
		t.Helper()
		exec(`INSERT INTO proposed_source_changes (id, workspace_id, project_id, stream, item_name, block_id, unit, kind, status, source_revision, original_source, proposed_source)
			VALUES ($2, 'w', $1, $3, 'a.html', $4, $5, $6, $7, $8, 'a.html', $9)`, id, stream, a, unit, kind, status, revision, wording)
	}
	propose("m-fix", "main", "text-fix", "open", "", "one wording")
	propose("m-approve", "main", "approve", "open", held, "")
	conflict("m-a", "main", a, "open", "the file of main")

	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
	propose("s-fix", "draft", "text-fix", "open", "", "another wording")
	propose("s-approve", "draft", "approve", "open", held, "")
	propose("s-other", "draft", "approve", "open", "another revision", "")
	propose("s-declined", "draft", "approve", "rejected", held, "")
	conflict("s-a", "draft", a, "open", "the file of the stream")
	conflict("s-answered", "draft", a, "resolved", "an earlier file of the stream")
	conflict("s-b", "draft", b, "open", "the other file")
	for _, proposal := range []string{"s-fix", "s-approve"} {
		exec(`INSERT INTO tasks (id, workspace_id, project_id, stream, type, title, created_by, data)
			VALUES ($2::text, 'w', $1, 'draft', 'source_review', 't', 'system', jsonb_build_object('proposal_id', $2::text))`, proposal)
	}
	tasks := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		for _, id := range []string{"s-fix", "s-approve"} {
			var stream, status string
			require.NoError(t, s.db.QueryRowContext(ctx, `SELECT stream, status FROM tasks WHERE id = $1`, id).Scan(&stream, &status))
			out[id] = stream + " " + status
		}
		return out
	}

	_, err := s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{DryRun: true})
	require.NoError(t, err)
	proposals := NewSourceProposalStore(s.db.DB)
	open := func(stream string) []string {
		t.Helper()
		var out []string
		list, err := proposals.ListOpenAfter(ctx, p.ID, stream, []SourceProposalKind{SourceProposalTextFix, SourceProposalApprove}, nil, 10)
		require.NoError(t, err)
		for _, q := range list {
			out = append(out, q.ID+" "+q.ProposedSource)
		}
		conflicts, err := s.ListOpenConflicts(ctx, p.ID, stream, platstore.SourceEditor{}, nil, 10)
		require.NoError(t, err)
		for _, c := range conflicts {
			out = append(out, c.ID+" "+model.RunsText(c.PushedSource))
		}
		return out
	}
	ofMain := []string{"m-fix one wording", "m-approve ", "m-a the file of main"}
	require.ElementsMatch(t, ofMain, open("main"), "a dry run moves nothing")

	_, err = s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
	require.NoError(t, err)
	assert.ElementsMatch(t, append(ofMain, "s-fix another wording", "s-other ", "s-b the other file"), open("main"))
	assert.ElementsMatch(t, []string{"s-approve ", "s-a the file of the stream"}, open("draft"), "main asks the same already")
	assert.Contains(t, strings.Join(rowsOf(t, s, p.ID, "main", "proposed_source_changes"), ""), "s-declined", "what was declined stays declined")
	assert.Contains(t, strings.Join(rowsOf(t, s, p.ID, "main", "block_conflicts"), ""), "s-answered")
	assert.Equal(t, map[string]string{"s-fix": "main open", "s-approve": "draft open"}, tasks(), "a task goes where its proposal is")
	require.NoError(t, s.DeleteStream(ctx, p.ID, "draft"))
	assert.Equal(t, map[string]string{"s-fix": "main open", "s-approve": "draft completed"}, tasks())
}

func TestMergeStream_RefusesAnOverlay(t *testing.T) {
	s, p := textOnMain(t)
	ctx := t.Context()
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "pr", Parent: "main", Kind: platstore.StreamKindOverlay}))
	require.NoError(t, s.CopyItemsFromParent(ctx, p.ID, "pr", []string{"a.html"}))
	want := rowsOf(t, s, p.ID, "main", "blocks")
	require.Len(t, want, 2)
	_, err := s.MergeStream(ctx, p.ID, "pr", platstore.MergeOptions{})
	require.ErrorContains(t, err, "is a preview")
	assert.Equal(t, want, rowsOf(t, s, p.ID, "main", "blocks"), "an overlay holds only the files it changes")
}

// Each table a merge replaces says of every row which transaction wrote it last,
// so no change on the parent can go unnoticed. A trigger that fires on every
// write keeps it in written_xid. A table without that column is named with why
// its row version answers.
func TestMergeStream_EveryReplacedTableTellsOfAChange(t *testing.T) {
	byRowVersion := map[string]string{
		"annotations":         "no write of a note runs in a savepoint",
		"overlays_ext":        "no write of an overlay runs in a savepoint",
		"edition_writers":     "a push writes it outside a savepoint",
		"translation_credits": "a push writes it outside a savepoint",
	}
	s, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	for _, c := range branchStreamCopies {
		if c.ofFiles {
			continue
		}
		var column, trigger bool
		// tgtype 23 is a row trigger before every insert and update.
		require.NoError(t, s.db.QueryRowContext(t.Context(), `SELECT
			EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1 AND column_name = 'written_xid'),
			EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = $1::regclass AND tgname = $1 || '_written_xid' AND tgtype = 23 AND tgenabled = 'O' AND tgqual IS NULL AND tgattr = '')`,
			c.table).Scan(&column, &trigger))
		if byRowVersion[c.table] != "" {
			assert.True(t, c.rowVersion && !column, "%s answers by its row version", c.table)
			continue
		}
		assert.True(t, !c.rowVersion && column && trigger, "%s has no answer to what changed on the parent", c.table)
	}
}

// Work on the parent that the branch does not hold refuses the merge, whatever
// it changed.
func TestMergeStream_RefusesOverLaterWorkOnTheParent(t *testing.T) {
	const block = ` FROM blocks WHERE project_id = $1 AND stream = 'main' AND item_name = 'a.html'`
	for name, work := range map[string]string{
		"a decision": `INSERT INTO unit_decisions (project_id, stream, item_name, unit, variant, review_state, note, updated)
			VALUES ($1, 'main', 'a.html', 'a.html', 'fr', 'rejected', 'Wrong word', '')`,
		"a decision undone":  `DELETE FROM unit_decisions WHERE project_id = $1 AND stream = 'main'`,
		"a note":             `INSERT INTO annotations (project_id, stream, block_id, kind, payload) SELECT project_id, stream, id, 'comment', '[]'` + block,
		"a note edited":      `UPDATE annotations SET payload = '["other"]' WHERE project_id = $1 AND stream = 'main'`,
		"a note removed":     `DELETE FROM annotations WHERE project_id = $1 AND stream = 'main'`,
		"an overlay":         `INSERT INTO overlays_ext (project_id, stream, block_id, kind, payload) SELECT project_id, stream, id, 'x/other', '{}'` + block,
		"a pre-review":       `UPDATE pre_reviews SET score = 1 WHERE project_id = $1 AND stream = 'main'`,
		"the codes":          `UPDATE translations SET target_json = '{"other": 1}' WHERE project_id = $1 AND stream = 'main'`,
		"a removed language": `DELETE FROM translations WHERE project_id = $1 AND stream = 'main'`,
		"the order":          `UPDATE blocks SET position = position + 1 WHERE project_id = $1 AND stream = 'main'`,
		"a file's settings":  `UPDATE items SET properties = '{"other": "1"}' WHERE project_id = $1 AND stream = 'main'`,
		"an empty file":      `DELETE FROM items WHERE project_id = $1 AND stream = 'main' AND name = 'empty.html'`,
	} {
		t.Run(name, func(t *testing.T) {
			s, p := textOnMain(t)
			ctx := t.Context()
			require.NoError(t, s.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "empty.html", Format: "html", ItemType: "file"}))
			for _, q := range []string{
				`INSERT INTO unit_decisions (project_id, stream, item_name, unit, variant, review_state, updated) VALUES ($1, 'main', 'a.html', 'a.html', 'nb', 'established', '')`,
				`INSERT INTO annotations (project_id, stream, block_id, kind, payload) SELECT project_id, stream, id, 'note', '[]'` + block,
				`INSERT INTO translations (project_id, stream, block_id, locale, text, target_json) SELECT project_id, stream, id, 'nb', 'a', '{}'` + block,
				`INSERT INTO pre_reviews (project_id, stream, block_id, locale, score, reviewer, reasons, revision, created_at) SELECT project_id, stream, id, 'nb', 0.5, '', '[]', '', NOW()` + block,
			} {
				_, err := s.db.ExecContext(ctx, q, p.ID)
				require.NoError(t, err)
			}
			require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
			_, err := s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{DryRun: true})
			require.NoError(t, err, "nothing changed yet")
			res, err := s.db.ExecContext(ctx, work, p.ID)
			require.NoError(t, err)
			n, err := res.RowsAffected()
			require.NoError(t, err)
			require.Positive(t, n)
			assertMergeRefused(t, s, p.ID)
		})
	}
}

// assertMergeRefused checks that main has moved for the stream "draft", and that
// asking leaves main as it is.
func assertMergeRefused(t *testing.T, s *PostgresStore, projectID string) {
	t.Helper()
	held := func() map[string][]string {
		out := map[string][]string{}
		for _, c := range branchStreamCopies {
			out[c.table] = rowsOf(t, s, projectID, "main", c.table)
		}
		return out
	}
	want := held()
	for _, dry := range []bool{true, false} {
		_, err := s.MergeStream(t.Context(), projectID, "draft", platstore.MergeOptions{DryRun: dry})
		require.ErrorContains(t, err, "has moved since")
	}
	assert.Equal(t, want, held())
}

func TestMergeStream_RefusesOverAChangedAccess(t *testing.T) {
	for name, set := range map[string][2]string{"access": {BlockAccessRestricted, ""}, "owner": {BlockAccessOpen, "ida"}} {
		t.Run(name, func(t *testing.T) {
			s, p := textOnMain(t)
			ctx := t.Context()
			var block string
			require.NoError(t, s.db.QueryRowContext(ctx, `SELECT id FROM blocks WHERE project_id = $1 AND stream = 'main' AND item_name = 'a.html'`, p.ID).Scan(&block))
			require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
			require.NoError(t, s.SetBlockAccess(ctx, p.ID, "main", block, set[0], set[1]))
			assertMergeRefused(t, s, p.ID)
		})
	}
}

// A write that begins before the branch is created and ends after it is in no
// copy, and the merge must know.
func TestMergeStream_RefusesOverAWriteTheBranchDidNotSee(t *testing.T) {
	for name, work := range map[string]string{
		"written": `INSERT INTO unit_decisions (project_id, stream, item_name, unit, variant, review_state, updated, updated_at)
			VALUES ($1, 'main', 'a.html', 'a.html', 'nb', 'rejected', '', $2)`,
		"noted": `INSERT INTO annotations (project_id, stream, block_id, kind, payload, updated_at)
			SELECT project_id, stream, id, 'note', '[]', $2 FROM blocks WHERE project_id = $1 AND stream = 'main' AND item_name = 'a.html'`,
	} {
		t.Run(name, func(t *testing.T) {
			s, p := textOnMain(t)
			ctx := t.Context()
			tx, err := s.db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer tx.Rollback() //nolint:errcheck // no-op after Commit
			_, err = tx.ExecContext(ctx, work, p.ID, time.Now().UTC())
			require.NoError(t, err)
			require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
			require.NoError(t, tx.Commit())
			assertMergeRefused(t, s, p.ID)
		})
	}
}

// A stream that does not say which state it copied cannot be compared.
func TestMergeStream_RefusesABranchOfAnUnknownState(t *testing.T) {
	s, p := textOnMain(t)
	ctx := t.Context()
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
	st, err := s.GetStream(ctx, p.ID, "draft")
	require.NoError(t, err)
	st.Description = "edited"
	st.Properties = nil
	require.NoError(t, s.UpdateStream(ctx, st))
	_, err = s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{DryRun: true})
	require.NoError(t, err, "an edit of the stream keeps what it copied")
	for _, state := range []string{
		`'{}'`,
		// A database restored from a dump into another cluster, which counts
		// its transactions anew.
		`jsonb_set(properties::jsonb, '{branched_at}', to_jsonb(jsonb_set((properties::jsonb->>'branched_at')::jsonb, '{cluster}', '"another"')::text))::text`,
		`jsonb_set(properties::jsonb, '{branched_at}', to_jsonb(jsonb_set((properties::jsonb->>'branched_at')::jsonb, '{snapshot}', '"900000000000:900000000000:"')::text))::text`,
	} {
		var before string
		require.NoError(t, s.db.QueryRowContext(ctx, `SELECT properties FROM streams WHERE project_id = $1 AND name = 'draft'`, p.ID).Scan(&before))
		_, err = s.db.ExecContext(ctx, `UPDATE streams SET properties = `+state+` WHERE project_id = $1 AND name = 'draft'`, p.ID)
		require.NoError(t, err)
		_, err = s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
		require.ErrorContains(t, err, "create the stream again")
		_, err = s.db.ExecContext(ctx, `UPDATE streams SET properties = $2 WHERE project_id = $1 AND name = 'draft'`, p.ID, before)
		require.NoError(t, err)
	}
	_, err = s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
	require.NoError(t, err)
}

// The files of a stream are in the collections of main, a new file too. One the
// stream declares otherwise is its own until the merge, which leaves main's as
// main declares it.
func TestStream_SeesTheCollectionsOfMain(t *testing.T) {
	s, p := textOnMain(t)
	ctx := t.Context()
	collection := func(id, name, stream string) {
		t.Helper()
		require.NoError(t, s.CreateCollection(ctx, &platstore.Collection{ID: id, ProjectID: p.ID, Name: name, Stream: stream}))
	}
	seen := func(stream string) []string {
		t.Helper()
		list, err := s.ListCollections(ctx, p.ID, stream)
		require.NoError(t, err)
		var out []string
		for _, c := range list {
			out = append(out, c.ID)
			byName, err := s.GetCollectionByName(ctx, p.ID, c.Name, stream)
			require.NoError(t, err)
			assert.Equal(t, c.ID, byName.ID)
		}
		return out
	}
	of := func(stream, item string) string {
		t.Helper()
		row, err := s.GetItem(ctx, p.ID, stream, item)
		require.NoError(t, err)
		return row.CollectionID
	}
	file := func(stream, item, id string) {
		t.Helper()
		require.NoError(t, s.StoreItem(ctx, p.ID, stream, &platstore.Item{Name: item, Format: "html", ItemType: "file", CollectionID: id}))
	}
	collection("c-all", "all", "")
	collection("c-docs", "docs", "main")
	file("main", "a.html", "c-docs")
	for _, st := range []platstore.Stream{
		{Name: "draft", Parent: "main"}, {Name: "deep", Parent: "draft"}, {Name: "pr", Parent: "main", Kind: platstore.StreamKindOverlay},
	} {
		st.ProjectID = p.ID
		require.NoError(t, s.CreateStream(ctx, &st))
		assert.Equal(t, []string{"c-all", "c-docs"}, seen(st.Name), st.Name)
	}

	collection("d-docs", "docs", "draft")
	collection("d-new", "new", "draft")
	file("draft", "c.html", "d-new")
	assert.Equal(t, []string{"c-all", "d-docs", "d-new"}, seen("draft"))
	assert.Equal(t, []string{"c-all", "d-docs", "d-new"}, seen("deep"))
	assert.Equal(t, []string{"c-all", "c-docs"}, seen("main"))
	assert.Equal(t, []string{"d-docs", "c-docs"}, []string{of("draft", "a.html"), of("main", "a.html")})
	assert.Equal(t, "d-docs", of("deep", "a.html"), "a stream made from the stream follows it")

	_, err := s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
	require.NoError(t, err)
	brought := of("main", "c.html")
	assert.NotEqual(t, "d-new", brought)
	assert.Equal(t, []string{"c-all", "c-docs", brought}, seen("main"))
	assert.Equal(t, "c-docs", of("main", "a.html"))
	assert.Equal(t, []string{"c-all", "d-docs", "d-new"}, seen("draft"))

	// A file copied from the parent goes to the collection the preview has by
	// that name. Between two of one name it stays where it is.
	collection("p-docs", "docs", "pr")
	collection("twin-1", "twin", "")
	collection("twin-2", "twin", "")
	file("main", "b.html", "twin-1")
	file("main", "t.html", "twin-2")
	require.NoError(t, s.CopyItemsFromParent(ctx, p.ID, "pr", []string{"a.html", "b.html", "t.html"}))
	assert.Equal(t, []string{"p-docs", "twin-1", "twin-2"}, []string{of("pr", "a.html"), of("pr", "b.html"), of("pr", "t.html")})

	// A merge made by an earlier server left files of main in a collection of
	// the stream.
	collection("old", "old", "draft")
	file("main", "b.html", "old")
	require.NoError(t, s.DeleteStream(ctx, p.ID, "draft"))
	assert.Equal(t, "c-docs", of("deep", "a.html"), "without the stream between, main's is the nearest")
	_, err = s.GetCollection(ctx, p.ID, "d-docs")
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = s.GetCollection(ctx, p.ID, "old")
	require.NoError(t, err)
}

// A stream takes over who wrote its translations, also when its name or its file
// was there before.
func TestStream_TakesOverWhoWroteItsTranslations(t *testing.T) {
	s, p := textOnMain(t)
	ctx := t.Context()
	for _, q := range []string{
		`INSERT INTO edition_writers (project_id, stream, item_name, unit, variant, revision, author) VALUES ($1, 'main', 'a.html', 'a.html', 'nb', 'r1', 'ada')`,
		`INSERT INTO translation_credits (project_id, stream, block_id, variant, revision, author)
			SELECT project_id, stream, id, 'nb', 'r1', 'ida' FROM blocks WHERE project_id = $1 AND item_name = 'a.html'`,
	} {
		_, err := s.db.ExecContext(ctx, q, p.ID)
		require.NoError(t, err)
	}
	writers := func(stream string) []string {
		return append(rowsOf(t, s, p.ID, stream, "edition_writers"), rowsOf(t, s, p.ID, stream, "translation_credits")...)
	}
	want := writers("main")
	require.Len(t, want, 2)

	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
	assert.Equal(t, want, writers("draft"))
	require.NoError(t, s.DeleteStream(ctx, p.ID, "draft"))
	assert.Empty(t, writers("draft"), "a deleted stream leaves nothing")

	// A server before this one left the rows of a deleted stream.
	_, err := s.db.ExecContext(ctx, `INSERT INTO edition_writers (project_id, stream, item_name, unit, variant, revision, author)
		VALUES ($1, 'draft', 'a.html', 'a.html', 'nb', 'r0', 'ola'), ($1, 'pr', 'a.html', 'a.html', 'nb', 'r0', 'ola')`, p.ID)
	require.NoError(t, err)
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
	assert.Equal(t, want, writers("draft"))
	_, err = s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
	require.NoError(t, err)
	assert.Equal(t, want, writers("main"))

	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "pr", Parent: "main", Kind: platstore.StreamKindOverlay}))
	assert.Empty(t, writers("pr"))
	for range 2 {
		require.NoError(t, s.CopyItemsFromParent(ctx, p.ID, "pr", []string{"a.html"}))
		assert.Equal(t, want, writers("pr"))
		require.NoError(t, s.DeleteItem(ctx, p.ID, "pr", "a.html"))
	}
}

// Who wrote a translation is asked of every stream it came through.
func TestLastTargetAuthors_OfAStreamOfAStream(t *testing.T) {
	s, p := textOnMain(t)
	ctx := t.Context()
	write := func(stream, who, text string) string {
		blocks, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: stream, ItemName: "a.html"})
		require.NoError(t, err)
		require.Len(t, blocks, 1)
		blocks[0].Block.SetTargetText("nb", text)
		require.NoError(t, s.StoreBlocks(WithChangeContext(ctx, ChangeContext{Actor: who}), p.ID, stream, []*model.Block{blocks[0].Block}))
		return blocks[0].Block.ID
	}
	author := func(stream, block string) string {
		got, err := s.LastTargetAuthors(ctx, p.ID, stream, []string{block}, []string{"nb"})
		require.NoError(t, err)
		return got[platstore.TargetRef{BlockID: block, Locale: "nb"}]
	}
	id := write("main", "ada", "en")
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "one", Parent: "main"}))
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "two", Parent: "one"}))
	write("main", "bo", "to")
	assert.Equal(t, "bo", author("main", id))
	assert.Equal(t, "ada", author("one", id), "the stream still holds ada's wording")
	assert.Equal(t, "ada", author("two", id))
	write("one", "cam", "tre")
	assert.Equal(t, "cam", author("one", id))
	assert.Equal(t, "ada", author("two", id))
	write("two", "", "tre")
	write("main", "eve", "tre")
	assert.Equal(t, "cam", author("two", id), "the wording is the one cam wrote on the stream it came from")
	write("two", "", "fire")
	assert.Empty(t, author("two", id))
	write("two", "dag", "fem")
	assert.Equal(t, "dag", author("two", id))
}

// A file the parent retired comes back with a branch that holds one at its path,
// and keeps the decisions the branch has none of its own for.
func TestMergeStream_AReturnedFileKeepsItsDecisions(t *testing.T) {
	s, p := textOnMain(t)
	ctx := t.Context()
	decide := func(stream, variant, note string) {
		_, err := s.db.ExecContext(ctx, `INSERT INTO unit_decisions (project_id, stream, item_id, item_name, unit, variant, review_state, note, updated)
			SELECT project_id, stream, id, name, 'a.html', $3, 'rejected', $4, '' FROM items WHERE project_id = $1 AND stream = $2 AND name = 'a.html'`, p.ID, stream, variant, note)
		require.NoError(t, err)
	}
	decide("main", "nb", "main says")
	decide("main", "fr", "main says")
	_, err := s.db.ExecContext(ctx, `UPDATE items SET retired_at = NOW() WHERE project_id = $1 AND stream = 'main' AND name = 'a.html'`, p.ID)
	require.NoError(t, err)
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
	require.NoError(t, s.StoreItem(ctx, p.ID, "draft", &platstore.Item{Name: "a.html", Format: "html", ItemType: "file"}))
	decide("draft", "fr", "the branch says")

	_, err = s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
	require.NoError(t, err)
	var got string
	require.NoError(t, s.db.QueryRowContext(ctx, `SELECT string_agg(d.variant || ': ' || d.note, ', ' ORDER BY d.variant)
		FROM unit_decisions d JOIN items i ON i.project_id = d.project_id AND i.stream = d.stream AND i.id = d.item_id AND i.retired_at IS NULL
		WHERE d.project_id = $1 AND d.stream = 'main'`, p.ID).Scan(&got))
	assert.Equal(t, "fr: the branch says, nb: main says", got)
}

func TestMergeStream_WaitsForAPushToTheParent(t *testing.T) {
	s, p := textOnMain(t)
	ctx := t.Context()
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
	push, err := s.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer push.Rollback() //nolint:errcheck // no-op after Commit
	require.NoError(t, lockStream(ctx, push, p.ID, "main", true))
	merged := make(chan error, 1)
	go func() {
		_, err := s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
		merged <- err
	}()
	require.Eventually(t, func() bool {
		var waiting int
		err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&waiting)
		return err == nil && waiting == 1
	}, 20*time.Second, 10*time.Millisecond, "the merge waits for the push")
	var block string
	require.NoError(t, push.QueryRowContext(ctx, `UPDATE blocks SET source_revision = 'pushed' WHERE project_id = $1 AND stream = 'main' AND item_name = 'a.html' RETURNING id`, p.ID).Scan(&block))
	require.NoError(t, logChange(ctx, push, p.ID, "main", block, "source_modified", "", ""))
	require.NoError(t, push.Commit())
	require.ErrorContains(t, <-merged, "has moved since")
	var revision string
	require.NoError(t, s.db.QueryRowContext(ctx, `SELECT source_revision FROM blocks WHERE project_id = $1 AND stream = 'main' AND item_name = 'a.html'`, p.ID).Scan(&revision))
	assert.Equal(t, "pushed", revision)
}

// An error in the middle of a merge leaves the parent as it was, and one in the
// middle of a branch leaves no stream.
func TestStream_AFailedCopyLeavesNothingHalf(t *testing.T) {
	s, p := textOnMain(t)
	ctx := t.Context()
	refuse := func(stream string) {
		_, err := s.db.ExecContext(ctx, `DROP TRIGGER IF EXISTS refuse ON unit_decisions;
			CREATE OR REPLACE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN RAISE EXCEPTION 'refused'; END $f$;
			CREATE TRIGGER refuse BEFORE INSERT ON unit_decisions FOR EACH ROW WHEN (NEW.stream = '`+stream+`') EXECUTE FUNCTION refuse()`)
		require.NoError(t, err)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO unit_decisions (project_id, stream, item_name, unit, variant, note, updated)
		VALUES ($1, 'main', 'a.html', 'a.html', 'nb', 'Wrong word', '')`, p.ID)
	require.NoError(t, err)

	refuse("draft")
	require.ErrorContains(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}), "refused")
	_, err = s.GetStream(ctx, p.ID, "draft")
	require.ErrorIs(t, err, sql.ErrNoRows)
	assert.Empty(t, rowsOf(t, s, p.ID, "draft", "blocks"))

	refuse("main")
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
	b := &model.Block{ID: "new", Name: "new", Translatable: true}
	b.SetSourceText("new")
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "draft", "a.html", []*model.Block{b}))
	tables := []string{"items", "blocks", "unit_decisions", "block_history", "change_log"}
	before := map[string][]string{}
	for _, table := range tables {
		before[table] = rowsOf(t, s, p.ID, "main", table)
	}
	_, err = s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{})
	require.ErrorContains(t, err, "refused")
	for _, table := range tables {
		assert.Equal(t, before[table], rowsOf(t, s, p.ID, "main", table), table)
	}
}

// Every text a merge brings is in the parent's change log, so a pull of the
// parent brings it too.
func TestMergeStream_LogsEveryChange(t *testing.T) {
	s, p := textOnMain(t)
	ctx := t.Context()
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "draft", Parent: "main"}))
	const more = MaxChangesPerRequest + 5
	_, err := s.db.ExecContext(ctx, `INSERT INTO change_log (project_id, stream, block_id, change_type, logged_at)
		SELECT $1, 'draft', 'b' || n, c, NOW() FROM generate_series(1, $2::int) n, unnest(ARRAY['source_added', 'target_added']) c`, p.ID, more)
	require.NoError(t, err)
	from, err := s.LatestCursor(ctx, p.ID, "main")
	require.NoError(t, err)
	for _, dry := range []bool{true, false} {
		got, err := s.MergeStream(ctx, p.ID, "draft", platstore.MergeOptions{DryRun: dry})
		require.NoError(t, err)
		assert.Equal(t, more, got.MergedBlocks)
		assert.Len(t, got.Changes, MaxChangesPerRequest)
	}
	var logged int
	require.NoError(t, s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT block_id) FROM change_log WHERE project_id = $1 AND stream = 'main' AND seq > $2`, p.ID, from).Scan(&logged))
	assert.Equal(t, more, logged)
}
