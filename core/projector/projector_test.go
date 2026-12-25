package projector_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/memory/memorytest"
)

const key = workspace.ProjectKey("prj_docs")

// open binds a projector to a fresh workspace and a project store in it.
func open(t *testing.T) (*projector.Projector, *workspace.Workspace, *projectdb.DB) {
	t.Helper()
	ctx := t.Context()
	ws, err := workspace.OpenLocal(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, project.StateDirName), 0o755))
	contextDB, err := ws.Context(ctx, key)
	require.NoError(t, err)
	db, err := projectdb.Open(ctx, project.LayoutAt(root), projectdb.WithWorkspace(projectdb.Stores{
		Context: contextDB, Graph: ws.Registry(),
	}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	p, err := projector.ForProject(personLog{ws}, key, db)
	require.NoError(t, err)
	return p, ws, db
}

// testPerson is the person a test's projector writes as.
var testPerson = optypes.Actor{Kind: optypes.ActorPerson, Name: "dana"}

// personLog is a workspace's log on which every store write records a
// person as its author (projector.Attribute), as a checkout's admitted log
// records the actor it judged a write by.
type personLog struct{ *workspace.Workspace }

func (l personLog) Record(ctx context.Context, ops ...workspace.Op) ([]workspace.Op, error) {
	return l.RecordIf(ctx, nil, ops...)
}

func (l personLog) RecordIf(ctx context.Context, expect []workspace.Expect, ops ...workspace.Op) ([]workspace.Op, error) {
	out := make([]workspace.Op, len(ops))
	for i, op := range ops {
		attributed, err := projector.Attribute(op, testPerson)
		if err != nil {
			return nil, err
		}
		out[i] = attributed
	}
	return l.Workspace.RecordIf(ctx, expect, out...)
}

func concept(id, text string, status model.TermStatus) termtypes.Concept {
	return termtypes.Concept{ID: id, Terms: []termtypes.Term{{Text: text, Locale: "en", Status: status}}}
}

func entry(id, source, target string) memory.Entry {
	return memory.Entry{
		ID:          id,
		HintSrcLang: "en",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: source}}},
			"nb": {{Text: &model.TextRun{Text: target}}},
		},
		Origins: []memory.Origin{{Source: "user", AddedBy: "test"}},
	}
}

// The log carries what an origin records, for an entry written whole and for an
// origin added to one, so a store built again from the log holds all of it.
func TestRebuildKeepsEverythingAnOriginRecords(t *testing.T) {
	p, _, db := open(t)
	ctx := t.Context()
	full := memorytest.FullOrigin(t)
	another, third := full, full
	another.Locale, third.ProjectID = "fr", "prj_other"
	e := entry("m-1", "Save", "Lagre")
	e.Origins = []memory.Origin{full}
	require.NoError(t, p.Memory().Add(ctx, e))
	add := []projector.OriginAdd{{EntryID: "m-1", Origin: another}, {EntryID: "m-1", Origin: third}}
	require.NoError(t, p.Memory().AddOrigins(ctx, add))
	require.NoError(t, p.Memory().AddOrigins(ctx, add), "the same record again adds nothing")
	for _, when := range []string{"written", "built again"} {
		if when == "built again" {
			_, err := p.Rebuild(ctx)
			require.NoError(t, err)
		}
		held, ok, err := db.Memory().GetEntry(ctx, "m-1")
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, []memory.Origin{full, another, third}, held.Origins, when)
	}
}

// writeMixedLog makes the writes every surface makes, through the projector.
// Concepts are put, edited and deleted, and a relation is added. Content
// memory is added one entry at a time and in bulk, an entry is deleted, and an
// import session is recorded. A voice profile is created and edited, a rule is
// widened and another narrowed, and a batch reads a bundle.
func writeMixedLog(t *testing.T, p *projector.Projector, n int) {
	t.Helper()
	ctx := t.Context()
	tb, tm, vc, rules := p.Terms(), p.Memory(), p.Voice(), p.Rules()

	require.NoError(t, tb.AddConcept(ctx, concept("c-quickcast", "Quickcast", model.TermPreferred)))
	require.NoError(t, tb.AddConcept(ctx, concept("c-quick-cast", "Quick cast", model.TermForbidden)))
	require.NoError(t, tb.AddRelation(ctx, termtypes.ConceptRelation{
		ID: "r1", SourceID: "c-quick-cast", TargetID: "c-quickcast", RelationType: graph.LabelBroader,
	}))
	edited := concept("c-quickcast", "Quickcast", model.TermPreferred)
	edited.Definition = "the product's streaming feature"
	require.NoError(t, tb.AddConcept(ctx, edited))
	require.NoError(t, tb.AddConcept(ctx, concept("c-gone", "Gone", model.TermPreferred)))
	require.NoError(t, tb.DeleteConcept(ctx, "c-gone"))

	require.NoError(t, tm.Add(ctx, entry("m-1", "Save", "Lagre")))
	require.NoError(t, tm.Add(ctx, entry("m-2", "Cancel", "Avbryt")))
	require.NoError(t, tm.Delete(ctx, "m-2"))
	require.NoError(t, tm.CreateImportSession(ctx, memory.ImportSession{ID: "s1", FileKey: "seed.tmx", SrcLang: "en"}))
	bulk := make([]memory.Entry, 0, n)
	for i := range n {
		bulk = append(bulk, entry(fmt.Sprintf("b-%05d", i), fmt.Sprintf("Sentence %d", i), fmt.Sprintf("Setning %d", i)))
	}
	require.NoError(t, tm.BulkAddWithStream(ctx, bulk, ""))
	require.NoError(t, tm.RebuildSearchIndex(ctx))

	prof := &coreprofile.VoiceProfile{ID: "house", Name: "House voice"}
	require.NoError(t, vc.CreateProfile(ctx, prof))
	prof.Description = "plain and direct"
	require.NoError(t, vc.UpdateProfile(ctx, prof))
	assert.Equal(t, 2, prof.Version, "an update archives the version it replaces")

	require.NoError(t, rules.WidenRule(ctx, workspace.Rule{ID: "prj_docs\x00a", Kind: "term", Origin: key, Payload: []byte(`{"a":1}`)}))
	require.NoError(t, rules.WidenRule(ctx, workspace.Rule{ID: "prj_docs\x00b", Kind: "term", Origin: key, Payload: []byte(`{"b":1}`)}))
	require.NoError(t, rules.NarrowRule(ctx, "prj_docs\x00b"))

	batch := p.With(projector.Origin{By: "import", Source: ".kapi/terms.json"}).Batch()
	for i := range 40 {
		require.NoError(t, batch.Terms().AddConcept(ctx, concept(fmt.Sprintf("imp-%02d", i), fmt.Sprintf("Imported %d", i), model.TermPreferred)))
	}
	require.NoError(t, batch.Memory().Add(ctx, entry("m-imp", "Open", "Åpne")))
	for i := range 40 {
		// Single writes collected in a batch, which apply in one transaction.
		require.NoError(t, batch.Memory().Add(ctx, entry(fmt.Sprintf("m-batch-%02d", i), fmt.Sprintf("Batched %d", i), "x")))
	}
	require.NoError(t, batch.Commit(ctx))
	for i := range 40 {
		// Single writes, one operation each, which a rebuild replays together.
		require.NoError(t, tm.Add(ctx, entry(fmt.Sprintf("m-single-%02d", i), fmt.Sprintf("Single %d", i), "y")))
	}
}

// snapshot renders every row of the projection tables, so two stores can be
// compared.
func snapshot(t *testing.T, ws *workspace.Workspace, db *projectdb.DB) map[string][]string {
	t.Helper()
	ctx := t.Context()
	raw := db.Raw()
	rows, err := raw.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND sql NOT LIKE 'CREATE VIRTUAL%'
		AND (name LIKE 'tm\_%' ESCAPE '\' OR name LIKE 'tb\_%' ESCAPE '\' OR name IN ('voice_profiles', 'voice_profile_versions',
			'unit_decision', 'document_adoption', 'block_history', 'block_history_op'))`)
	require.NoError(t, err)
	var tables []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		if strings.HasSuffix(name, "_migrations") || strings.Contains(name, "_trigram_") || strings.Contains(name, "_search_") {
			continue
		}
		tables = append(tables, name)
	}
	require.NoError(t, rows.Close())

	out := map[string][]string{}
	for _, table := range tables {
		rows, err := raw.QueryContext(ctx, `SELECT * FROM "`+table+`"`)
		require.NoError(t, err)
		cols, err := rows.Columns()
		require.NoError(t, err)
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			require.NoError(t, rows.Scan(ptrs...))
			var cells []string
			for i, c := range cols {
				cells = append(cells, fmt.Sprintf("%s=%v", c, vals[i]))
			}
			out[table] = append(out[table], strings.Join(cells, "|"))
		}
		require.NoError(t, rows.Close())
		sort.Strings(out[table])
	}
	held, err := ws.WidenedRules(ctx, "")
	require.NoError(t, err)
	for _, r := range held {
		out["workspace_rules"] = append(out["workspace_rules"], fmt.Sprintf("%s|%s|%s", r.ID, r.Payload, r.At.Format(time.RFC3339Nano)))
	}
	return out
}

func TestRebuildEqualsTheIncrementalState(t *testing.T) {
	p, ws, db := open(t)
	writeMixedLog(t, p, 3000)
	before := snapshot(t, ws, db)
	require.NotEmpty(t, before["tb_concepts"])
	require.NotEmpty(t, before["tm_entries"])
	require.Len(t, before["workspace_rules"], 1)

	// The stores keep seconds: a rebuild in a later second shows any timestamp
	// taken from the clock rather than from the operation.
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second)))
	report, err := p.Rebuild(t.Context())
	require.NoError(t, err)
	assert.Empty(t, report.Failed)
	assert.Positive(t, report.Operations[projector.KindMemory])

	assert.Equal(t, before, snapshot(t, ws, db), "a rebuild from the log writes the rows the writes left")

	for _, text := range []string{"Sentence 7", "Batched 7", "Single 7"} {
		hits, err := db.Memory().LookupText(t.Context(), text, "en", "nb", memory.LookupOptions{MinScore: 0.5, MaxResults: 1})
		require.NoError(t, err)
		require.NotEmpty(t, hits, "the search indexes are rebuilt with the rows: %s", text)
		found, total, err := db.Memory().SearchEntries(t.Context(), memory.SearchParams{Query: text, Limit: 1})
		require.NoError(t, err)
		require.Positive(t, total, "full-text search finds %s", text)
		require.NotEmpty(t, found)
	}
}

func TestWritingWhatTheStoreHoldsRecordsNothing(t *testing.T) {
	p, ws, db := open(t)
	ctx := t.Context()
	c := concept("c1", "Quickcast", model.TermPreferred)
	require.NoError(t, p.Terms().AddConcept(ctx, c))
	require.NoError(t, p.Memory().Add(ctx, entry("m1", "Save", "Lagre")))
	head, err := ws.Head(ctx)
	require.NoError(t, err)
	held, _, err := db.Terms().GetConcept(ctx, "c1")
	require.NoError(t, err)

	time.Sleep(1100 * time.Millisecond) // past the store's one-second timestamps
	require.NoError(t, p.Terms().AddConcept(ctx, c))
	require.NoError(t, p.Memory().Add(ctx, entry("m1", "Save", "Lagre")))
	again, err := ws.Head(ctx)
	require.NoError(t, err)
	assert.Equal(t, head, again, "an unchanged concept and entry record nothing")
	still, _, err := db.Terms().GetConcept(ctx, "c1")
	require.NoError(t, err)
	assert.Equal(t, held.UpdatedAt, still.UpdatedAt, "and move no timestamp")
}

func TestCatchUpAppliesWhatAnotherWriterRecorded(t *testing.T) {
	p, ws, db := open(t)
	ctx := t.Context()

	// A second projector stands in for another process: it records into the
	// shared log, and the store is then rewound to before that write.
	elsewhere, err := projector.ForProject(ws, key, db)
	require.NoError(t, err)
	require.NoError(t, elsewhere.Terms().AddConcept(ctx, concept("c1", "Quickcast", model.TermPreferred)))

	// Rewind this store's view to before that write, as a process that was
	// not running would find it.
	_, err = db.Raw().ExecContext(ctx, `UPDATE projector_cursor SET seq = 0`)
	require.NoError(t, err)
	_, err = db.Raw().ExecContext(ctx, `DELETE FROM tb_concepts`)
	require.NoError(t, err)

	require.NoError(t, p.CatchUp(ctx))
	_, ok, err := db.Terms().GetConcept(ctx, "c1")
	require.NoError(t, err)
	assert.True(t, ok, "catching up applies the write the log holds")
}

func TestLargeWritesSplitAcrossOperations(t *testing.T) {
	p, ws, _ := open(t)
	ctx := t.Context()
	bulk := make([]memory.Entry, 0, 4500)
	for i := range 4500 {
		bulk = append(bulk, entry(fmt.Sprintf("b-%05d", i), fmt.Sprintf("Sentence %d", i), "x"))
	}
	require.NoError(t, p.Memory().BulkAddWithStream(ctx, bulk, ""))
	ops, err := ws.Select(ctx, workspace.OpQuery{KindPrefix: projector.KindMemory})
	require.NoError(t, err)
	assert.Len(t, ops, 1, "one write is one operation")
	assert.Contains(t, string(ops[0].Payload), `"blob"`, "and its entries sit in a blob")
}

// TestBulkAddReplacingIsOneOperation pins that an entry a write moves to a new
// id is deleted in the operation that adds it, and that a rebuild from the log
// meets the same state.
func TestBulkAddReplacingIsOneOperation(t *testing.T) {
	p, ws, db := open(t)
	ctx := t.Context()
	require.NoError(t, p.Memory().BulkAddWithStream(ctx, []memory.Entry{entry("old", "Bee", "Abeille")}, ""))
	before, err := ws.Select(ctx, workspace.OpQuery{KindPrefix: projector.KindMemory})
	require.NoError(t, err)

	require.NoError(t, p.Memory().BulkAddReplacing(ctx, []memory.Entry{entry("new", "Bee", "Abeille")}, "", []string{"old"}))
	after, err := ws.Select(ctx, workspace.OpQuery{KindPrefix: projector.KindMemory})
	require.NoError(t, err)
	assert.Len(t, after, len(before)+1, "the move is one operation")

	check := func() {
		_, held, err := db.Memory().GetEntry(ctx, "old")
		require.NoError(t, err)
		assert.False(t, held)
		_, held, err = db.Memory().GetEntry(ctx, "new")
		require.NoError(t, err)
		assert.True(t, held)
	}
	check()
	_, err = p.Rebuild(ctx)
	require.NoError(t, err)
	check()
}

func TestEmbeddedLayoutAppliesWithoutALog(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, project.StateDirName), 0o755))
	db, err := projectdb.Open(t.Context(), project.LayoutAt(root))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	p, err := projector.ForProject(nil, "", db)
	require.NoError(t, err)
	require.NoError(t, p.Terms().AddConcept(context.Background(), concept("c1", "Quickcast", model.TermPreferred)))
	_, ok, err := db.Terms().GetConcept(t.Context(), "c1")
	require.NoError(t, err)
	assert.True(t, ok)
	_, err = p.Rebuild(t.Context())
	require.Error(t, err, "a store with no log has nothing to rebuild from")
}

// A project removed from the workspace starts again with an empty context
// (workspace.Forget). The log keeps the operations from before the removal,
// and neither a store that starts from nothing nor a rebuild applies them.
func TestAForgottenProjectStartsAfresh(t *testing.T) {
	ctx := t.Context()
	ws, err := workspace.OpenLocal(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	bind := func() (*projector.Projector, *projectdb.DB) {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, project.StateDirName), 0o755))
		contextDB, err := ws.Context(ctx, key)
		require.NoError(t, err)
		db, err := projectdb.Open(ctx, project.LayoutAt(root), projectdb.WithWorkspace(projectdb.Stores{
			Context: contextDB, Graph: ws.Registry(),
		}))
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		p, err := projector.ForProject(ws, key, db)
		require.NoError(t, err)
		require.NoError(t, p.CatchUp(ctx))
		return p, db
	}
	has := func(db *projectdb.DB, id string) bool {
		_, ok, err := db.Terms().GetConcept(ctx, id)
		require.NoError(t, err)
		return ok
	}

	p, db := bind()
	require.NoError(t, p.Terms().AddConcept(ctx, concept("before", "Quickcast", model.TermPreferred)))
	require.True(t, has(db, "before"))
	require.NoError(t, db.Close())
	require.NoError(t, ws.Forget(ctx, key))

	p, db = bind()
	assert.False(t, has(db, "before"), "the store starts after the removal")
	require.NoError(t, p.Terms().AddConcept(ctx, concept("after", "Slowcast", model.TermPreferred)))

	_, err = p.Rebuild(ctx)
	require.NoError(t, err)
	assert.False(t, has(db, "before"), "a rebuild starts after the removal too")
	assert.True(t, has(db, "after"), "and replays what came after it")
}
