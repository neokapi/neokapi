package store_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/migrations"
	"github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

// Tables with a stream that a new stream does not take, with why.
var notCopied = map[string]string{
	"stream_members": "who works on that stream",
	"stream_tags":    "a tag names one state of one stream",

	"change_log":         "the log of what one stream did: base_cursor is where a stream leaves its parent's",
	"change_log_archive": "older rows of change_log",
	"activities":         "the feed of what happened on a stream",
	"block_history":      "the edits made on a stream: a merge adds them to the parent's, and who wrote what a stream took over is asked of its parent (takenOverFrom)",
	"voice_days":         "a stream's score by day",

	"proposed_source_changes": "a proposal waits for a decision on the stream it was made on, and comes to the parent with a merge (bringQuestions)",
	"block_conflicts":         "a conflict is between one push and the stream it went to, and comes to the parent with a merge (bringQuestions)",
	"tasks":                   "a task asks for work on one stream",
	"kg_pilots":               "a trial of proposed changes names the streams it runs on",

	"project_governance":    "a push writes it for main alone, and every stream reads main's (GetProjectGovernance)",
	"collections":           "a stream sees those of the streams it was made from (collectionStreams)",
	"assets":                "a push sends the assets of its files",
	"block_asset_refs":      "nothing writes it",
	"voice_scores":          "nothing writes it",
	"tb_concepts":           "terms belong to the workspace, and the stream says where one was proposed",
	"tb_relations":          "relations between terms belong to the workspace",
	"tm_entries":            "content memory belongs to the workspace, and the stream says where an entry came from",
	"decision_texts":        "what one decision led to, on the stream it was made on",
	"decision_checks":       "which texts a decision was compared with, on the stream it was made on",
	"check_redrafts":        "the drafts of one stream that failed a check",
	"translation_jobs":      "the work queued for a stream",
	"convergence_activity":  "the work done on a stream",
	"convergence_runs":      "the work done on a stream",
	"convergence_streams":   "the state of a stream's work",
	"convergence_work":      "the state of a stream's work",
	"block_texts":           "derived from blocks and translations by a trigger",
	"context_reach":         "derived from the content of the stream",
	"item_check_tallies":    "derived from the content of the stream",
	"item_coordinates":      "derived from the files of the stream",
	"item_coordinate_state": "derived from the files of the stream",
	"review_deck_facts":     "derived from the content of the stream",
	"review_plan_snapshots": "derived from the content of the stream",
	"ship_feed":             "derived from the content of the stream",
	"ship_gate_failures":    "derived from the content of the stream",
	"ship_verdicts":         "derived from the content of the stream",
	"stream_estimates":      "derived from the content of the stream",
}

// Tables with a stream whose rows stay when the stream is deleted, with why.
var notErased = map[string]string{
	"stream_members":     "goes with the stream's row, on its foreign key",
	"stream_tags":        "goes with the stream's row, on its foreign key",
	"activities":         "the project's feed keeps what happened",
	"translation_jobs":   "the workspace's record of the work a job did and what it used: a job that is still queued finds no text",
	"collections":        "goes too, except one that a file of another stream still names (eraseStream)",
	"tasks":              "stays as the record of who was asked, and an open one is closed (eraseStream)",
	"kg_pilots":          "a trial of proposed changes names its streams until a person takes them off",
	"tb_concepts":        "terms belong to the workspace",
	"tb_relations":       "relations between terms belong to the workspace",
	"tm_entries":         "content memory belongs to the workspace",
	"change_log_archive": "nothing reads it",
	"block_asset_refs":   "nothing writes it",
	"voice_scores":       "nothing writes it",
}

// Every table with a stream says what a new stream takes of it and what a
// deleted one leaves in it. A new table is added to branchStreamCopies or named
// in notCopied, and to erasedWithAStream or named in notErased.
func TestEveryTableOfAStreamIsCopiedAndErasedOrSaysWhyNot(t *testing.T) {
	db := pgtest.NewTestDB(t)
	require.NoError(t, migrations.Apply(db, nil))
	rows, err := db.QueryContext(t.Context(), `SELECT c.relname FROM pg_class c JOIN pg_attribute a ON a.attrelid = c.oid
		WHERE c.relnamespace = current_schema()::regnamespace AND c.relkind IN ('r', 'p') AND NOT c.relispartition
		  AND a.attname = 'stream' AND NOT a.attisdropped ORDER BY 1`)
	require.NoError(t, err)
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		tables = append(tables, name)
	}
	require.NoError(t, rows.Err())

	for _, does := range []struct {
		what   string
		tables []string
		not    map[string]string
	}{
		{"taken by a new stream", store.TablesAStreamCopies(), notCopied},
		{"erased with a stream", store.TablesErasedWithAStream(), notErased},
	} {
		said := does.tables
		for table := range does.not {
			said = append(said, table)
		}
		assert.ElementsMatch(t, tables, said, "each table is %s or named with why not", does.what)
	}
}

// A stream created under the name of a deleted one starts with nothing of it,
// also when work that was going on wrote to it after it was deleted.
func TestStream_StartsWithNothingOfTheOneBefore(t *testing.T) {
	db := pgtest.NewTestDB(t)
	s, err := store.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	ctx := t.Context()
	p := &platstore.Project{Name: "Again", DefaultSourceLanguage: "en"}
	require.NoError(t, s.CreateProject(ctx, p))

	// One row in every table a deleted stream leaves nothing in, with a value in
	// each column that needs one.
	fill := func(stream string) {
		for _, table := range store.TablesErasedWithAStream() {
			rows, err := db.QueryContext(ctx, `SELECT column_name, data_type FROM information_schema.columns
				WHERE table_schema = current_schema() AND table_name = $1 AND is_nullable = 'NO' AND column_default IS NULL
				  AND is_identity = 'NO' AND column_name NOT IN ('project_id', 'stream')`, table)
			require.NoError(t, err)
			names, values := []string{"project_id", "stream"}, []string{"$1", "$2"}
			for rows.Next() {
				var name, kind string
				require.NoError(t, rows.Scan(&name, &kind))
				value, ok := map[string]string{
					"text": "$2::text", "integer": "1", "bigint": "1", "smallint": "1", "boolean": "TRUE", "double precision": "1",
					"jsonb": "'{}'", "timestamp with time zone": "NOW()", "date": "NOW()", "bytea": "'x'", "ARRAY": "'{}'",
				}[kind]
				require.True(t, ok, "give %s.%s (%s) a value", table, name, kind)
				names, values = append(names, name), append(values, value)
			}
			require.NoError(t, rows.Err())
			require.NoError(t, rows.Close())
			_, err = db.ExecContext(ctx, `INSERT INTO `+table+` (`+strings.Join(names, ", ")+`) VALUES (`+strings.Join(values, ", ")+`) ON CONFLICT DO NOTHING`, p.ID, stream)
			require.NoError(t, err, table)
		}
	}
	held := func(stream string) map[string]int {
		out := map[string]int{}
		for _, table := range store.TablesErasedWithAStream() {
			var n int
			require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE project_id = $1 AND stream = $2`, p.ID, stream).Scan(&n))
			if n > 0 {
				out[table] = n
			}
		}
		return out
	}

	preview := &platstore.Stream{ProjectID: p.ID, Name: "pr", Parent: "main", Kind: platstore.StreamKindOverlay}
	require.NoError(t, s.CreateStream(ctx, preview))
	fill("pr")
	fill("other")
	require.Len(t, held("pr"), len(store.TablesErasedWithAStream()))
	require.NoError(t, s.DeleteStream(ctx, p.ID, "pr"))
	assert.Empty(t, held("pr"))
	fill("pr")
	require.NoError(t, s.CreateStream(ctx, preview))
	assert.Empty(t, held("pr"))
	assert.Len(t, held("other"), len(store.TablesErasedWithAStream()), "another stream keeps its own")
}
