package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
)

// A stream has one estimate. A count that began earlier and ended later leaves
// the newer one, and the estimate goes with its stream.
func TestStreamEstimate_KeepsTheLatestOfEachStream(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	at := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	none, err := s.GetStreamEstimate(ctx, p.ID, "main")
	require.NoError(t, err)
	assert.Nil(t, none)

	put := func(stream, counts string, at time.Time) {
		t.Helper()
		require.NoError(t, s.PutStreamEstimate(ctx, platstore.StreamEstimate{
			ProjectID: p.ID, Stream: stream, Basis: []byte(`{"terms": "7"}`), Counts: []byte(counts), CountedAt: at, Took: 2500 * time.Millisecond,
		}))
	}
	get := func(stream string) *platstore.StreamEstimate {
		t.Helper()
		got, err := s.GetStreamEstimate(ctx, p.ID, stream)
		require.NoError(t, err)
		return got
	}
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "pr-7", Kind: platstore.StreamKindOverlay, Parent: "main"}))
	put("", `{"pending": 1}`, at)
	put("pr-7", `{"pending": 9}`, at)
	put("main", `{"pending": 2}`, at.Add(time.Minute))
	put("main", `{"pending": 3}`, at.Add(30*time.Second))

	got := get("main")
	assert.JSONEq(t, `{"pending": 2}`, string(got.Counts))
	assert.JSONEq(t, `{"terms": "7"}`, string(got.Basis))
	assert.True(t, got.CountedAt.Equal(at.Add(time.Minute)))
	assert.Equal(t, 2500*time.Millisecond, got.Took)
	assert.JSONEq(t, `{"pending": 9}`, string(get("pr-7").Counts))

	require.NoError(t, s.DeleteStream(ctx, p.ID, "pr-7"))
	assert.Nil(t, get("pr-7"))
	assert.NotNil(t, get("main"))
}

// The mark of a stream's content moves with each row an estimate reads, by
// whatever statement it was written, and with no row it does not read.
func TestStreamContent_MarkMovesWithEveryRow(t *testing.T) {
	for name, tc := range map[string]struct {
		stream    string // main when empty
		statement string // over project $1
		holds     bool
	}{
		"a text":                       {statement: `UPDATE blocks SET source_id = source_id WHERE project_id = $1 AND stream = 'main' AND source_id = 'one'`},
		"a text that is removed":       {statement: `DELETE FROM blocks WHERE project_id = $1 AND stream = 'main' AND source_id = 'two'`},
		"a translation":                {statement: `UPDATE translations SET locale = locale WHERE project_id = $1 AND stream = 'main'`},
		"a note":                       {statement: `UPDATE annotations SET stream = stream WHERE project_id = $1 AND stream = 'main'`},
		"a note that is removed":       {statement: `DELETE FROM annotations WHERE project_id = $1 AND stream = 'main'`},
		"a decision":                   {statement: `UPDATE unit_decisions SET note = 'new' WHERE project_id = $1 AND stream = 'main'`},
		"a file":                       {statement: `UPDATE items SET format = 'yaml' WHERE project_id = $1 AND stream = 'main'`},
		"the project":                  {statement: `UPDATE projects SET converge_policy = 'manual' WHERE id = $1`},
		"the stream":                   {statement: `UPDATE streams SET description = 'new' WHERE project_id = $1 AND name = 'main'`},
		"a collection":                 {statement: `UPDATE collections SET name = 'new' WHERE project_id = $1`},
		"the governance document":      {statement: `UPDATE project_governance SET digest = 'new' WHERE project_id = $1`},
		"the project's context":        {statement: `DELETE FROM context_objects WHERE project_id = $1`},
		"the parent of another stream": {stream: "pr-7", statement: `UPDATE streams SET description = 'new' WHERE project_id = $1 AND name = 'main'`},

		"the time of the project":         {holds: true, statement: `UPDATE projects SET updated_at = '2030-01-01T00:00:00Z' WHERE id = $1`},
		"the time of the governance":      {holds: true, statement: `UPDATE project_governance SET pushed_at = '2030-01-01T00:00:00Z' WHERE project_id = $1`},
		"a text of another stream":        {holds: true, statement: `UPDATE blocks SET source_id = source_id WHERE project_id = $1 AND stream = 'pr-7'`},
		"a text of the parent":            {holds: true, stream: "pr-7", statement: `UPDATE blocks SET source_id = source_id WHERE project_id = $1 AND stream = 'main'`},
		"another stream":                  {holds: true, statement: `UPDATE streams SET description = 'new' WHERE project_id = $1 AND name = 'pr-7'`},
		"a text of another project":       {holds: true, statement: `UPDATE blocks SET source_id = source_id WHERE project_id <> $1`},
		"another project":                 {holds: true, statement: `UPDATE projects SET converge_policy = 'manual' WHERE id <> $1`},
		"the estimate of the same stream": {holds: true, statement: `DELETE FROM stream_estimates WHERE project_id = $1`},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			ctx := t.Context()
			p := createTestProject(t, s)
			fillStream(t, s, p.ID, "main")
			require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "pr-7", Kind: platstore.StreamKindOverlay, Parent: "main"}))
			fillStream(t, s, p.ID, "pr-7")
			fillStream(t, s, createTestProject(t, s).ID, "main")
			stream := tc.stream
			require.NoError(t, s.PutStreamEstimate(ctx, platstore.StreamEstimate{ProjectID: p.ID, Stream: "main", Basis: []byte(`{}`), Counts: []byte(`{}`), CountedAt: time.Now()}))

			mark, err := s.MarkStreamContent(ctx, p.ID, stream)
			require.NoError(t, err)
			holds, err := s.StreamContentHolds(ctx, p.ID, stream, mark)
			require.NoError(t, err)
			require.True(t, holds, "nothing changed")

			done, err := s.db.ExecContext(ctx, tc.statement, p.ID)
			require.NoError(t, err)
			n, err := done.RowsAffected()
			require.NoError(t, err)
			require.Positive(t, n, "the statement changed no row")

			holds, err = s.StreamContentHolds(ctx, p.ID, stream, mark)
			require.NoError(t, err)
			assert.Equal(t, tc.holds, holds)
		})
	}
}

// fillStream writes a row into each table of a stream that an estimate reads.
func fillStream(t *testing.T, s *PostgresStore, projectID, stream string) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, s.StoreItem(ctx, projectID, stream, &platstore.Item{Name: "a.json", Format: "json", ItemType: "file"}))
	one, two := model.NewBlock("one", "The first text"), model.NewBlock("two", "The second text")
	one.SetTargetText("fr", "Le premier texte")
	one.SetAnno(check.AnnotationKey, &check.FindingsAnnotation{Source: "import", Findings: []check.Finding{{Category: "style", Message: "Write it out"}}})
	require.NoError(t, s.StoreBlocksForItem(ctx, projectID, stream, "a.json", []*model.Block{one, two}))
	_, err := s.UpsertUnitDecisions(ctx, projectID, stream, []venue.UnitDecision{{
		ItemName: "a.json", Unit: "one", Variant: "fr", Status: string(model.TargetStatusDraft), Updated: "2026-12-01T10:00:00Z",
	}})
	require.NoError(t, err)
	doc, digest, err := project.EncodeGovernance(&project.KapiProject{Version: "v1", Name: "estimate"})
	require.NoError(t, err)
	require.NoError(t, s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		return tx.(platstore.GovernanceWriter).PutProjectGovernance(ctx, &platstore.ProjectGovernance{
			ProjectID: projectID, Stream: stream, Digest: digest, Document: doc, PushedBy: "ada", PushedAt: time.Now(),
		})
	}))
	if stream == "main" {
		require.NoError(t, s.CreateCollection(ctx, &platstore.Collection{ProjectID: projectID, Name: "app"}))
		require.NoError(t, s.PutContextObjects(ctx, projectID, platstore.Member("ada"), []platstore.ContextObject{
			{Name: workspace.SegmentName("w1", "000000000000000000000001"), Data: []byte("{}\n")},
		}))
	}
}

// A mark that another release wrote in another form does not hold.
func TestStreamContent_UnknownMarkDoesNotHold(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	for _, mark := range []string{"", "{}", "an older form", `{"settings": "", "rows": {"snapshot": "", "counts": [1]}}`} {
		holds, err := s.StreamContentHolds(t.Context(), p.ID, "main", mark)
		require.NoError(t, err)
		assert.False(t, holds, mark)
	}
}

// The tables a mark covers have the stamp, its trigger and an index that finds
// what was written since without a read of the table.
func TestStreamContent_EveryMarkedTableIsStampedAndIndexed(t *testing.T) {
	s := newTestStore(t)
	for _, rows := range streamContentRows {
		var triggers, indexes int
		require.NoError(t, s.db.QueryRowContext(t.Context(), `
			SELECT (SELECT count(*) FROM pg_trigger WHERE tgrelid = to_regclass($1::text) AND tgfoid::regproc::text LIKE '%written_xid' AND tgenabled = 'O'),
			       (SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND tablename = $1::text
			          AND indexdef LIKE '%(project_id, %written_xid)' AND indexdef NOT LIKE '%WHERE%')`, rows.Table).Scan(&triggers, &indexes))
		assert.Equal(t, 1, triggers, "the trigger of %s", rows.Table)
		assert.Equal(t, 1, indexes, "the index of %s", rows.Table)
	}
}
