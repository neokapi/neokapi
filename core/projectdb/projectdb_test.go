package projectdb_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/kbf"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/memory"
)

// ledgerTables are the per-subsystem migration ledgers that must coexist in the
// merged file. Their names are persisted state, not internal identifiers: each
// one is written into every database the subsystem ever created, so a rename
// makes Migrate replay every migration against a populated schema. This list
// asserts they came along unchanged.
var ledgerTables = []string{
	"projectdb_migrations",        // store metadata (this package)
	"file_coordinates_migrations", // where each file sits (this package)
	"sievepen_migrations",         // content memory
	"termbase_migrations",         // terms store
	"cache_migrations",            // block cache
	"state",                       // unit working set
}

func newLayout(t *testing.T) project.Layout {
	t.Helper()
	root := t.TempDir()
	return project.Layout{
		Root:       root,
		RecipePath: filepath.Join(root, project.RecipeFileName),
		StateDir:   filepath.Join(root, project.StateDirName),
	}
}

func openStore(t *testing.T, layout project.Layout) *projectdb.DB {
	t.Helper()
	db, err := projectdb.Open(t.Context(), layout)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func tableExists(t *testing.T, db *projectdb.DB, name string) bool {
	t.Helper()
	var n int
	require.NoError(t, db.Raw().QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n))
	return n == 1
}

func appliedMigrations(t *testing.T, db *projectdb.DB, ledger string) int {
	t.Helper()
	var n int
	require.NoError(t, db.Raw().QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+ledger).Scan(&n))
	return n
}

// One open must leave every subsystem migrated. The whole point of the merged
// store is that no caller sequences four opens in the right order.
func TestOpen_AllSubsystemsMigrateInOneFile(t *testing.T) {
	layout := newLayout(t)
	db := openStore(t, layout)

	held, err := storage.Exists(layout.StorePath())
	require.NoError(t, err)
	assert.True(t, held, "the store sits at the top of the state dir")
	assert.Equal(t, layout.StorePath(), db.Path())

	for _, ledger := range ledgerTables {
		assert.True(t, tableExists(t, db, ledger), "ledger %s is present", ledger)
		assert.Positive(t, appliedMigrations(t, db, ledger), "ledger %s recorded its migrations", ledger)
	}

	// The subsystems' own tables, not just their bookkeeping.
	for _, table := range []string{"store_meta", "tm_entries", "tb_concepts", "blocks", "overlays", "unit_decision", "unit_view", "document"} {
		assert.True(t, tableExists(t, db, table), "table %s is present", table)
	}

	require.NotNil(t, db.Memory())
	require.NotNil(t, db.Terms())
	require.NotNil(t, db.Blocks())
	require.NotNil(t, db.BlocksAutocommit())
	require.NotNil(t, db.Work())
	require.NotNil(t, db.Raw())
}

// Reopening applies nothing further and loses nothing. A ledger that replayed
// would be the symptom of a renamed bookkeeping table.
func TestOpen_ReopenIsIdempotent(t *testing.T) {
	layout := newLayout(t)

	first, err := projectdb.Open(t.Context(), layout)
	require.NoError(t, err)

	before := map[string]int{}
	for _, ledger := range ledgerTables {
		before[ledger] = appliedMigrations(t, first, ledger)
	}
	require.NoError(t, first.Memory().Add(t.Context(), entry("e-persist", "Hello", "Hei")))
	require.NoError(t, first.Close())

	second := openStore(t, layout)
	for _, ledger := range ledgerTables {
		assert.Equal(t, before[ledger], appliedMigrations(t, second, ledger),
			"reopening replayed migrations in %s", ledger)
	}

	got, found, err := second.Memory().GetEntry(t.Context(), "e-persist")
	require.NoError(t, err)
	require.True(t, found, "content written before the reopen survived it")
	assert.Equal(t, "Hei", got.VariantText("nb"))
}

func TestOpen_RejectsLayoutWithoutStateDir(t *testing.T) {
	_, err := projectdb.Open(t.Context(), project.Layout{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "state directory")
}

func entry(id, en, nb string) memory.Entry {
	return memory.Entry{
		ID: id,
		Variants: map[model.LocaleID][]model.Run{
			"en": {model.TextR(en)},
			"nb": {model.TextR(nb)},
		},
		HintSrcLang: "en",
	}
}

// Each subsystem must round trip its data through the shared pool as it does
// through a standalone store.
func TestSubsystems_RoundTripThroughSharedPool(t *testing.T) {
	db := openStore(t, newLayout(t))
	ctx := t.Context()

	t.Run("memory", func(t *testing.T) {
		require.NoError(t, db.Memory().Add(ctx, entry("e1", "Save changes", "Lagre endringer")))

		got, found, err := db.Memory().GetEntry(ctx, "e1")
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, "Save changes", got.VariantText("en"))
		assert.Equal(t, "Lagre endringer", got.VariantText("nb"))

		matches, err := db.Memory().LookupText(ctx, "Save changes", "en", "nb", memory.LookupOptions{})
		require.NoError(t, err)
		require.NotEmpty(t, matches, "the exact-match tier resolves through the shared pool")
		assert.True(t, matches[0].MatchType.IsExact())
	})

	t.Run("terms", func(t *testing.T) {
		require.NoError(t, db.Terms().AddConcept(ctx, termtypes.Concept{
			ID:         "c1",
			Definition: "A saved revision of a document",
			Terms: []termtypes.Term{
				{Text: "revision", Locale: "en", Status: model.TermPreferred},
				{Text: "revisjon", Locale: "nb", Status: model.TermPreferred},
			},
		}))

		got, found, err := db.Terms().GetConcept(ctx, "c1")
		require.NoError(t, err)
		require.True(t, found)
		require.NotNil(t, got.PreferredTerm("nb"))
		assert.Equal(t, "revisjon", got.PreferredTerm("nb").Text)

		found2, total, err := db.Terms().Search(ctx, "revision", "en", "nb", 0, 10)
		require.NoError(t, err)
		assert.Equal(t, 1, total)
		require.Len(t, found2, 1)
		assert.Equal(t, "c1", found2[0].ID)
	})

	t.Run("blocks", func(t *testing.T) {
		sess, err := db.Blocks().Begin(ctx)
		require.NoError(t, err)
		require.NoError(t, sess.PutBlock("docs", &blockstore.Block{
			ID:           "b1",
			Hash:         "h-b1",
			Translatable: true,
			Editions:     kbf.SourceEditions([]model.Run{model.TextR("Save changes")}),
		}))
		require.NoError(t, sess.Commit())

		read, err := db.Blocks().Begin(ctx)
		require.NoError(t, err)
		defer func() { _ = read.Rollback() }()
		got, err := read.GetBlock("h-b1")
		require.NoError(t, err)
		assert.Equal(t, "b1", got.ID)
		assert.Equal(t, "Save changes", model.FlattenRuns(got.SourceRuns()))
	})

	t.Run("blocks autocommit", func(t *testing.T) {
		sess, err := db.BlocksAutocommit().Begin(ctx)
		require.NoError(t, err)
		require.NoError(t, sess.PutOverlay(blockstore.Overlay{
			Kind: "targets", BlockHash: "h-b1", Payload: []byte(`{"nb":"Lagre endringer"}`),
		}))
		// No Commit: an autocommit session's writes are durable when they return.
		other, err := db.Blocks().Begin(ctx)
		require.NoError(t, err)
		defer func() { _ = other.Rollback() }()
		got, err := other.GetOverlay("targets", "h-b1")
		require.NoError(t, err)
		assert.JSONEq(t, `{"nb":"Lagre endringer"}`, string(got.Payload))
	})

	t.Run("work", func(t *testing.T) {
		require.NoError(t, db.Work().Put(ctx, unit("u1", "d-intro", "Save changes")))

		diff, err := db.Work().RecordDiff(ctx)
		require.NoError(t, err)
		assert.Equal(t, 1, diff.Changed())

		require.NoError(t, db.Work().Commit(ctx))

		committed, err := state.ReadCommitted(db.Layout().Export().UnitStateDir())
		require.NoError(t, err)
		require.Len(t, committed, 1, "Commit wrote the committed shard")
		assert.Equal(t, "u1", committed[0].Unit)

		diff, err = db.Work().RecordDiff(ctx)
		require.NoError(t, err)
		assert.Zero(t, diff.Changed())
	})
}

func unit(id, scope, text string) state.UnitState {
	return state.UnitState{
		Unit:        id,
		Variant:     model.Variant("nb"),
		Scope:       scope,
		ContentHash: model.ComputeContentHash(text),
		Decision:    state.Decision{ReviewState: "approved"},
	}
}

// Presence is a row question. A fresh store has every table and no content, so
// a file-existence signal would have reported all three as present.
func TestPresence_FalseOnFreshStoreTrueAfterWrites(t *testing.T) {
	db := openStore(t, newLayout(t))
	ctx := t.Context()

	probes := []struct {
		name string
		has  func(context.Context) (bool, error)
		fill func(*testing.T)
	}{
		{
			name: "memory",
			has:  db.HasMemory,
			fill: func(t *testing.T) {
				require.NoError(t, db.Memory().Add(ctx, entry("p1", "One", "En")))
			},
		},
		{
			name: "terms",
			has:  db.HasTerms,
			fill: func(t *testing.T) {
				require.NoError(t, db.Terms().AddConcept(ctx, termtypes.Concept{
					ID:    "p-c1",
					Terms: []termtypes.Term{{Text: "one", Locale: "en", Status: model.TermPreferred}},
				}))
			},
		},
		{
			name: "blocks",
			has:  db.HasBlocks,
			fill: func(t *testing.T) {
				sess, err := db.Blocks().Begin(ctx)
				require.NoError(t, err)
				require.NoError(t, sess.PutBlock("docs", &blockstore.Block{Hash: "p-h1", Editions: kbf.SourceEditions([]model.Run{model.TextR("One")})}))
				require.NoError(t, sess.Commit())
			},
		},
	}

	for _, p := range probes {
		t.Run(p.name, func(t *testing.T) {
			has, err := p.has(ctx)
			require.NoError(t, err)
			assert.False(t, has, "a fresh store holds no %s content", p.name)

			p.fill(t)

			has, err = p.has(ctx)
			require.NoError(t, err)
			assert.True(t, has, "%s reports present once written", p.name)
		})
	}
}

// The reason the four files became one: a decision and the wording it blesses
// are written by one transaction, and a rollback takes both or neither.
func TestRaw_CrossSubsystemTransaction(t *testing.T) {
	db := openStore(t, newLayout(t))
	ctx := t.Context()

	t.Run("commit takes both", func(t *testing.T) {
		tx, err := db.Raw().BeginTx(ctx, nil)
		require.NoError(t, err)

		_, err = tx.ExecContext(ctx,
			`INSERT INTO tm_entries (id, project_id, hint_src_lang, created_at, updated_at, has_codes)
			 VALUES (?, '', 'en', datetime('now'), datetime('now'), 0)`, "x1")
		require.NoError(t, err)
		require.NoError(t, insertDecision(ctx, tx, "x1"))
		require.NoError(t, tx.Commit())

		hasMem, err := db.HasMemory(ctx)
		require.NoError(t, err)
		assert.True(t, hasMem)
		diff, err := db.Work().RecordDiff(ctx)
		require.NoError(t, err)
		assert.Equal(t, 1, diff.Changed())
	})

	t.Run("rollback takes neither", func(t *testing.T) {
		tx, err := db.Raw().BeginTx(ctx, nil)
		require.NoError(t, err)

		_, err = tx.ExecContext(ctx,
			`INSERT INTO tm_entries (id, project_id, hint_src_lang, created_at, updated_at, has_codes)
			 VALUES (?, '', 'en', datetime('now'), datetime('now'), 0)`, "x2")
		require.NoError(t, err)
		require.NoError(t, insertDecision(ctx, tx, "x2"))
		require.NoError(t, tx.Rollback())

		_, found, err := db.Memory().GetEntry(ctx, "x2")
		require.NoError(t, err)
		assert.False(t, found, "the rolled-back entry is not in the content memory")
		_, ok := db.Work().Get(ctx, state.Key{Scope: "d-intro", Unit: "x2", Variant: model.Variant("nb")})
		assert.False(t, ok, "nor is the decision in the ledger")
	})
}

// insertDecision writes one ledger entry and the view row that points at it,
// which is what recording a decision amounts to at the SQL level.
func insertDecision(ctx context.Context, tx *storage.Tx, unitID string) error {
	payload := fmt.Sprintf(`{"unit":%q,"variant":"nb","scope":"d-intro"}`, unitID)
	if _, err := tx.ExecContext(ctx, `
INSERT INTO unit_decision (id, scope, unit, variant, content_hash, target_hash, actor, origin, recorded_at, revoked, payload)
VALUES (?, 'd-intro', ?, 'nb', '', '', '', 'local', '2026-01-01T00:00:00.000000000Z', 0, ?)`,
		"entry-"+unitID, unitID, payload); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
INSERT INTO unit_view (checkout, scope, unit, variant, content_hash, target_hash, exported)
SELECT id, 'd-intro', ?, 'nb', '', '', 0 FROM checkout`, unitID)
	return err
}

// Close releases the pool once, for all four subsystems, and tolerates a second
// call.
func TestClose_IsIdempotent(t *testing.T) {
	layout := newLayout(t)
	db, err := projectdb.Open(t.Context(), layout)
	require.NoError(t, err)

	require.NoError(t, db.Close())
	require.NoError(t, db.Close())
	assert.Nil(t, db.Raw())

	// The file is intact and reopens.
	again := openStore(t, layout)
	assert.NotNil(t, again.Raw())
}

// A flow can save overlays without caching the blocks it parsed. A project
// archive must include those overlays even when the block table is empty.
func TestHasBlockCache_TrueForOverlaysAlone(t *testing.T) {
	db := openStore(t, newLayout(t))
	ctx := t.Context()

	sess, err := db.Blocks().Begin(ctx)
	require.NoError(t, err)
	require.NoError(t, sess.PutOverlay(blockstore.Overlay{
		Kind: "targets/nb", BlockHash: "p-h2", Payload: []byte(`{"text":"Hei"}`),
	}))
	require.NoError(t, sess.Commit())

	blocks, err := db.HasBlocks(ctx)
	require.NoError(t, err)
	assert.False(t, blocks, "overlays alone must not read as extracted blocks")

	cache, err := db.HasBlockCache(ctx)
	require.NoError(t, err)
	assert.True(t, cache, "overlays alone are still content the block cache holds")
}

func TestHoldsContextWithoutACheckout(t *testing.T) {
	ctx := t.Context()
	raw, err := storage.Open(filepath.Join(t.TempDir(), "context.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })
	held, err := projectdb.HoldsContext(ctx, raw)
	require.NoError(t, err)
	assert.False(t, held)

	mem, err := memory.NewSQLiteStoreFromDB(raw)
	require.NoError(t, err)
	require.NoError(t, mem.Add(ctx, entry("id", "One", "En")))
	held, err = projectdb.HoldsContext(ctx, raw)
	require.NoError(t, err)
	assert.True(t, held, "an entry alone counts, even before the other stores open")
}

func TestHoldsContextWithDecisionsAlone(t *testing.T) {
	ctx := t.Context()
	db := openStore(t, newLayout(t))
	require.NoError(t, db.Work().Put(ctx, unit("u1", "intro", "Save")))
	held, err := projectdb.HoldsContext(ctx, db.Raw())
	require.NoError(t, err)
	assert.True(t, held)
}
