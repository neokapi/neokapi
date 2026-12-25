//go:build integration

package memory_test

// Cross-backend parity: the same fixture corpus and the same lookups must
// produce identical match sets, scores and ordering on the framework SQLite content memory
// and the bowrain Postgres content memory. Both stores delegate ranking to
// memory.TieredLookup, so any divergence here is a real drift regression.
//
// The suite checks three behaviours on both backends: the tag-mismatch
// penalty, the exact-ambiguity demotion, and score-then-priority-then-ID
// ordering. It is the acceptance gate for keeping the two backends in lockstep.
//
// Requires a Postgres (BOWRAIN_TEST_POSTGRES_URL, or the local default) and the
// fts5 build tag for the SQLite side: `go test -tags "integration fts5"`.

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/memory/memorytest"

	pgmemory "github.com/neokapi/neokapi/bowrain/memory"
	pgstorage "github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// resultRow is the comparable projection of a Match: everything the ranking
// policy controls, backend-independent.
type resultRow struct {
	EntryID   string
	Score     float64 // rounded to 4 dp
	MatchType memory.MatchType
	Ambiguous bool
	Target    string
}

func project(matches []memory.Match, targetLocale model.LocaleID) []resultRow {
	out := make([]resultRow, 0, len(matches))
	for _, m := range matches {
		out = append(out, resultRow{
			EntryID:   m.Entry.ID,
			Score:     math.Round(m.Score*1e4) / 1e4,
			MatchType: m.MatchType,
			Ambiguous: m.Ambiguous,
			Target:    m.Entry.VariantText(targetLocale),
		})
	}
	return out
}

// openParitySQLiteMemory opens a throwaway SQLite content memory for the parity corpus.
func openParitySQLiteMemory(t *testing.T) memory.Store {
	t.Helper()
	tm, err := memory.NewSQLiteStore(filepath.Join(t.TempDir(), "parity.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = tm.Close() })
	return tm
}

// maybePostgresMemory opens a Postgres content memory if one is reachable, returning (nil,
// false) otherwise. Unlike openTestPostgresMemory it does NOT skip the test, so
// the SQLite side of the parity fixtures always exercises even without PG. The
// full cross-backend comparison runs only when Postgres is present (CI).
func maybePostgresMemory(t *testing.T) (memory.Store, bool) {
	t.Helper()
	connStr := os.Getenv("BOWRAIN_TEST_POSTGRES_URL")
	if connStr == "" {
		connStr = "postgres://bowrain:bowrain@localhost:5432/bowrain_test?sslmode=disable"
	}
	db, err := pgstorage.OpenPostgres(connStr)
	if err != nil {
		return nil, false
	}
	wsID := fmt.Sprintf("parity-%s-%d", t.Name(), time.Now().UnixNano())
	tm, err := pgmemory.NewPostgresStoreFromDB(db, storekeytest.Key(t, wsID))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM tm_entries WHERE workspace_id = $1", wsID)
		_, _ = db.Exec("DELETE FROM tm_import_sessions WHERE workspace_id = $1", wsID)
		_ = db.Close()
	})
	return tm, true
}

// codedEntry is an entry whose source/target carry paired inline codes, so its
// PLAIN key collides with the bare text while its STRUCTURAL key differs.
func codedEntry(id, srcText, tgtText string) memory.Entry {
	return memory.Entry{
		ID: id,
		Variants: map[model.LocaleID][]model.Run{
			"en": {
				{PcOpen: &model.PcOpenRun{ID: "m0", Data: "**"}},
				{Text: &model.TextRun{Text: srcText}},
				{PcClose: &model.PcCloseRun{ID: "m0", Data: "**"}},
			},
			"nb": {
				{PcOpen: &model.PcOpenRun{ID: "m0", Data: "**"}},
				{Text: &model.TextRun{Text: tgtText}},
				{PcClose: &model.PcCloseRun{ID: "m0", Data: "**"}},
			},
		},
	}
}

func plainEntry(id, src, tgt string) memory.Entry {
	return memory.Entry{
		ID: id,
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: src}}},
			"nb": {{Text: &model.TextRun{Text: tgt}}},
		},
	}
}

// paritySeed loads the identical fixture corpus into a store.
func paritySeed(t *testing.T, tm memory.Store) {
	t.Helper()
	ctx := context.Background()
	entries := []memory.Entry{
		// Tag-mismatch: same plain key "Install", different code structure.
		plainEntry("e-plain-install", "Install", "Installering"),
		codedEntry("e-coded-install", "Install", "Installer"),
		// Ambiguity: two structurally-identical exacts with differing targets.
		plainEntry("e-save-a", "Save", "Lagre"),
		plainEntry("e-save-b", "Save", "Lagret"),
		// Fuzzy neighbourhood around "Hello world".
		plainEntry("e-hello-1", "Hello world", "Hei verden"),
		plainEntry("e-hello-2", "Hello word", "Hei ord"),
		plainEntry("e-hello-3", "Hello worlds", "Hei verdener"),
	}
	for _, e := range entries {
		require.NoError(t, tm.Add(ctx, e))
	}
}

// runParity runs a named lookup against the SQLite store (always) and, when a
// Postgres store is present, asserts the two backends project identical result
// rows (set + order). Without Postgres it still exercises the SQLite fixture
// path so the corpus/lookup code is locally covered.
func runParity(t *testing.T, sq, pg memory.Store, name string, target model.LocaleID, lookup func(memory.Store) ([]memory.Match, error)) {
	t.Helper()
	sqMatches, err := lookup(sq)
	require.NoError(t, err, "%s: sqlite", name)
	if pg == nil {
		return
	}
	pgMatches, err := lookup(pg)
	require.NoError(t, err, "%s: postgres", name)
	require.Equal(t, project(sqMatches, target), project(pgMatches, target),
		"backend drift for %q", name)
}

func TestMemoryParity_SQLiteVsPostgres(t *testing.T) {
	sq := openParitySQLiteMemory(t)
	pg, hasPG := maybePostgresMemory(t)
	paritySeed(t, sq)
	if hasPG {
		paritySeed(t, pg)
	}

	ctx := context.Background()
	opts := memory.LookupOptions{MaxResults: 10, MinScore: 0.3}

	cases := []struct {
		name   string
		target model.LocaleID
		lookup func(memory.Store) ([]memory.Match, error)
	}{
		{
			// Plain query "Install": the structurally-identical entry wins at
			// 1.0; the coded entry takes the tag-mismatch penalty on both
			// backends.
			name:   "tag-mismatch-penalty",
			target: "nb",
			lookup: func(tm memory.Store) ([]memory.Match, error) {
				return tm.LookupText(ctx, "Install", "en", "nb", opts)
			},
		},
		{
			// Two exacts with differing targets both demote to ScoreNearExact
			// and flag Ambiguous on both backends.
			name:   "ambiguity-demotion",
			target: "nb",
			lookup: func(tm memory.Store) ([]memory.Match, error) {
				return tm.LookupText(ctx, "Save", "en", "nb", opts)
			},
		},
		{
			// Fuzzy neighbourhood: score-then-priority-then-ID ordering must
			// match on both backends, with no match-type-first sort.
			name:   "fuzzy-ranking",
			target: "nb",
			lookup: func(tm memory.Store) ([]memory.Match, error) {
				return tm.LookupText(ctx, "Hello world", "en", "nb", opts)
			},
		},
		{
			// Structural exact via a coded query block against the coded entry.
			name:   "structural-exact-coded-query",
			target: "nb",
			lookup: func(tm memory.Store) ([]memory.Match, error) {
				block := model.NewRunsBlock("", []model.Run{
					{PcOpen: &model.PcOpenRun{ID: "m0", Data: "**"}},
					{Text: &model.TextRun{Text: "Install"}},
					{PcClose: &model.PcCloseRun{ID: "m0", Data: "**"}},
				})
				return tm.Lookup(ctx, block, "en", "nb", opts)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runParity(t, sq, pg, tc.name, tc.target, tc.lookup)
		})
	}
}

// TestMemoryParity_ExactOnlyPolicy asserts the exact-only (MinScore 1.0) policy,
// which drops ambiguous demoted matches, is identical across backends.
func TestMemoryParity_ExactOnlyPolicy(t *testing.T) {
	sq := openParitySQLiteMemory(t)
	pg, hasPG := maybePostgresMemory(t)
	paritySeed(t, sq)
	if hasPG {
		paritySeed(t, pg)
	}

	ctx := context.Background()
	strict := memory.LookupOptions{MinScore: 1.0, MaxResults: 10}
	runParity(t, sq, pg, "exact-only-ambiguous-drop", "nb", func(tm memory.Store) ([]memory.Match, error) {
		return tm.LookupText(ctx, "Save", "en", "nb", strict)
	})
	runParity(t, sq, pg, "exact-only-clean-hit", "nb", func(tm memory.Store) ([]memory.Match, error) {
		return tm.LookupText(ctx, "Install", "en", "nb", strict)
	})
}

// --- version chain ---

// versionStore is what a backend must be to answer a chain: a content memory
// that also implements the optional VersionReader capability. Both backends
// under test do, and the type assertion in openVersionParityStores is what says
// so at the point a dropped method would otherwise pass unnoticed.
type versionStore interface {
	memory.Store
	memory.VersionReader
}

// openVersionParityStores opens the SQLite store (always) and the Postgres one
// (when reachable), each as a chain-answering store.
func openVersionParityStores(t *testing.T) (versionStore, versionStore) {
	t.Helper()
	sq, ok := openParitySQLiteMemory(t).(versionStore)
	require.True(t, ok, "the SQLite content memory must answer a version chain")

	pg, hasPG := maybePostgresMemory(t)
	if !hasPG {
		return sq, nil
	}
	pgv, ok := pg.(versionStore)
	require.True(t, ok, "the Postgres content memory must answer a version chain")
	return sq, pgv
}

// versionAnswer builds one approved answer for a block: a version in the chain.
// Same shape as the framework's own fixture (memory/versions_test.go), so the
// two suites hold the backends to the same corpus.
func versionAnswer(id, unit, point, source, target, fingerprint string, at time.Time) memory.Entry {
	return memory.Entry{
		ID:          id,
		Unit:        unit,
		Point:       point,
		HintSrcLang: "en",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: source}}},
			"nb": {{Text: &model.TextRun{Text: target}}},
		},
		Origins: []memory.Origin{{
			Source:             "tool",
			AddedAt:            at,
			ContextFingerprint: fingerprint,
		}},
		CreatedAt: at,
		UpdatedAt: at,
	}
}

// versionRow is the comparable projection of a Version: the answer's identity
// and the governance that travels with it.
type versionRow struct {
	EntryID            string
	Source             string
	Target             string
	Point              string
	ContextFingerprint string
}

func projectVersions(versions []memory.Version) []versionRow {
	out := make([]versionRow, 0, len(versions))
	for _, v := range versions {
		out = append(out, versionRow{
			EntryID:            v.Entry.ID,
			Source:             v.Entry.VariantText("en"),
			Target:             v.Entry.VariantText("nb"),
			Point:              v.Entry.Point,
			ContextFingerprint: v.ContextFingerprint,
		})
	}
	return out
}

// seedVersionChain loads the identical chain corpus into a store.
func seedVersionChain(t *testing.T, tm versionStore, t0 time.Time, acme, other string) {
	t.Helper()
	ctx := t.Context()
	for _, e := range []memory.Entry{
		// One block, three successive answers at the same point.
		versionAnswer("v1", "u-1", acme, "Get started", "Kom i gang", "fp-old", t0),
		versionAnswer("v2", "u-1", acme, "Get started now", "Kom i gang nå", "fp-now", t0.Add(time.Hour)),
		versionAnswer("v3", "u-1", acme, "Get started today", "Kom i gang i dag", "fp-now", t0.Add(2*time.Hour)),
		// A different block at the same point, and the same block at another
		// point. Neither belongs to u-1's chain at acme.
		versionAnswer("o1", "u-2", acme, "Sign in", "Logg inn", "fp-now", t0),
		versionAnswer("m1", "u-1", other, "Get started", "Sett i gang", "fp-now", t0),
		// Approved before the chain existed: no unit, and so no block's history.
		versionAnswer("pre", "", "", "Get going", "Kom i vei", "", t0),
	} {
		require.NoError(t, tm.Add(ctx, e))
	}
}

// runVersionParity runs one chain query against SQLite (always) and, when a
// Postgres store is present, asserts the two backends project the same chain in
// the same order. It returns the SQLite rows so a case can also assert what the
// chain holds rather than only that the backends agree.
func runVersionParity(t *testing.T, sq, pg versionStore, name string, q memory.VersionQuery, excludeID string) []versionRow {
	t.Helper()
	sqVersions, err := sq.Versions(t.Context(), q, excludeID)
	require.NoError(t, err, "%s: sqlite", name)
	if pg == nil {
		return projectVersions(sqVersions)
	}
	pgVersions, err := pg.Versions(t.Context(), q, excludeID)
	require.NoError(t, err, "%s: postgres", name)
	require.Equal(t, projectVersions(sqVersions), projectVersions(pgVersions),
		"backend drift for %q", name)
	return projectVersions(sqVersions)
}

// TestMemoryParity_VersionChain holds the Postgres corpus to the same
// version-chain semantics as the framework's SQLite one (memory/versions_test.go).
//
// The server binds the content memory with a point and reads the chain from it
// twice: the platform translate assembly puts the prior version in the prompt,
// and the review context carries it as history. Both go empty when the backend
// stores no unit, which is a silent answer rather than a failure, so the parity
// suite is where it gets caught.
func TestMemoryParity_VersionChain(t *testing.T) {
	sq, pg := openVersionParityStores(t)
	t0 := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	acme := memory.NewPoint("acme", "support", "acme-help")
	other := memory.NewPoint("other", "email", "other-mail")

	seedVersionChain(t, sq, t0, acme, other)
	if pg != nil {
		seedVersionChain(t, pg, t0, acme, other)
	}

	t.Run("the chain is the block's prior answers, newest first", func(t *testing.T) {
		got := runVersionParity(t, sq, pg, "chain-newest-first",
			memory.VersionQuery{Unit: "u-1", Point: acme}, "v3")
		require.Len(t, got, 2)
		assert.Equal(t, "v2", got[0].EntryID)
		assert.Equal(t, "v1", got[1].EntryID)
		assert.Equal(t, "Kom i gang nå", got[0].Target)
	})

	t.Run("the answer in force is excluded", func(t *testing.T) {
		got := runVersionParity(t, sq, pg, "exclude-in-force",
			memory.VersionQuery{Unit: "u-1", Point: acme}, "v3")
		for _, v := range got {
			assert.NotEqual(t, "v3", v.EntryID, "the caller already has this one")
		}
	})

	t.Run("another block's answers are not in the chain", func(t *testing.T) {
		got := runVersionParity(t, sq, pg, "other-block-excluded",
			memory.VersionQuery{Unit: "u-1", Point: acme}, "")
		for _, v := range got {
			assert.NotEqual(t, "o1", v.EntryID)
		}
	})

	t.Run("a point narrows the chain to answers approved there", func(t *testing.T) {
		got := runVersionParity(t, sq, pg, "point-narrows",
			memory.VersionQuery{Unit: "u-1", Point: acme}, "")
		require.Len(t, got, 3)
		for _, v := range got {
			assert.Equal(t, acme, v.Point)
		}

		// No point returns the block's whole history, across every place it has
		// sat: what a report on a moved block wants.
		all := runVersionParity(t, sq, pg, "point-omitted",
			memory.VersionQuery{Unit: "u-1"}, "")
		assert.Len(t, all, 4)
	})

	t.Run("the governing context travels with the answer", func(t *testing.T) {
		got := runVersionParity(t, sq, pg, "governing-context",
			memory.VersionQuery{Unit: "u-1", Point: acme}, "v3")
		require.Len(t, got, 2)
		assert.Equal(t, "fp-now", got[0].ContextFingerprint)
		assert.Equal(t, "fp-old", got[1].ContextFingerprint)
	})

	t.Run("a limit trims from the newest end", func(t *testing.T) {
		got := runVersionParity(t, sq, pg, "limit",
			memory.VersionQuery{Unit: "u-1", Point: acme, Limit: 1}, "")
		require.Len(t, got, 1)
		assert.Equal(t, "v3", got[0].EntryID)
	})

	t.Run("answers approved before the chain existed are nobody's history", func(t *testing.T) {
		got := runVersionParity(t, sq, pg, "pre-chain-entries",
			memory.VersionQuery{Unit: "u-1"}, "")
		for _, v := range got {
			assert.NotEqual(t, "pre", v.EntryID, "an entry with no unit is not every block")
		}
	})

	t.Run("a chain needs a block", func(t *testing.T) {
		_, err := sq.Versions(t.Context(), memory.VersionQuery{Point: acme}, "")
		require.ErrorIs(t, err, memory.ErrVersionQueryNeedsUnit)
		if pg == nil {
			return
		}
		_, err = pg.Versions(t.Context(), memory.VersionQuery{Point: acme}, "")
		require.ErrorIs(t, err, memory.ErrVersionQueryNeedsUnit)
	})
}

// TestMemoryParity_VersionChainIsWorkspaceScoped asserts one workspace's chain
// never reaches another's. The unit is resolved per project and two workspaces
// can hold the same one, so a chain query that forgot the tenant column would
// answer with a stranger's wording and look entirely plausible doing it.
func TestMemoryParity_VersionChainIsWorkspaceScoped(t *testing.T) {
	_, pg := openVersionParityStores(t)
	if pg == nil {
		t.Skip("no Postgres reachable (BOWRAIN_TEST_POSTGRES_URL)")
	}
	_, neighbour := openVersionParityStores(t)
	require.NotNil(t, neighbour)

	t0 := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	point := memory.NewPoint("acme", "support", "acme-help")
	ctx := t.Context()
	require.NoError(t, pg.Add(ctx, versionAnswer("mine", "u-1", point, "Get started", "Kom i gang", "fp", t0)))
	require.NoError(t, neighbour.Add(ctx, versionAnswer("theirs", "u-1", point, "Get started", "Sett i gang", "fp", t0)))

	got, err := pg.Versions(ctx, memory.VersionQuery{Unit: "u-1", Point: point}, "")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "mine", got[0].Entry.ID)
}

// Two projects of a workspace that hold the same file give its blocks the same
// key. A chain asked for one project holds none of the other's answers, and
// the ones that name no project.
func TestMemoryParity_VersionChainOfOneProject(t *testing.T) {
	sq, pg := openVersionParityStores(t)
	t0 := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	for i, project := range []string{"docs", "", "app"} {
		e := versionAnswer("p"+strconv.Itoa(i), "u-1", "", "Our plans", "Fra "+project, "fp", t0.Add(time.Duration(i)*time.Hour))
		e.ProjectID = project
		require.NoError(t, sq.Add(t.Context(), e))
		if pg != nil {
			require.NoError(t, pg.Add(t.Context(), e))
		}
	}
	for project, want := range map[string][]string{"docs": {"p1", "p0"}, "app": {"p2", "p1"}, "": {"p2", "p1", "p0"}} {
		var ids []string
		for _, v := range runVersionParity(t, sq, pg, "project-"+project, memory.VersionQuery{Unit: "u-1", Project: project}, "") {
			ids = append(ids, v.EntryID)
		}
		assert.Equal(t, want, ids, "project %q", project)
	}

	// The app approves the pair the docs approved first, takes that back, and
	// an import claims the same for the site.
	pair := memory.PairHash("en", "nb", []model.Run{model.TextR("Our plans")}, []model.Run{model.TextR("Fra docs")})
	verdict := memory.Decision{Locale: "nb", Action: memory.DecisionApproved, DecidedBy: "ana", DecidedAt: t0, Unit: "u-1", ProjectID: "app", PairHash: pair}
	taken := verdict
	taken.Action, taken.DecidedAt = memory.DecisionRejected, t0.Add(time.Hour)
	claimed := verdict
	claimed.ProjectID, claimed.Imported = "site", true
	elsewhere := verdict
	elsewhere.ProjectID, elsewhere.Unit = "shop", "u-2"
	count := func(project string) int {
		return len(runVersionParity(t, sq, pg, "shared-"+project, memory.VersionQuery{Unit: "u-1", Project: project}, ""))
	}
	for _, step := range []struct {
		decision memory.Decision
		project  string
		want     int
		why      string
	}{
		{verdict, "app", 3, "it approved the pair too"},
		{taken, "app", 2, "its last verdict is a rejection"},
		{claimed, "site", 1, "an import vouches for nothing"},
		{elsewhere, "shop", 1, "that approval was of another text"},
	} {
		for _, tm := range []versionStore{sq, pg} {
			if tm == nil {
				continue
			}
			_, err := tm.(memory.DecisionHistory).RecordDecision(t.Context(), "p0", step.decision)
			require.NoError(t, err)
		}
		assert.Equal(t, step.want, count(step.project), "%s: %s", step.project, step.why)
	}

	newest := runVersionParity(t, sq, pg, "project-limit", memory.VersionQuery{Unit: "u-1", Project: "docs", Limit: 1}, "")
	require.Len(t, newest, 1, "the newer answer of the other project takes no place")
	assert.Equal(t, "p1", newest[0].EntryID)
}

// The newest answer in the language asked for, before the limit is taken. The
// server keeps an entry for each language pair. kapi keeps one for each source,
// with every language it has there, so its newest can lack one.
func TestMemoryParity_VersionChainInOneLanguage(t *testing.T) {
	t0 := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	answer := func(id, source string, hour int, langs ...model.LocaleID) memory.Entry {
		e := versionAnswer(id, "u-1", "", source, "", "fp-"+id, t0.Add(time.Duration(hour)*time.Hour))
		delete(e.Variants, "nb")
		for _, l := range langs {
			e.Variants[l] = []model.Run{model.TextR(string(l) + " for " + source)}
		}
		return e
	}
	for name, tc := range map[string]struct {
		entries []memory.Entry
		want    map[model.LocaleID][]string
	}{
		"an entry for each language": {
			[]memory.Entry{answer("fr-1", "Save file", 0, "fr"), answer("de-1", "Save file", 1, "de"), answer("de-2", "Save the file", 2, "de")},
			map[model.LocaleID][]string{"fr": {"fr-1"}, "de": {"de-2", "de-1"}, "nb": nil, "": {"de-2", "de-1", "fr-1"}},
		},
		"an entry for each source": {
			[]memory.Entry{answer("v1", "Save file", 0, "fr", "de"), answer("v2", "Save the file", 1, "de")},
			map[model.LocaleID][]string{"fr": {"v1"}, "de": {"v2", "v1"}, "nb": nil, "": {"v2", "v1"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			sq, pg := openVersionParityStores(t)
			for _, e := range tc.entries {
				require.NoError(t, sq.Add(t.Context(), e))
				if pg != nil {
					require.NoError(t, pg.Add(t.Context(), e))
				}
			}
			ids := func(q memory.VersionQuery) (out []string) {
				q.Unit = "u-1"
				for _, v := range runVersionParity(t, sq, pg, "language-"+string(q.Locale), q, "") {
					out = append(out, v.EntryID)
				}
				return out
			}
			for loc, want := range tc.want {
				assert.Equal(t, want, ids(memory.VersionQuery{Locale: loc}), "language %q", loc)
				if len(want) > 0 {
					assert.Equal(t, want[:1], ids(memory.VersionQuery{Locale: loc, Limit: 1}), "language %q", loc)
				}
			}
			assert.Equal(t, tc.want["de"], ids(memory.VersionQuery{Locale: "DE"}), "however the language is spelled")
		})
	}
}

// Two projects that approve a pair share its entry. To the one the entry does
// not name, it is what that project approved: its languages, at its time, under
// its fingerprint, with nothing that belongs to the other.
func TestMemoryParity_SharedEntryIsWhatEachProjectApproved(t *testing.T) {
	sq, pg := openVersionParityStores(t)
	t0 := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	text := func(s string) []model.Run { return []model.Run{model.TextR(s)} }
	entry := versionAnswer("shared", "u-1", memory.NewPoint("acme", "docs", ""), "Our plans", "Planene våre", "fp-docs", t0)
	entry.ProjectID, entry.Note = "docs", "for the board"
	entry.Origins[0].ItemPath = "secret/plans.md"
	later := t0.Add(time.Hour).Add(1234567 * time.Nanosecond)
	entry.Origins = append(entry.Origins, memory.Origin{Source: "approval", Key: "u-1|nb", AddedAt: later, AddedBy: "ana", Reference: later.Format(time.RFC3339Nano), ContextFingerprint: "fp-app"})
	// The docs project gives its entry a third language, which nobody in the
	// app approved.
	entry.Variants["fr"] = text("Nos projets secrets")
	approval := memory.Decision{Locale: "nb", Action: memory.DecisionApproved, DecidedBy: "ana", DecidedAt: memory.DecisionTime(later), Unit: "u-1", ProjectID: "app",
		PairHash: memory.PairHash("en", "nb", text("Our plans"), text("Planene våre"))}
	for name, tm := range map[string]versionStore{"sqlite": sq, "postgres": pg} {
		if tm == nil {
			continue
		}
		t.Run(name, func(t *testing.T) {
			require.NoError(t, tm.Add(t.Context(), entry))
			_, err := tm.(memory.DecisionHistory).RecordDecision(t.Context(), "shared", approval)
			require.NoError(t, err)
			ask := func(project string, loc model.LocaleID) []memory.Version {
				vs, err := tm.Versions(t.Context(), memory.VersionQuery{Unit: "u-1", Project: project, Locale: loc}, "")
				require.NoError(t, err)
				return vs
			}
			at := memory.DecisionTime(later)
			want := memory.Version{ContextFingerprint: "fp-app", Entry: memory.Entry{
				ID: "shared", ProjectID: "app", Unit: "u-1", HintSrcLang: "en", CreatedAt: at, UpdatedAt: at,
				Variants: map[model.LocaleID][]model.Run{"en": text("Our plans"), "nb": text("Planene våre")},
			}}
			for _, loc := range []model.LocaleID{"", "nb"} {
				got := ask("app", loc)
				require.Len(t, got, 1)
				require.Len(t, got[0].Entry.Origins, 1, "its own approval, and not where the other project holds the text")
				assert.Equal(t, "ana", got[0].Entry.Origins[0].AddedBy)
				require.Len(t, got[0].Entry.Decisions, 1)
				got[0].Entry.Origins, got[0].Entry.Decisions = nil, nil
				assert.Equal(t, want, got[0], "language %q", loc)
			}
			assert.Empty(t, ask("app", "fr"), "an approval of one language says nothing about another")
			require.Len(t, ask("docs", "fr"), 1)
			require.Len(t, ask("docs", ""), 1)
			assert.Len(t, ask("docs", "")[0].Entry.Variants, 3)
			assert.Empty(t, ask("site", ""))
		})
	}
}

// Texts approved with the same pair share its entry, and each approval carries
// the point, the rules and the text it was given for. A draft asks from where its
// project holds the text, and gets the pair under the rules that approval stood
// under. A text whose approval was taken back has no version of the pair, though
// the other's keeps the entry.
func TestMemoryParity_AnApprovalStandsAtItsOwnPoint(t *testing.T) {
	t0 := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	source, target := []model.Run{model.TextR("Our plans")}, []model.Run{model.TextR("Planene våre")}
	guides, app := memory.NewPoint("acme", "guides", ""), memory.NewPoint("acme", "app", "")
	type text struct{ project, unit, point, rules string }
	approval := func(x text, at time.Time) memory.Origin {
		return memory.Origin{Source: "approval", Key: x.unit + "|nb", AddedAt: at, AddedBy: "ana", Reference: at.Format(time.RFC3339Nano),
			ContextFingerprint: x.rules, Locale: "nb", ProjectID: x.project, Point: x.point, Unit: x.unit}
	}
	verdict := func(x text, action string, at time.Time) memory.Decision {
		return memory.Decision{Locale: "nb", Action: action, DecidedBy: "ana", DecidedAt: at, Unit: x.unit, ProjectID: x.project,
			PairHash: memory.PairHash("en", "nb", source, target)}
	}
	// The entry names the first text, and the second is approved an hour later.
	first := text{"docs", "u-1", guides, "fp-first"}
	for name, second := range map[string]text{
		"two projects":                    {"app", "u-2", app, "fp-second"},
		"two projects with the same file": {"app", "u-1", app, "fp-second"},
		"one project that says it twice":  {"docs", "u-2", app, "fp-second"},
	} {
		sq, pg := openVersionParityStores(t)
		for backend, tm := range map[string]versionStore{"sqlite": sq, "postgres": pg} {
			if tm == nil {
				continue
			}
			t.Run(name+"/"+backend, func(t *testing.T) {
				entry := versionAnswer("shared", first.unit, first.point, "Our plans", "Planene våre", "", t0)
				entry.ProjectID, entry.Origins = first.project, []memory.Origin{approval(first, t0)}
				require.NoError(t, tm.Add(t.Context(), entry))
				added, err := tm.(originAdder).AddOrigin(t.Context(), "shared", approval(second, t0.Add(time.Hour)), nil)
				require.NoError(t, err)
				require.True(t, added)
				record := func(d memory.Decision) {
					t.Helper()
					_, err := tm.(memory.DecisionHistory).RecordDecision(t.Context(), "shared", d)
					require.NoError(t, err)
				}
				record(verdict(first, memory.DecisionApproved, t0))
				record(verdict(second, memory.DecisionApproved, t0.Add(time.Hour)))
				// rules is what the pair stands under for x, asked for from point,
				// and nothing when x has no version of it there.
				rules := func(x text, point string) (out []string) {
					vs, err := tm.Versions(t.Context(), memory.VersionQuery{Unit: x.unit, Project: x.project, Point: point, Locale: "nb"}, "")
					require.NoError(t, err)
					for _, v := range vs {
						assert.Equal(t, x.unit, v.Entry.Unit)
						assert.Equal(t, x.point, v.Entry.Point)
						assert.Equal(t, "Planene våre", v.Entry.VariantText("nb"))
						assert.Len(t, v.Entry.Origins, 1, "its own approval")
						out = append(out, v.ContextFingerprint)
					}
					return out
				}
				assert.Equal(t, []string{"fp-first"}, rules(first, guides), "not the newer approval of the other text")
				assert.Equal(t, []string{"fp-second"}, rules(second, app), "though the entry names the other text")
				assert.Empty(t, rules(second, guides), "the point the entry names is the other text's")
				assert.Empty(t, rules(first, app))
				assert.Equal(t, []string{"fp-first"}, rules(first, ""))
				assert.Equal(t, []string{"fp-second"}, rules(second, ""))
				assert.Empty(t, rules(text{project: "site", unit: first.unit}, ""), "it approved nothing")

				record(verdict(first, memory.DecisionRejected, t0.Add(2*time.Hour)))
				assert.Empty(t, rules(first, guides), "rejected since, though the entry names the text")
				assert.Equal(t, []string{"fp-second"}, rules(second, app))
			})
		}
	}
}

// originAdder is the part of both stores an approval writes through.
type originAdder interface {
	AddOrigin(ctx context.Context, id string, origin memory.Origin, properties map[string]string) (bool, error)
}

// An origin keeps how its target was made and the file its block sat in, on
// both backends, whether it arrives with the entry or is added to it later.
func TestOriginProvenanceParity(t *testing.T) {
	stores := map[string]memory.Store{"sqlite": openParitySQLiteMemory(t)}
	if pg, ok := maybePostgresMemory(t); ok {
		stores["postgres"] = pg
	}
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for name, tm := range stores {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			entry := versionAnswer("prov-1", "u-1", "", "Sign in", "Logg inn", "fp", at)
			entry.Origins[0].Source = "approval"
			entry.Origins[0].Key = "u-1"
			entry.Origins[0].TargetKind = "ai"
			entry.Origins[0].ItemPath = "locales/en.json"
			full := memorytest.FullOrigin(t)
			entry.Origins = append(entry.Origins, full)
			require.NoError(t, tm.Add(ctx, entry))

			added, err := tm.(originAdder).AddOrigin(ctx, "prov-1", memory.Origin{
				Source:     "approval",
				Key:        "u-2",
				AddedAt:    at.Add(time.Hour),
				TargetKind: "human",
				ItemPath:   "docs/intro.md",
			}, nil)
			require.NoError(t, err)
			require.True(t, added)

			got, ok, err := tm.GetEntry(ctx, "prov-1")
			require.NoError(t, err)
			require.True(t, ok)
			require.Len(t, got.Origins, 3)
			for i := range got.Origins {
				got.Origins[i].AddedAt = got.Origins[i].AddedAt.UTC()
			}
			assert.Equal(t, "ai", got.Origins[0].TargetKind)
			assert.Equal(t, "locales/en.json", got.Origins[0].ItemPath)
			assert.Equal(t, full, got.Origins[1], "every field an entry write brings")
			assert.Equal(t, "human", got.Origins[2].TargetKind)
			assert.Equal(t, "docs/intro.md", got.Origins[2].ItemPath)

			// An approval given again replaces its record. One for another
			// language or by another project is a record of its own.
			for range 2 {
				_, err = tm.(originAdder).AddOrigin(ctx, "prov-1", full, nil)
				require.NoError(t, err)
			}
			for _, change := range []func(*memory.Origin){
				func(o *memory.Origin) { o.Locale = "fr" },
				func(o *memory.Origin) { o.ProjectID = "another" },
			} {
				o := full
				change(&o)
				_, err = tm.(originAdder).AddOrigin(ctx, "prov-1", o, nil)
				require.NoError(t, err)
			}
			got, _, err = tm.GetEntry(ctx, "prov-1")
			require.NoError(t, err)
			require.Len(t, got.Origins, 5)
			got.Origins[2].AddedAt = got.Origins[2].AddedAt.UTC()
			assert.Equal(t, full, got.Origins[2], "every field an approval brings")
		})
	}
}

// Both stores keep a pair's review history the same way: once per decision,
// oldest first, bound to the pair it judged, attached by GetEntry and
// Entries, and kept after the entry is deleted. A decision that arrives with
// an entry write is marked imported and never stands in for a server record.
func TestDecisionHistoryParity(t *testing.T) {
	stores := map[string]memory.Store{"sqlite": openParitySQLiteMemory(t)}
	if pg, ok := maybePostgresMemory(t); ok {
		stores["postgres"] = pg
	}
	at := time.Date(2026, 12, 20, 12, 0, 0, 123456789, time.UTC)
	run := func(s string) []model.Run { return []model.Run{{Text: &model.TextRun{Text: s}}} }
	pair := memory.PairHash("en", "nb", run("Sign in"), run("Logg inn"))
	approved := memory.Decision{
		Locale: "nb", Action: memory.DecisionApproved, DecidedBy: "ana",
		DecidedAt: at, Unit: "u-1", ItemPath: "locales/en.json", ProjectID: "p1", PairHash: pair,
	}
	rejected := memory.Decision{
		Locale: "nb", Action: memory.DecisionRejected, DecidedBy: "ben",
		DecidedAt: at.Add(time.Hour), Note: "too formal", Reasons: []string{"style", "terms"},
		Unit: "u-1", ItemPath: "locales/en.json", ProjectID: "p1", PairHash: pair,
	}
	kept := func(d memory.Decision) memory.Decision {
		d.DecidedAt = memory.DecisionTime(d.DecidedAt)
		return d
	}
	for name, tm := range stores {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			h, ok := tm.(memory.DecisionHistory)
			require.True(t, ok, "the store keeps a decision history")

			require.NoError(t, tm.Add(ctx, versionAnswer("hist-1", "u-1", "", "Sign in", "Logg inn", "fp", at)))
			for _, d := range []memory.Decision{approved, rejected, rejected} {
				_, err := h.RecordDecision(ctx, "hist-1", d)
				require.NoError(t, err)
			}

			got, ok, err := tm.GetEntry(ctx, "hist-1")
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, []memory.Decision{kept(approved), kept(rejected)}, got.Decisions,
				"each decision once, oldest first")

			all, err := tm.Entries(ctx)
			require.NoError(t, err)
			require.Len(t, all, 1)
			assert.Len(t, all[0].Decisions, 2)

			require.NoError(t, tm.Delete(ctx, "hist-1"))
			history, err := h.Decisions(ctx, "hist-1")
			require.NoError(t, err)
			assert.Equal(t, []memory.Decision{kept(approved), kept(rejected)}, history,
				"the history outlives the entry")
		})
	}
}

// An entry written under a pair's id with other content shows none of that
// pair's decisions, and the decisions come back when the pair does.
func TestDecisionHistoryIsBoundToThePair(t *testing.T) {
	stores := map[string]memory.Store{"sqlite": openParitySQLiteMemory(t)}
	if pg, ok := maybePostgresMemory(t); ok {
		stores["postgres"] = pg
	}
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	run := func(s string) []model.Run { return []model.Run{{Text: &model.TextRun{Text: s}}} }
	approved := memory.Decision{
		Locale: "nb", Action: memory.DecisionApproved, DecidedBy: "ana", DecidedAt: at,
		PairHash: memory.PairHash("en", "nb", run("Sign in"), run("Logg inn")),
	}
	for name, tm := range stores {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			h := tm.(memory.DecisionHistory)
			require.NoError(t, tm.Add(ctx, versionAnswer("bind-1", "u-1", "", "Sign in", "Logg inn", "fp", at)))
			_, err := h.RecordDecision(ctx, "bind-1", approved)
			require.NoError(t, err)

			// Another pair written under the same id.
			require.NoError(t, tm.Add(ctx, versionAnswer("bind-1", "u-1", "", "Delete account", "Slett konto", "fp", at)))
			got, ok, err := tm.GetEntry(ctx, "bind-1")
			require.NoError(t, err)
			require.True(t, ok)
			assert.Empty(t, got.Decisions, "the approval judged another pair")

			require.NoError(t, tm.Add(ctx, versionAnswer("bind-1", "u-1", "", "Sign in", "Logg inn", "fp", at)))
			got, _, err = tm.GetEntry(ctx, "bind-1")
			require.NoError(t, err)
			assert.Len(t, got.Decisions, 1, "the pair is back, and so is its approval")
		})
	}
}

// A decision carried by an entry write is recorded as imported, bound to the
// written pair, with the request's recorder in place of the one the payload
// claims. One that names another pair is dropped. It never blocks or stands
// in for the server's own record of the same decision.
func TestImportedDecisionsAreMarked(t *testing.T) {
	stores := map[string]memory.Store{"sqlite": openParitySQLiteMemory(t)}
	if pg, ok := maybePostgresMemory(t); ok {
		stores["postgres"] = pg
	}
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	run := func(s string) []model.Run { return []model.Run{{Text: &model.TextRun{Text: s}}} }
	pair := memory.PairHash("en", "nb", run("Sign in"), run("Logg inn"))
	claimed := memory.Decision{
		Locale: "nb", Action: memory.DecisionApproved, DecidedBy: "admin@example.com", DecidedAt: at,
		RecordedBy: "server",
	}
	elsewhere := claimed
	elsewhere.PairHash = memory.PairHash("en", "nb", run("Sign in"), run("Pålogging"))
	for name, tm := range stores {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			h := tm.(memory.DecisionHistory)
			entry := versionAnswer("imp-1", "u-1", "", "Sign in", "Logg inn", "fp", at)
			entry.Decisions = []memory.Decision{claimed}
			require.NoError(t, tm.Add(memory.WithRecorder(ctx, "user-importing"), entry))

			// A write with no recorder on its request names nobody, whatever
			// the payload says.
			other := versionAnswer("imp-2", "u-2", "", "Sign out", "Logg ut", "fp", at)
			other.Decisions = []memory.Decision{claimed}
			require.NoError(t, tm.Add(ctx, other))
			unnamed, _, err := tm.GetEntry(ctx, "imp-2")
			require.NoError(t, err)
			require.Len(t, unnamed.Decisions, 1)
			assert.Empty(t, unnamed.Decisions[0].RecordedBy, "a payload never names the recorder")

			// A verdict on another wording does not attach to this one.
			moved := versionAnswer("imp-3", "u-3", "", "Sign in", "Logg inn", "fp", at)
			moved.Decisions = []memory.Decision{elsewhere}
			require.NoError(t, tm.Add(ctx, moved))
			rebound, _, err := tm.GetEntry(ctx, "imp-3")
			require.NoError(t, err)
			assert.Empty(t, rebound.Decisions, "a decision on another pair is dropped, not rebound")

			got, _, err := tm.GetEntry(ctx, "imp-1")
			require.NoError(t, err)
			require.Len(t, got.Decisions, 1)
			assert.True(t, got.Decisions[0].Imported, "a written decision is marked imported")
			assert.Equal(t, "user-importing", got.Decisions[0].RecordedBy, "the request's user records it, not the payload's")
			assert.Equal(t, pair, got.Decisions[0].PairHash, "bound to the pair written")
			assert.Equal(t, "admin@example.com", got.Decisions[0].DecidedBy, "the claim is kept as a claim")

			// The server's record of the same verdict is its own row.
			genuine := claimed
			genuine.PairHash, genuine.RecordedBy = pair, ""
			added, err := h.RecordDecision(ctx, "imp-1", genuine)
			require.NoError(t, err)
			assert.True(t, added, "an imported row does not block the server's record")
			got, _, err = tm.GetEntry(ctx, "imp-1")
			require.NoError(t, err)
			require.Len(t, got.Decisions, 2)
			assert.False(t, got.Decisions[0].Imported)
			assert.True(t, got.Decisions[1].Imported)
		})
	}
}

// A decision is bound to the full run content of the pair it judged. A pair
// that differs from it only in an inline code's data, or only in a plural
// branch other than "other", has the same text and is another pair, and an
// entry holding it shows none of the decision's history.
func TestDecisionHistoryIsBoundToTheFullRunContent(t *testing.T) {
	stores := map[string]memory.Store{"sqlite": openParitySQLiteMemory(t)}
	if pg, ok := maybePostgresMemory(t); ok {
		stores["postgres"] = pg
	}
	at := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	link := func(href string) []model.Run {
		return []model.Run{
			model.TextR("See "),
			model.PhR(model.PlaceholderRun{ID: "1", Type: "link", Data: `<a href="` + href + `"/>`, Equiv: "[link]"}),
		}
	}
	plural := func(one string) []model.Run {
		return []model.Run{model.PluralR(model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
			model.PluralOne: {model.TextR(one)}, model.PluralOther: {model.TextR("# filer")},
		}})}
	}
	cases := []struct {
		name         string
		source       []model.Run
		judged, held []model.Run
	}{
		{"an inline code's data", link("https://example.com/terms"), link("https://example.com/a"), link("https://example.com/b")},
		{"a plural branch other than other", plural("# file"), plural("# fil"), plural("# filer igjen")},
	}
	for name, tm := range stores {
		for i, c := range cases {
			t.Run(name+"/"+c.name, func(t *testing.T) {
				ctx := t.Context()
				require.Equal(t, model.RunsText(c.judged), model.RunsText(c.held), "the two pairs have the same text")
				id := fmt.Sprintf("full-%d", i)
				e := versionAnswer(id, "u-1", "", "", "", "fp", at)
				e.Variants = map[model.LocaleID][]model.Run{"en": c.source, "nb": c.held}
				require.NoError(t, tm.Add(ctx, e))
				h := tm.(memory.DecisionHistory)
				_, err := h.RecordDecision(ctx, id, memory.Decision{
					Locale: "nb", Action: memory.DecisionApproved, DecidedBy: "ana", DecidedAt: at,
					Unit: "u-1", PairHash: memory.PairHash("en", "nb", c.source, c.judged),
				})
				require.NoError(t, err)
				got, ok, err := tm.GetEntry(ctx, id)
				require.NoError(t, err)
				require.True(t, ok)
				assert.Empty(t, got.Decisions, "a decision about another pair is not attached")

				// The pair it judged keeps it.
				_, err = h.RecordDecision(ctx, id, memory.Decision{
					Locale: "nb", Action: memory.DecisionApproved, DecidedBy: "ben", DecidedAt: at,
					Unit: "u-1", PairHash: memory.PairHash("en", "nb", c.source, c.held),
				})
				require.NoError(t, err)
				got, _, err = tm.GetEntry(ctx, id)
				require.NoError(t, err)
				require.Len(t, got.Decisions, 1)
				assert.Equal(t, "ben", got.Decisions[0].DecidedBy)
			})
		}
	}
}
