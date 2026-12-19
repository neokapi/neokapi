package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
)

// nbOf is the Norwegian text main holds for a unit of a file, or "" when it
// holds none.
func nbOf(t *testing.T, s *PostgresStore, projectID, itemName, unit string) string {
	t.Helper()
	row := rowOf(t, s, projectID, "main", itemName, unit)
	if row == nil {
		return ""
	}
	return row.Block.TargetText("nb")
}

// held counts the rows a stream value holds in the tables a block's content is
// spread over.
func held(t *testing.T, s *PostgresStore, projectID, stream string) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, table := range []string{"blocks", "translations", "block_history"} {
		var n int
		require.NoError(t, s.db.QueryRowContext(t.Context(),
			`SELECT count(*) FROM `+table+` WHERE project_id=$1 AND stream=$2`, projectID, stream).Scan(&n))
		out[table] = n
	}
	return out
}

// returnFile writes a file that came back, as the push that declares it does.
func returnFile(t *testing.T, s *PostgresStore, projectID, name string, blocks []*model.Block) {
	t.Helper()
	require.NoError(t, s.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
		back, err := tx.ReturnItem(t.Context(), projectID, name, blocks)
		if err != nil {
			return err
		}
		assert.True(t, back.Retired, "%s was retired", name)
		return tx.StoreBlocksForItem(t.Context(), projectID, "main", name, blocks)
	}))
}

// A file that returns unchanged is the item it was: its id, its translations
// and the approvals on them.
func TestRetire_AFileThatReturnsHasItsTranslationsAndApprovals(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	storeFile(t, s, p.ID, "en.json", []*model.Block{
		blockWithTarget("a", "Hello", "Hei", model.TargetStatusTranslated), blockWithText("b", "Bye")})
	approveNB(t, s, p.ID, "en.json", "a", "Hello")
	require.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, p.ID, "en.json", "a"))
	before, err := s.GetItem(t.Context(), p.ID, "main", "en.json")
	require.NoError(t, err)
	whole := held(t, s, p.ID, "main")

	retire(t, s, p.ID, "en.json")
	names, err := s.RetiredAmong(t.Context(), p.ID, []string{"en.json", "other.json"})
	require.NoError(t, err)
	assert.Equal(t, []string{"en.json"}, names)
	assert.Equal(t, map[string]int{"blocks": 0, "translations": 0, "block_history": 0}, held(t, s, p.ID, "main"))

	returnFile(t, s, p.ID, "en.json", []*model.Block{blockWithText("a", "Hello"), blockWithText("b", "Bye")})
	assert.Equal(t, "Hei", nbOf(t, s, p.ID, "en.json", "a"))
	assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, p.ID, "en.json", "a"))
	after, err := s.GetItem(t.Context(), p.ID, "main", "en.json")
	require.NoError(t, err)
	assert.Equal(t, before.ID, after.ID)
	assert.Equal(t, whole, held(t, s, p.ID, "main"))
	assert.Zero(t, held(t, s, p.ID, platstore.StreamRetired)["blocks"])
}

// A decision recorded while the file was gone is in force when it returns.
func TestRetire_ADecisionMadeWhileTheFileWasGoneIsInForceOnReturn(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	storeFile(t, s, p.ID, "en.json", []*model.Block{blockWithTarget("a", "Hello", "Hei", model.TargetStatusTranslated)})
	row := rowOf(t, s, p.ID, "main", "en.json", "a")
	retire(t, s, p.ID, "en.json")

	// The server that records the decision has a clock behind the one that
	// retired the file.
	_, err := s.db.ExecContext(t.Context(), `UPDATE items SET retired_at=retired_at + INTERVAL '1 minute' WHERE project_id=$1 AND name='en.json'`, p.ID)
	require.NoError(t, err)

	d := approvalOf("en.json", "a", "Hello", row)
	_, err = s.UpsertUnitDecisions(t.Context(), p.ID, "main", d)
	require.NoError(t, err)

	returnFile(t, s, p.ID, "en.json", []*model.Block{blockWithText("a", "Hello")})
	assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, p.ID, "en.json", "a"))
}

// The same file retired, returned and retired again leaves one retired copy,
// the last one.
func TestRetire_TwiceKeepsTheLastCopy(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	storeFile(t, s, p.ID, "en.json", []*model.Block{blockWithTarget("a", "Hello", "Hei", model.TargetStatusTranslated)})
	retire(t, s, p.ID, "en.json")
	returnFile(t, s, p.ID, "en.json", []*model.Block{blockWithTarget("a", "Hello", "Hallo", model.TargetStatusTranslated)})
	retire(t, s, p.ID, "en.json")
	assert.Equal(t, 1, held(t, s, p.ID, platstore.StreamRetired)["blocks"])
	returnFile(t, s, p.ID, "en.json", []*model.Block{blockWithText("a", "Hello")})
	assert.Equal(t, "Hallo", nbOf(t, s, p.ID, "en.json", "a"))
	assert.Zero(t, held(t, s, p.ID, platstore.StreamRetired)["blocks"])
}

// A file that returns reworded keeps the translation of each paragraph it
// still has, graded stale where the words changed. A paragraph that did not
// return stays retired, and returns when a later push carries it.
func TestRetire_AFileThatReturnsReworded(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	storeFile(t, s, p.ID, "en.json", []*model.Block{
		blockWithTarget("a", "Hello", "Hei", model.TargetStatusTranslated),
		blockWithTarget("b", "Bye", "Ha det", model.TargetStatusTranslated),
	})
	approveNB(t, s, p.ID, "en.json", "a", "Hello")
	retire(t, s, p.ID, "en.json")

	returnFile(t, s, p.ID, "en.json", []*model.Block{blockWithText("a", "Hello there")})
	assert.Equal(t, "Hei", nbOf(t, s, p.ID, "en.json", "a"), "the translation of the earlier words is kept")
	assert.Equal(t, 1, nbTally(t, s, p.ID).Stale, "and reads stale, as after any edit")
	assert.Nil(t, rowOf(t, s, p.ID, "main", "en.json", "b"))
	assert.Equal(t, 1, held(t, s, p.ID, platstore.StreamRetired)["blocks"], "the paragraph that did not return stays retired")

	pushWrites(t, s, p.ID, "", []*model.Block{blockWithText("a", "Hello there"), blockWithText("b2", "Bye")}, nil)
	assert.Equal(t, "Ha det", nbOf(t, s, p.ID, "en.json", "b2"), "its words bring it back, under the key they arrive with")
	assert.Zero(t, held(t, s, p.ID, platstore.StreamRetired)["blocks"])
}

// A returning file's keys are the arriving ones, and the decisions follow
// them, two blocks that trade keys included.
func TestRetire_ReturningBlocksTakeTheKeysTheyArriveWith(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	storeFile(t, s, p.ID, "en.json", []*model.Block{
		blockWithTarget("a", "Hello", "Hei", model.TargetStatusTranslated),
		blockWithTarget("b", "Bye", "Ha det", model.TargetStatusTranslated),
	})
	approveNB(t, s, p.ID, "en.json", "a", "Hello")
	retire(t, s, p.ID, "en.json")

	returnFile(t, s, p.ID, "en.json", []*model.Block{blockWithText("b", "Hello"), blockWithText("a", "Bye")})
	assert.Equal(t, "Hei", nbOf(t, s, p.ID, "en.json", "b"))
	assert.Equal(t, "Ha det", nbOf(t, s, p.ID, "en.json", "a"))
	assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, p.ID, "en.json", "b"))
	assert.Equal(t, model.TargetStatusTranslated, targetStatus(t, s, p.ID, "en.json", "a"))
	ledger := listDecisions(t, s, p.ID)
	assert.Contains(t, ledger, "en.json|b|nb")
	assert.NotContains(t, ledger, "en.json|a|nb")
}

// Two files may use one block key, and their content may be the same. Each
// returns with its own translation, whichever of them is live meanwhile.
func TestRetire_TwoFilesWithOneKey(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	storeFile(t, s, p.ID, "one.json", []*model.Block{blockWithTarget("title", "Save", "Lagre", model.TargetStatusTranslated)})
	storeFile(t, s, p.ID, "two.json", []*model.Block{blockWithTarget("title", "Save", "Spar", model.TargetStatusTranslated)})
	retire(t, s, p.ID, "one.json", "two.json")
	assert.Equal(t, 2, held(t, s, p.ID, platstore.StreamRetired)["blocks"])

	returnFile(t, s, p.ID, "two.json", []*model.Block{blockWithText("title", "Save")})
	assert.Equal(t, "Spar", nbOf(t, s, p.ID, "two.json", "title"))
	assert.Empty(t, nbOf(t, s, p.ID, "one.json", "title"))
	returnFile(t, s, p.ID, "one.json", []*model.Block{blockWithText("title", "Save")})
	assert.Equal(t, "Lagre", nbOf(t, s, p.ID, "one.json", "title"))
}

// The words of a retired file can live on in another one, under the same key.
// The other file is its own, and the retired one returns beside it.
func TestRetire_WordsThatLiveOnInAnotherFile(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	storeFile(t, s, p.ID, "old.json", []*model.Block{blockWithTarget("a", "Hello", "Hei", model.TargetStatusTranslated)})
	retire(t, s, p.ID, "old.json")
	storeFile(t, s, p.ID, "new.json", []*model.Block{blockWithTarget("a", "Hello", "Hallo", model.TargetStatusTranslated)})

	returnFile(t, s, p.ID, "old.json", []*model.Block{blockWithText("a", "Hello")})
	assert.Equal(t, "Hei", nbOf(t, s, p.ID, "old.json", "a"))
	assert.Equal(t, "Hallo", nbOf(t, s, p.ID, "new.json", "a"))
}

// A file that moves onto a retired file's path keeps its own identity and
// content, and takes the retired item's decisions where it has none.
func TestRetire_AFileMovesOntoARetiredPath(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	storeFile(t, s, p.ID, "here.json", []*model.Block{blockWithTarget("a", "Hello", "Hei", model.TargetStatusTranslated)})
	approveNB(t, s, p.ID, "here.json", "a", "Hello")
	storeFile(t, s, p.ID, "mover.json", []*model.Block{blockWithTarget("m", "Other words", "Andre ord", model.TargetStatusTranslated)})
	retire(t, s, p.ID, "here.json")
	mover, err := s.GetItem(t.Context(), p.ID, "main", "mover.json")
	require.NoError(t, err)

	require.NoError(t, s.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
		return tx.RenameItem(t.Context(), p.ID, "main", mover.ID, "here.json")
	}))
	got, err := s.GetItem(t.Context(), p.ID, "main", "here.json")
	require.NoError(t, err)
	assert.Equal(t, mover.ID, got.ID)
	assert.Equal(t, "Andre ord", nbOf(t, s, p.ID, "here.json", "m"))
	assert.Contains(t, listDecisions(t, s, p.ID), "here.json|a|nb")

	// The retired words return when the file carries them again.
	storeFile(t, s, p.ID, "here.json", []*model.Block{blockWithText("m", "Other words"), blockWithText("a", "Hello")})
	assert.Equal(t, "Hei", nbOf(t, s, p.ID, "here.json", "a"))
	assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, p.ID, "here.json", "a"))
}

// A server of the release before applies the push a file returns in without
// seeing that it was retired: it writes a second copy, and the mark stands.
// The next push that declares the file joins the two. Main's translation of a
// language stands, and the retired one fills a language main lacks.
func TestRetire_ASecondCopyWrittenByAnEarlierServer(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	first := blockWithTarget("a", "Hello", "Hei", model.TargetStatusTranslated)
	first.SetTargetText("fr", "Bonjour")
	storeFile(t, s, p.ID, "en.json", []*model.Block{first, blockWithTarget("b", "Bye", "Ha det", model.TargetStatusTranslated)})
	approveNB(t, s, p.ID, "en.json", "b", "Bye")
	retire(t, s, p.ID, "en.json")
	writtenByAnEarlierServer(t, s, p.ID, "en.json", []*model.Block{
		blockWithTarget("a", "Hello", "Hallo", model.TargetStatusTranslated), blockWithText("b2", "Bye")})
	names, err := s.RetiredAmong(t.Context(), p.ID, []string{"en.json"})
	require.NoError(t, err)
	require.Equal(t, []string{"en.json"}, names, "the mark stands")

	// The file is unchanged, so the push carries no block of it.
	require.NoError(t, s.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
		back, err := tx.ReturnItem(t.Context(), p.ID, "en.json", nil)
		assert.True(t, back.Retired)
		return err
	}))
	a := rowOf(t, s, p.ID, "main", "en.json", "a")
	require.NotNil(t, a)
	assert.Equal(t, "Hallo", a.Block.TargetText("nb"), "main's own translation stands")
	assert.Equal(t, "Bonjour", a.Block.TargetText("fr"), "the retired one fills the language main lacks")
	assert.Equal(t, "Ha det", nbOf(t, s, p.ID, "en.json", "b2"))
	assert.Equal(t, 2, held(t, s, p.ID, "main")["blocks"], "one copy of each block")
	assert.Zero(t, held(t, s, p.ID, platstore.StreamRetired)["blocks"])
}

// writtenByAnEarlierServer stores a file of main the way a server that knows
// no retired items does: the rows it finds are main's alone, and it leaves
// the mark as it is. The retired rows and the mark are set aside for the
// write.
func writtenByAnEarlierServer(t *testing.T, s *PostgresStore, projectID, name string, blocks []*model.Block) {
	t.Helper()
	ctx := t.Context()
	exec := func(query string, args ...any) {
		_, err := s.db.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	var at time.Time
	require.NoError(t, s.db.QueryRowContext(ctx,
		`SELECT retired_at FROM items WHERE project_id=$1 AND stream='main' AND name=$2`, projectID, name).Scan(&at))
	exec(`UPDATE blocks SET item_name='~aside' WHERE project_id=$1 AND stream=$2 AND item_name=$3`, projectID, platstore.StreamRetired, name)
	exec(`UPDATE items SET retired_at=NULL WHERE project_id=$1 AND stream='main' AND name=$2`, projectID, name)
	require.NoError(t, s.StoreBlocksForItem(ctx, projectID, "main", name, blocks))
	exec(`UPDATE blocks SET item_name=$3 WHERE project_id=$1 AND stream=$2 AND item_name='~aside'`, projectID, platstore.StreamRetired, name)
	exec(`UPDATE items SET retired_at=$3 WHERE project_id=$1 AND stream='main' AND name=$2`, projectID, name, at)
}

// An editor that read a block before its file was retired can save it after.
// What was saved stands when the file returns.
func TestRetire_ABlockSavedAfterItsFileWasRetired(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	storeFile(t, s, p.ID, "en.json", []*model.Block{blockWithTarget("a", "Hello", "Hei", model.TargetStatusTranslated)})
	open := rowOf(t, s, p.ID, "main", "en.json", "a")
	retire(t, s, p.ID, "en.json")

	open.Block.SetTargetText("nb", "Hallo")
	require.NoError(t, s.StoreBlocks(t.Context(), p.ID, "main", []*model.Block{open.Block}))
	returnFile(t, s, p.ID, "en.json", []*model.Block{blockWithText("a", "Hello")})
	assert.Equal(t, "Hallo", nbOf(t, s, p.ID, "en.json", "a"))
	assert.Equal(t, 1, held(t, s, p.ID, "main")["blocks"])
}

// Deleting an item on purpose deletes what was retired with it, and deleting
// the project takes every retired row.
func TestRetire_DeletingOnPurposeLeavesNothingRetired(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	for _, name := range []string{"one.json", "two.json"} {
		storeFile(t, s, p.ID, name, []*model.Block{blockWithTarget("a", "Hello", "Hei", model.TargetStatusTranslated)})
	}
	retire(t, s, p.ID, "one.json", "two.json")
	require.NoError(t, s.DeleteItem(t.Context(), p.ID, "main", "one.json"))
	assert.Equal(t, 1, held(t, s, p.ID, platstore.StreamRetired)["blocks"])
	require.NoError(t, s.DeleteProject(t.Context(), p.ID))
	assert.Equal(t, map[string]int{"blocks": 0, "translations": 0, "block_history": 0}, held(t, s, p.ID, platstore.StreamRetired))
}

// A branch made before a file was retired keeps its own copy, and cannot merge
// over the retirement. One made after does not hold the file. When it brings
// the file back, a merge makes the branch's file main's, and another retired
// file stays as it was.
func TestRetire_Branches(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	ctx := t.Context()
	storeFile(t, s, p.ID, "keep.json", []*model.Block{blockWithText("k", "Keep")})
	storeFile(t, s, p.ID, "gone.json", []*model.Block{blockWithTarget("g", "Gone", "Borte", model.TargetStatusTranslated)})
	storeFile(t, s, p.ID, "other.json", []*model.Block{blockWithTarget("o", "Other", "Annet", model.TargetStatusTranslated)})
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "early", Parent: "main"}))
	retire(t, s, p.ID, "gone.json", "other.json")
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "late", Parent: "main"}))

	onBranch := func(stream string) []string {
		items, err := s.ListItems(ctx, p.ID, stream)
		require.NoError(t, err)
		var names []string
		for _, it := range items {
			names = append(names, it.Name)
		}
		return names
	}
	assert.Equal(t, []string{"gone.json", "keep.json", "other.json"}, onBranch("early"), "a branch keeps its own copy")
	assert.Equal(t, []string{"keep.json"}, onBranch("late"))

	_, err := s.MergeStream(ctx, p.ID, "early", platstore.MergeOptions{})
	require.ErrorContains(t, err, "has moved since")

	require.NoError(t, s.StoreItem(ctx, p.ID, "late", &platstore.Item{Name: "gone.json", Format: "json"}))
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "late", "gone.json", []*model.Block{blockWithTarget("g", "Gone", "Vekk", model.TargetStatusTranslated)}))
	_, err = s.MergeStream(ctx, p.ID, "late", platstore.MergeOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"gone.json", "keep.json"}, onBranch("main"))
	assert.Equal(t, "Vekk", nbOf(t, s, p.ID, "gone.json", "g"))

	names, err := s.RetiredAmong(ctx, p.ID, []string{"gone.json", "other.json"})
	require.NoError(t, err)
	assert.Equal(t, []string{"other.json"}, names)
	returnFile(t, s, p.ID, "other.json", []*model.Block{blockWithText("o", "Other")})
	assert.Equal(t, "Annet", nbOf(t, s, p.ID, "other.json", "o"))
}

// No stream may have the reserved value as its name, by the store's own
// refusal and by the database's.
func TestRetire_NoStreamTakesTheReservedName(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	ctx := t.Context()
	for _, st := range []*platstore.Stream{
		{ProjectID: p.ID, Name: platstore.StreamRetired, Parent: "main"},
		{ProjectID: p.ID, Name: "child", Parent: platstore.StreamRetired},
	} {
		require.ErrorIs(t, s.CreateStream(ctx, st), platstore.ErrReservedStream)
	}
	require.ErrorIs(t, s.StoreBlocksForItem(ctx, p.ID, platstore.StreamRetired, "en.json",
		[]*model.Block{blockWithText("a", "Hello")}), platstore.ErrReservedStream)
	_, err := s.db.ExecContext(ctx, `INSERT INTO streams (project_id, name, parent) VALUES ($1, $2, 'main')`, p.ID, platstore.StreamRetired)
	require.ErrorContains(t, err, "streams_name_not_reserved")
}

// The migration that adds the mark gives way to a transaction that holds the
// items table, lets the reads queued behind it run, and finishes once the
// table is free.
func TestRetire_TheMigrationGivesWayToALockedTable(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	_, err := s.db.ExecContext(ctx, `ALTER TABLE items DROP COLUMN retired_at`)
	require.NoError(t, err)
	var sql string
	for _, m := range Migrations {
		if m.Description == "retired items" {
			sql = m.SQL
		}
	}
	require.NotEmpty(t, sql)

	holder, err := s.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = holder.ExecContext(ctx, `LOCK TABLE items IN ACCESS SHARE MODE`)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := s.db.ExecContext(ctx, sql)
		done <- err
	}()
	for i := range 4 {
		time.Sleep(400 * time.Millisecond)
		start := time.Now()
		var n int
		require.NoError(t, s.db.QueryRowContext(ctx, `SELECT count(*) FROM items`).Scan(&n))
		assert.Less(t, time.Since(start), 5*time.Second, "read %d waited for the migration", i)
	}
	require.NoError(t, holder.Rollback())
	require.NoError(t, <-done)
	_, err = s.db.ExecContext(ctx, `SELECT retired_at FROM items`)
	require.NoError(t, err)
}

// Retiring names only what main holds, and leaves a file retired already as
// it is.
func TestRetire_OnlyWhatMainHolds(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	storeFile(t, s, p.ID, "en.json", []*model.Block{blockWithText("a", "Hello")})
	retire(t, s, p.ID, "en.json")
	require.NoError(t, s.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
		n, err := tx.RetireItems(t.Context(), p.ID, []string{"en.json", "never.json"})
		assert.Zero(t, n)
		return err
	}))
	assert.Equal(t, 1, held(t, s, p.ID, platstore.StreamRetired)["blocks"])
}

// The ship gate verdicts and the review deck facts of a retired file stay
// where they are, under main. Nothing counts them while the file is gone.
func TestRetire_VerdictsAndDeckFactsLeftOnMainCountNothing(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	ctx := t.Context()
	gate := platstore.ShipGateQuery{ProjectID: p.ID, Stream: "main", Gate: "gate", Locales: []string{"nb"}}
	// rate gives every translation a verdict, a failing one, and a place in
	// the review deck.
	rate := func() {
		r, err := s.ShipGateRollup(ctx, gate)
		require.NoError(t, err)
		fails := map[string]bool{}
		for _, st := range r.Stale {
			fails[st.BlockID] = true
		}
		storeVerdicts(t, s, p.ID, "gate", r.Stale, fails, nil)
		classify(t, s, p.ID)
	}
	answers := func() []any {
		rollup, err := s.ShipGateRollup(ctx, gate)
		require.NoError(t, err)
		counts, err := s.CountBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main", TargetLocale: "nb"})
		require.NoError(t, err)
		coverage, err := s.CountCollectionCoverage(ctx, p.ID, "main", []string{"nb"})
		require.NoError(t, err)
		deck, err := s.CountReviewDeck(ctx, platstore.ReviewDeckQuery{ProjectID: p.ID, Stream: "main", Locale: "nb"})
		require.NoError(t, err)
		return []any{rollup, counts, coverage, deck}
	}

	storeFile(t, s, p.ID, "keep.json", []*model.Block{blockWithTarget("a", "Keep", "Behold", model.TargetStatusTranslated)})
	rate()
	without := answers()
	storeFile(t, s, p.ID, "gone.json", []*model.Block{blockWithTarget("a", "Gone", "Borte", model.TargetStatusTranslated)})
	rate()
	gone := blockIDOf(t, s, p.ID, "gone.json", "a")
	with := answers()
	for i := range with {
		require.NotEqual(t, without[i], with[i], "answer %d counts the file while it is there", i)
	}

	retire(t, s, p.ID, "gone.json")
	for _, table := range []string{"ship_verdicts", "review_deck_facts"} {
		var n int
		require.NoError(t, s.db.QueryRowContext(ctx,
			`SELECT count(*) FROM `+table+` WHERE project_id=$1 AND stream='main' AND block_id=$2`, p.ID, gone).Scan(&n))
		require.Equal(t, 1, n, "%s keeps its row of the retired block", table)
	}
	assert.Equal(t, without, answers())
}

// A push returns what its blocks bring back before its gate judges them, so a
// block written to a path that still has retired content to return is an
// error: the content would come back without having been judged.
func TestRetire_AWriteThatWouldReturnContentFails(t *testing.T) {
	for name, partly := range map[string]bool{"the file is retired": false, "a paragraph is retired": true} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			p := createTestProject(t, s)
			storeFile(t, s, p.ID, "en.json", []*model.Block{
				blockWithTarget("a", "Hello", "Hei", model.TargetStatusTranslated),
				blockWithTarget("b", "Bye", "Ha det", model.TargetStatusTranslated),
			})
			retire(t, s, p.ID, "en.json")
			if partly {
				returnFile(t, s, p.ID, "en.json", []*model.Block{blockWithText("b", "Bye")})
			}
			err := s.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
				return tx.StoreBlocksForItem(t.Context(), p.ID, "main", "en.json", []*model.Block{blockWithText("a", "Hello")})
			})
			require.Error(t, err)
			assert.Nil(t, rowOf(t, s, p.ID, "main", "en.json", "a"), "nothing returned")

			returnFile := func() error {
				return s.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
					blocks := []*model.Block{blockWithText("a", "Hello")}
					if _, err := tx.ReturnItem(t.Context(), p.ID, "en.json", blocks); err != nil {
						return err
					}
					return tx.StoreBlocksForItem(t.Context(), p.ID, "main", "en.json", blocks)
				})
			}
			require.NoError(t, returnFile())
			assert.Equal(t, "Hei", nbOf(t, s, p.ID, "en.json", "a"))
		})
	}
}
