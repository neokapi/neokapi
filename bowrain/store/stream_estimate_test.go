package store

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
)

// estimateOf returns the stored estimate of a stream.
func estimateOf(t *testing.T, s *PostgresStore, projectID, stream string) *platstore.StreamEstimate {
	t.Helper()
	got, err := s.StreamEstimate(t.Context(), projectID, stream)
	require.NoError(t, err)
	return got
}

// startEstimate starts a count, which another count of the last hour prevents.
func startEstimate(t *testing.T, s *PostgresStore, projectID, stream string) time.Time {
	t.Helper()
	started, err := s.StartStreamEstimate(t.Context(), projectID, stream, []byte(`{"terms": "7"}`), time.Hour)
	require.NoError(t, err)
	return started
}

// countStream stores counts for the present state of a stream.
func countStream(t *testing.T, s *PostgresStore, projectID, stream, counts string) {
	t.Helper()
	started := startEstimate(t, s, projectID, stream)
	require.NotZero(t, started)
	require.NoError(t, s.FinishStreamEstimate(t.Context(), projectID, stream, started, []byte(counts)))
}

// One count of a stream is going on at a time. The older counts stay until its
// end, and the estimate goes with its stream.
func TestStreamEstimate_OneCountAtATime(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "pr-7", Kind: platstore.StreamKindOverlay, Parent: "main"}))
	assert.Nil(t, estimateOf(t, s, p.ID, "main"))

	first := startEstimate(t, s, p.ID, "")
	require.NotZero(t, first)
	assert.Equal(t, &platstore.StreamEstimate{StartedAt: first}, estimateOf(t, s, p.ID, "main"))
	assert.Zero(t, startEstimate(t, s, p.ID, "main"), "a count is going on")
	countStream(t, s, p.ID, "pr-7", `{"pending": 9}`)
	require.NoError(t, s.FinishStreamEstimate(ctx, p.ID, "main", first, []byte(`{"pending": 1}`)))
	got := estimateOf(t, s, p.ID, "main")
	assert.JSONEq(t, `{"pending": 1}`, string(got.Counts))
	assert.JSONEq(t, `{"terms": "7"}`, string(got.Basis))
	assert.Equal(t, first, got.CountedAt)
	assert.Zero(t, got.StartedAt)
	assert.False(t, got.Stale)

	second := startEstimate(t, s, p.ID, "main")
	require.NotZero(t, second)
	got = estimateOf(t, s, p.ID, "main")
	assert.JSONEq(t, `{"pending": 1}`, string(got.Counts))
	assert.Equal(t, second, got.StartedAt)
	require.NoError(t, s.FinishStreamEstimate(ctx, p.ID, "main", second, nil))
	got = estimateOf(t, s, p.ID, "main")
	assert.JSONEq(t, `{"pending": 1}`, string(got.Counts), "a count that failed leaves the older counts")
	assert.Zero(t, got.StartedAt)

	late := startEstimate(t, s, p.ID, "main")
	third, err := s.StartStreamEstimate(ctx, p.ID, "main", []byte(`{}`), 0)
	require.NoError(t, err)
	require.NotZero(t, third, "the count before it took too long")
	require.NoError(t, s.FinishStreamEstimate(ctx, p.ID, "main", late, []byte(`{"pending": 2}`)))
	got = estimateOf(t, s, p.ID, "main")
	assert.JSONEq(t, `{"pending": 1}`, string(got.Counts))
	assert.Equal(t, third, got.StartedAt)
	require.NoError(t, s.FinishStreamEstimate(ctx, p.ID, "main", third, []byte(`{"pending": 3}`)))
	assert.JSONEq(t, `{"pending": 3}`, string(estimateOf(t, s, p.ID, "main").Counts))

	assert.JSONEq(t, `{"pending": 9}`, string(estimateOf(t, s, p.ID, "pr-7").Counts))
	require.NoError(t, s.DeleteStream(ctx, p.ID, "pr-7"))
	assert.Nil(t, estimateOf(t, s, p.ID, "pr-7"))
	assert.NotNil(t, estimateOf(t, s, p.ID, "main"))
}

// Of two servers that start a count of a stream at the same time, one does.
func TestStreamEstimate_OneOfManyStartsACount(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	started := make(chan time.Time, 8)
	var starts sync.WaitGroup
	for range cap(started) {
		starts.Go(func() {
			at, err := s.StartStreamEstimate(t.Context(), p.ID, "main", []byte(`{}`), time.Hour)
			assert.NoError(t, err)
			started <- at
		})
	}
	starts.Wait()
	close(started)
	n := 0
	for at := range started {
		if !at.IsZero() {
			n++
			assert.Equal(t, at, estimateOf(t, s, p.ID, "main").StartedAt)
		}
	}
	assert.Equal(t, 1, n)
}

// Counts are stale after a push that retires a file: the count was over its
// texts too.
func TestStreamEstimate_ARetiredFileMakesItStale(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	fillStream(t, s, p.ID, "main")
	countStream(t, s, p.ID, "main", `{"pending": 1}`)
	require.False(t, estimateOf(t, s, p.ID, "main").Stale)
	retire(t, s, p.ID, "a.json")
	assert.True(t, estimateOf(t, s, p.ID, "main").Stale)
}

// The mark of a stream with a retired file is the one the stream has without the
// file. No change of the file or of a decision on it makes another mark, and its
// return does.
func TestStreamCoverage_LeavesARetiredFileOut(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	mark := func() string {
		t.Helper()
		m, err := s.MarkStreamCoverage(t.Context(), p.ID, "main")
		require.NoError(t, err)
		return string(m)
	}
	change := func(statement string) {
		t.Helper()
		done, err := s.db.ExecContext(t.Context(), statement, p.ID)
		require.NoError(t, err)
		n, err := done.RowsAffected()
		require.NoError(t, err)
		require.Positive(t, n, "the statement changed no row")
	}
	file := func(unit string) []*model.Block {
		return []*model.Block{blockWithTarget(unit, "Words of "+unit, "Ord fra "+unit, model.TargetStatusTranslated)}
	}
	storeFile(t, s, p.ID, "keep.json", file("k1"))
	approveNB(t, s, p.ID, "keep.json", "k1", "Words of k1")
	without := mark()

	storeFile(t, s, p.ID, "gone.json", file("g1"))
	approveNB(t, s, p.ID, "gone.json", "g1", "Words of g1")
	with := mark()
	require.NotEqual(t, without, with)

	retire(t, s, p.ID, "gone.json")
	assert.Equal(t, without, mark(), "the file is retired")
	change(`UPDATE unit_decisions SET review_state = 'rejected' WHERE project_id = $1 AND item_name = 'gone.json'`)
	assert.Equal(t, without, mark(), "a decision on the retired file changed")
	change(`UPDATE items SET format = 'yaml' WHERE project_id = $1 AND name = 'gone.json'`)
	assert.Equal(t, without, mark(), "the retired file changed")

	storeFile(t, s, p.ID, "gone.json", file("g1"))
	back := mark()
	assert.NotEqual(t, without, back, "the file is back")
	change(`UPDATE unit_decisions SET review_state = 'approved' WHERE project_id = $1 AND item_name = 'gone.json'`)
	decided := mark()
	assert.NotEqual(t, back, decided, "a decision on the file that is back changed")
	change(`UPDATE items SET format = 'json' WHERE project_id = $1 AND name = 'gone.json'`)
	assert.NotEqual(t, decided, mark(), "the file that is back changed")
}

// An estimate is stale after a change of each row it reads, by whatever
// statement it was written, and after no change of a row it does not read. The
// coverage of a stream reads the same tables without its notes and the project's
// context.
func TestStreamEstimate_StaleAfterAChangeOfEveryRow(t *testing.T) {
	for name, tc := range map[string]struct {
		stream    string // main when empty
		statement string // over project $1
		current   bool
		covered   bool // the coverage stays, though the estimate does not
	}{
		"a text":                        {statement: `UPDATE blocks SET source_id = source_id WHERE project_id = $1 AND stream = 'main' AND source_id = 'one'`},
		"a text that is removed":        {statement: `DELETE FROM blocks WHERE project_id = $1 AND stream = 'main' AND source_id = 'two'`},
		"a translation":                 {statement: `UPDATE translations SET locale = locale WHERE project_id = $1 AND stream = 'main'`},
		"a note":                        {covered: true, statement: `UPDATE annotations SET stream = stream WHERE project_id = $1 AND stream = 'main'`},
		"a note that is removed":        {covered: true, statement: `DELETE FROM annotations WHERE project_id = $1 AND stream = 'main'`},
		"a translation that is removed": {statement: `DELETE FROM translations WHERE project_id = $1 AND stream = 'main'`},
		"a decision that is removed":    {statement: `DELETE FROM unit_decisions WHERE project_id = $1 AND stream = 'main'`},
		"a decision":                    {statement: `UPDATE unit_decisions SET note = 'new' WHERE project_id = $1 AND stream = 'main'`},
		"a file":                        {statement: `UPDATE items SET format = 'yaml' WHERE project_id = $1 AND stream = 'main'`},
		"the project":                   {statement: `UPDATE projects SET converge_policy = 'manual' WHERE id = $1`},
		"the stream":                    {statement: `UPDATE streams SET description = 'new' WHERE project_id = $1 AND name = 'main'`},
		"a collection":                  {statement: `UPDATE collections SET name = 'new' WHERE project_id = $1`},
		"the governance document":       {statement: `UPDATE project_governance SET digest = 'new' WHERE project_id = $1`},
		"the project's context":         {covered: true, statement: `DELETE FROM context_objects WHERE project_id = $1`},
		"the parent of another stream":  {stream: "pr-7", statement: `UPDATE streams SET description = 'new' WHERE project_id = $1 AND name = 'main'`},

		"the time of the project":     {current: true, statement: `UPDATE projects SET updated_at = '2030-01-01T00:00:00Z' WHERE id = $1`},
		"the time of the governance":  {current: true, statement: `UPDATE project_governance SET pushed_at = '2030-01-01T00:00:00Z' WHERE project_id = $1`},
		"a text of another stream":    {current: true, statement: `UPDATE blocks SET source_id = source_id WHERE project_id = $1 AND stream = 'pr-7'`},
		"a text of the parent":        {current: true, stream: "pr-7", statement: `UPDATE blocks SET source_id = source_id WHERE project_id = $1 AND stream = 'main'`},
		"another stream":              {current: true, statement: `UPDATE streams SET description = 'new' WHERE project_id = $1 AND name = 'pr-7'`},
		"a text of another project":   {current: true, statement: `UPDATE blocks SET source_id = source_id WHERE project_id <> $1`},
		"another project":             {current: true, statement: `UPDATE projects SET converge_policy = 'manual' WHERE id <> $1`},
		"another count of the stream": {current: true, statement: `UPDATE stream_estimates SET started_at = now(), started_basis = '{}', started_content = '{}' WHERE project_id = $1`},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			ctx := t.Context()
			p := createTestProject(t, s)
			fillStream(t, s, p.ID, "main")
			require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "pr-7", Kind: platstore.StreamKindOverlay, Parent: "main"}))
			fillStream(t, s, p.ID, "pr-7")
			fillStream(t, s, createTestProject(t, s).ID, "main")
			countStream(t, s, p.ID, "main", `{}`)
			countStream(t, s, p.ID, "pr-7", `{}`)
			require.False(t, estimateOf(t, s, p.ID, tc.stream).Stale, "nothing changed")
			coverage, err := s.MarkStreamCoverage(ctx, p.ID, tc.stream)
			require.NoError(t, err)
			holds := func() bool {
				holds, err := s.StreamCoverageHolds(ctx, p.ID, tc.stream, coverage)
				require.NoError(t, err)
				return holds
			}
			require.True(t, holds(), "nothing changed")

			done, err := s.db.ExecContext(ctx, tc.statement, p.ID)
			require.NoError(t, err)
			n, err := done.RowsAffected()
			require.NoError(t, err)
			require.Positive(t, n, "the statement changed no row")

			assert.Equal(t, !tc.current, estimateOf(t, s, p.ID, tc.stream).Stale)
			assert.Equal(t, tc.current || tc.covered, holds())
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

// Counts whose state of the content another release wrote in another form are
// stale.
func TestStreamEstimate_UnknownContentIsStale(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	countStream(t, s, p.ID, "main", `{}`)
	for _, content := range []string{`{}`, `"an older form"`, `{"settings": "", "rows": {"snapshot": "", "counts": [1]}}`} {
		_, err := s.db.ExecContext(t.Context(), `UPDATE stream_estimates SET content = $1`, content)
		require.NoError(t, err)
		assert.True(t, estimateOf(t, s, p.ID, "main").Stale, content)
	}
}

// The tables a mark covers have the stamp, its trigger and an index that finds
// what was written since without a read of the table.
func TestStreamEstimate_EveryMarkedTableIsStampedAndIndexed(t *testing.T) {
	estimated := map[string]bool{}
	for _, rows := range streamContentRows {
		estimated[rows.Table] = true
	}
	for _, rows := range streamCoverageRows {
		require.True(t, estimated[rows.Table], "an estimate counts the coverage too, and its mark is without %s", rows.Table)
	}
	requireStampedAndIndexed(t, newTestStore(t), streamContentRows)
	requireStampedAndIndexed(t, newTestStore(t), streamCoverageRows)
}

func requireStampedAndIndexed(t *testing.T, s *PostgresStore, tables []storage.MarkedRows) {
	t.Helper()
	for _, rows := range tables {
		var triggers, indexes int
		require.NoError(t, s.db.QueryRowContext(t.Context(), `
			SELECT (SELECT count(*) FROM pg_trigger WHERE tgrelid = to_regclass($1::text) AND tgfoid::regproc::text LIKE '%written_xid' AND tgenabled = 'O'),
			       (SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND tablename = $1::text
			          AND indexdef LIKE '%(project_id, %written_xid)' AND indexdef NOT LIKE '%WHERE%')`, rows.Table).Scan(&triggers, &indexes))
		assert.Equal(t, 1, triggers, "the trigger of %s", rows.Table)
		assert.Equal(t, 1, indexes, "the index of %s", rows.Table)
	}
}
