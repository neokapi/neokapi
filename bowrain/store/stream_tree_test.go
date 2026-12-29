package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

func treeState(t *testing.T, s *PostgresStore, projectID, stream string, translations bool) string {
	t.Helper()
	var state string
	require.NoError(t, s.ReadStreamTree(t.Context(), func(at platstore.StreamTreeReads) (err error) {
		state, err = at.StreamTreeState(t.Context(), projectID, stream, translations)
		return err
	}))
	require.NotEmpty(t, state)
	return state
}

// treeRead is everything a tree is made from.
type treeRead struct {
	Items        []*platstore.Item
	Rows         []platstore.BlockHashRow
	Verdicts     []platstore.UnitVerdict
	Untranslated []platstore.UntranslatedUnit
}

func readTree(t *testing.T, reads interface {
	platstore.UntranslatedReader
	platstore.VerdictReader
	ListItems(ctx context.Context, projectID, stream string) ([]*platstore.Item, error)
	ListBlockHashes(ctx context.Context, projectID, stream string) ([]platstore.BlockHashRow, error)
}, projectID, stream string) (got treeRead) {
	t.Helper()
	var err error
	got.Items, err = reads.ListItems(t.Context(), projectID, stream)
	require.NoError(t, err)
	got.Rows, err = reads.ListBlockHashes(t.Context(), projectID, stream)
	require.NoError(t, err)
	got.Verdicts, err = reads.ListVerdicts(t.Context(), projectID, stream)
	require.NoError(t, err)
	got.Untranslated, err = reads.ListUntranslated(t.Context(), projectID, stream, []string{"nb"})
	require.NoError(t, err)
	return got
}

// The state of a tree changes with each row a tree is made from, by whatever
// statement it was written, and with no other row.
func TestStreamTreeState_ChangesWithEveryRow(t *testing.T) {
	const always, withLanguages, never = "always", "when the push names languages", "never"
	for name, tc := range map[string]struct {
		stream    string // main when empty
		statement string // over project $1
		changes   string
	}{
		"a text":                        {changes: always, statement: `UPDATE blocks SET source_id = source_id WHERE project_id = $1 AND stream = 'main' AND source_id = 'one'`},
		"a text that is removed":        {changes: always, statement: `DELETE FROM blocks WHERE project_id = $1 AND stream = 'main' AND source_id = 'two'`},
		"what a file pushed":            {changes: always, statement: `UPDATE pushed_blocks SET content_hash = 'new' WHERE project_id = $1 AND stream = 'main'`},
		"what a file pushed is removed": {changes: always, statement: `DELETE FROM pushed_blocks WHERE project_id = $1 AND stream = 'main'`},
		"a decision":                    {changes: always, statement: `UPDATE unit_decisions SET note = 'new' WHERE project_id = $1 AND stream = 'main'`},
		"a file":                        {changes: always, statement: `UPDATE items SET format = 'yaml' WHERE project_id = $1 AND stream = 'main'`},
		"the stream":                    {changes: always, statement: `UPDATE streams SET description = 'new' WHERE project_id = $1 AND name = 'main'`},
		"a translation":                 {changes: withLanguages, statement: `UPDATE translations SET locale = locale WHERE project_id = $1 AND stream = 'main'`},
		"a translation that is removed": {changes: withLanguages, statement: `DELETE FROM translations WHERE project_id = $1 AND stream = 'main'`},

		"a note":                    {changes: never, statement: `UPDATE annotations SET stream = stream WHERE project_id = $1 AND stream = 'main'`},
		"the project":               {changes: never, statement: `UPDATE projects SET converge_policy = 'manual' WHERE id = $1`},
		"a text of another stream":  {changes: never, statement: `UPDATE blocks SET source_id = source_id WHERE project_id = $1 AND stream = 'pr-7'`},
		"a text of the parent":      {changes: never, stream: "pr-7", statement: `UPDATE blocks SET source_id = source_id WHERE project_id = $1 AND stream = 'main'`},
		"another stream":            {changes: never, statement: `UPDATE streams SET description = 'new' WHERE project_id = $1 AND name = 'pr-7'`},
		"a text of another project": {changes: never, statement: `UPDATE blocks SET source_id = source_id WHERE project_id <> $1`},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			ctx := t.Context()
			p := createTestProject(t, s)
			fillTree(t, s, p.ID, "main")
			require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "pr-7", Kind: platstore.StreamKindOverlay, Parent: "main"}))
			fillTree(t, s, p.ID, "pr-7")
			fillTree(t, s, createTestProject(t, s).ID, "main")
			texts, all := treeState(t, s, p.ID, tc.stream, false), treeState(t, s, p.ID, tc.stream, true)
			require.Equal(t, texts, treeState(t, s, p.ID, tc.stream, false), "nothing changed")
			require.Equal(t, all, treeState(t, s, p.ID, tc.stream, true), "nothing changed")

			done, err := s.db.ExecContext(ctx, tc.statement, p.ID)
			require.NoError(t, err)
			n, err := done.RowsAffected()
			require.NoError(t, err)
			require.Positive(t, n, "the statement changed no row")

			assert.Equal(t, tc.changes == always, texts != treeState(t, s, p.ID, tc.stream, false))
			assert.Equal(t, tc.changes != never, all != treeState(t, s, p.ID, tc.stream, true))
		})
	}
}

// fillTree is fillStream with a record of what the file pushed.
func fillTree(t *testing.T, s *PostgresStore, projectID, stream string) {
	t.Helper()
	fillStream(t, s, projectID, stream)
	_, err := s.db.ExecContext(t.Context(), `
		INSERT INTO pushed_blocks (project_id, stream, block_id, content_hash, context_hash, source_revision)
		SELECT project_id, stream, id, 'pushed', 'context', 'r1' FROM blocks WHERE project_id = $1 AND stream = $2 AND source_id = 'one'`, projectID, stream)
	require.NoError(t, err)
}

func TestStreamTreeState_EveryTableIsStampedAndIndexed(t *testing.T) {
	requireStampedAndIndexed(t, newTestStore(t), streamTreeRows)
}

// A stream without a row has a state, and another one once it has a row.
func TestStreamTreeState_OfAStreamToCome(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	before := treeState(t, s, p.ID, "pr-7", false)
	assert.Equal(t, before, treeState(t, s, p.ID, "pr-7", false))
	require.NoError(t, s.CreateStream(t.Context(), &platstore.Stream{ProjectID: p.ID, Name: "pr-7", Kind: platstore.StreamKindOverlay, Parent: "main"}))
	assert.NotEqual(t, before, treeState(t, s, p.ID, "pr-7", false))
}

// The reads of a tree return what the store returns under the same names, with a
// retired file left out, and the state of the tree is the one it had without the
// file. TestEveryStoreReadLeavesARetiredItemOut calls the store's own methods and
// not these, so its rule is tested here.
func TestReadStreamTree_LeavesARetiredItemOut(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	add := func(item, unit string) {
		storeFile(t, s, p.ID, item, []*model.Block{blockWithText(unit, "The words of "+unit)})
		_, err := s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{{
			ItemName: item, Unit: unit, Variant: "nb", Status: string(model.TargetStatusTranslated), ReviewState: "approved", Updated: "2026-12-01T10:00:00Z",
		}})
		require.NoError(t, err)
	}
	add("app/keep.json", "k1")
	without := treeState(t, s, p.ID, "main", true)
	add("app/gone.json", "g1")
	inOneState := func() (got treeRead) {
		require.NoError(t, s.ReadStreamTree(ctx, func(at platstore.StreamTreeReads) error {
			got = readTree(t, at, p.ID, "main")
			return nil
		}))
		return got
	}
	live, before := inOneState(), treeState(t, s, p.ID, "main", true)
	require.Len(t, live.Items, 2)
	require.Len(t, live.Rows, 2)
	require.Len(t, live.Verdicts, 2)
	require.Len(t, live.Untranslated, 2)
	assert.Equal(t, readTree(t, s, p.ID, "main"), live)

	retire(t, s, p.ID, "app/gone.json")
	retired, after := inOneState(), treeState(t, s, p.ID, "main", true)
	assert.Equal(t, readTree(t, s, p.ID, "main"), retired)
	assert.Len(t, retired.Items, 1)
	assert.Len(t, retired.Rows, 1)
	assert.Len(t, retired.Verdicts, 1)
	assert.Len(t, retired.Untranslated, 1)
	assert.NotEqual(t, before, after)
	assert.Equal(t, without, after)
}
