package host

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/memory"
)

// An import counts the decisions it records. A shard line an earlier release
// wrote for what a pass produced is left out of the ledger, and out of the
// count the import reports.
func TestImportDecisionRecord_CountsTheDecisionsItRecords(t *testing.T) {
	dir := t.TempDir()
	committed := filepath.Join(dir, "units")
	st, err := state.OpenWork(t.Context(), filepath.Join(dir, "work.db"), committed)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	produced := state.UnitState{Unit: "produced", Variant: model.Variant("nb"), Scope: "d-1",
		ContentHash: state.SourceHash("Hello"), TargetHash: state.TargetHash("Hei")}
	decided := state.UnitState{Unit: "decided", Variant: model.Variant("nb"), Scope: "d-1",
		Status: model.TargetStatusEstablished, Decision: state.Decision{ReviewState: "approved"},
		ContentHash: state.SourceHash("Goodbye"), TargetHash: state.TargetHash("Ha det")}
	require.NoError(t, state.WriteCommitted(committed, []state.UnitState{produced, decided}))

	n, left, err := importDecisionRecord(t.Context(), st, committed)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Zero(t, left)
}

// The report says how many older decisions an import left out and why, also when it
// left out all of them.
func TestImportProjectContext_SaysWhatItLeftOut(t *testing.T) {
	a, root, recipe := writePortableProject(t)
	recordDir := project.LayoutAt(root).Export().UnitStateDir()
	read := func(verdict, at string) (ContextImport, string) {
		t.Helper()
		status := model.TargetStatusEstablished
		if verdict == ReviewDecisionRejected {
			status = model.TargetStatusDraft
		}
		require.NoError(t, state.WriteCommitted(recordDir, []state.UnitState{{Unit: "greeting", Variant: model.Variant("nb"), Scope: "d-1",
			Status: status, Decision: state.Decision{ReviewState: verdict, By: "reviewer", At: at}, Updated: at,
			ContentHash: state.SourceHash("Hello"), TargetHash: state.TargetHash("Hei")}}))
		res, err := a.ImportProjectContext(t.Context(), recipe, ContextImportRequest{})
		require.NoError(t, err)
		var out bytes.Buffer
		require.NoError(t, res.FormatText(&out))
		return res, out.String()
	}
	res, out := read(ReviewDecisionRejected, "2026-03-02T10:00:00Z")
	assert.Equal(t, []int{1, 0}, []int{res.Decisions, res.DecisionsLeftOut})
	assert.NotContains(t, out, "left out")

	res, out = read(ReviewDecisionApproved, "2026-03-01T10:00:00Z")
	assert.Equal(t, []int{0, 1}, []int{res.Decisions, res.DecisionsLeftOut})
	assert.Contains(t, out, "  1 older decision left out, because this project has decided again since or withdrawn the decision\n")
	assert.NotContains(t, out, "holds no context")
}

// An import stamps the decision record by a digest over its shards, the way
// it stamps a file by its bytes. A second run of the same import reads
// nothing, counts the record with the sources already in the store, and says
// so; a record that moved is read again.
func TestImportProjectContext_StampsTheDecisionRecord(t *testing.T) {
	a, root, recipe := writePortableProject(t)
	ctx := context.Background()
	recordDir := project.LayoutAt(root).Export().UnitStateDir()
	decided := state.UnitState{Unit: "greeting", Variant: model.Variant("nb"), Scope: "d-1",
		Status: model.TargetStatusEstablished, Decision: state.Decision{ReviewState: "approved", By: "reviewer"},
		ContentHash: state.SourceHash("Hello"), TargetHash: state.TargetHash("Hei")}
	require.NoError(t, state.WriteCommitted(recordDir, []state.UnitState{decided}))

	first, err := a.ImportProjectContext(ctx, recipe, ContextImportRequest{})
	require.NoError(t, err)
	assert.Equal(t, 1, first.Decisions)

	second, err := a.ImportProjectContext(ctx, recipe, ContextImportRequest{})
	require.NoError(t, err)
	assert.Equal(t, 0, second.Decisions, "a record at bytes this checkout has read is skipped")
	assert.False(t, second.Read())
	assert.Positive(t, second.Unchanged, "the record counts among the sources already read")
	var out bytes.Buffer
	require.NoError(t, second.FormatText(&out))
	assert.Contains(t, out.String(), "Nothing to read:", out.String())

	forced, err := a.ImportProjectContext(ctx, recipe, ContextImportRequest{Force: true})
	require.NoError(t, err)
	assert.Equal(t, 1, forced.Decisions, "--force reads the record again")

	another := state.UnitState{Unit: "farewell", Variant: model.Variant("nb"), Scope: "d-1",
		Status: model.TargetStatusEstablished, Decision: state.Decision{ReviewState: "approved", By: "reviewer"},
		ContentHash: state.SourceHash("Goodbye"), TargetHash: state.TargetHash("Ha det")}
	require.NoError(t, state.WriteCommitted(recordDir, []state.UnitState{decided, another}))
	third, err := a.ImportProjectContext(ctx, recipe, ContextImportRequest{})
	require.NoError(t, err)
	assert.Equal(t, 2, third.Decisions, "a record whose shards moved is read again")
}

// A bulk import writes the entries before it builds their search index.
// A reader must find the imported phrase by a single word as soon as it returns.
func TestImportProjectContext_IndexesImportedEntries(t *testing.T) {
	a, root, recipe := writePortableProject(t)
	ctx := t.Context()
	writeMemoryBundle(t, root, "shop", map[string]string{"Add to cart": "Legg i handlekurven"})
	result, err := a.ImportProjectContext(ctx, recipe, ContextImportRequest{})
	require.NoError(t, err)
	require.Equal(t, 1, result.Entries)

	mem, _, release, err := a.OpenMemoryForRead(newProjectCmd(t, recipe))
	require.NoError(t, err)
	defer release()
	hits, _, err := mem.SearchEntries(ctx, memory.SearchParams{Query: "cart", AnyLocale: "en", Limit: 10})
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.Equal(t, "shop:Add to cart", hits[0].ID)
}

// `kapi store import` takes a snapshot that is older than what the ledger has. A
// later rejection stays, a withdrawn approval stays withdrawn, and each of two equal
// texts keeps its own decision, in the other checkout too.
func TestImportDecisionRecord_AnOlderSnapshot(t *testing.T) {
	const scope = "d-1"
	line := func(unit, verdict, at string) state.UnitState {
		u := state.UnitState{Unit: unit, Variant: model.Variant("nb"), Scope: scope, Status: model.TargetStatusEstablished,
			Decision: state.Decision{ReviewState: verdict, By: "ada", At: at}, Updated: at,
			ContentHash: state.SourceHash("Open"), TargetHash: state.TargetHash("Åpen")}
		if verdict == ReviewDecisionRejected {
			u.Status = model.TargetStatusDraft
		}
		return u
	}
	const early, later, last = "2026-03-01T10:00:00Z", "2026-03-02T10:00:00Z", "2026-03-03T10:00:00Z"
	first, second := line("p", ReviewDecisionApproved, early), line("p#2", ReviewDecisionRejected, later)
	verdicts := func(st *state.WorkStore, units ...string) []string {
		var out []string
		for _, unit := range units {
			u, _ := st.Get(t.Context(), state.Key{Scope: scope, Unit: unit, Variant: model.Variant("nb")})
			out = append(out, u.Decision.ReviewState)
		}
		return out
	}
	open := func(t *testing.T) (here, there *state.WorkStore, snapshot func(left int, lines ...state.UnitState)) {
		dir := t.TempDir()
		var err error
		here, err = state.OpenWork(t.Context(), filepath.Join(dir, "work.db"), filepath.Join(dir, "here"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = here.Close() })
		there, err = state.OpenWork(t.Context(), filepath.Join(dir, "work.db"), filepath.Join(dir, "there"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = there.Close() })
		return here, there, func(left int, lines ...state.UnitState) {
			t.Helper()
			other := t.TempDir()
			require.NoError(t, state.WriteCommitted(other, lines))
			took, out, err := importDecisionRecord(t.Context(), here, other)
			require.NoError(t, err)
			assert.Equal(t, []int{len(lines) - left, left}, []int{took, out}, "taken, and left out")
		}
	}

	t.Run("a later rejection stays", func(t *testing.T) {
		here, there, snapshot := open(t)
		require.NoError(t, here.Put(t.Context(), first))
		require.NoError(t, there.Put(t.Context(), first))
		snapshot(0, line("p", ReviewDecisionRejected, last))
		assert.Equal(t, []string{ReviewDecisionRejected}, verdicts(here, "p"))
		snapshot(1, first)
		assert.Equal(t, []string{ReviewDecisionRejected}, verdicts(here, "p"))
		assert.Equal(t, []string{ReviewDecisionRejected}, verdicts(there, "p"))
	})
	t.Run("a withdrawn approval stays withdrawn", func(t *testing.T) {
		here, there, snapshot := open(t)
		require.NoError(t, there.Put(t.Context(), first))
		require.NoError(t, here.Put(t.Context(), first))
		require.NoError(t, here.Delete(t.Context(), first.Key()))
		snapshot(1, first)
		assert.Equal(t, []string{""}, verdicts(here, "p"))
		assert.Equal(t, []string{""}, verdicts(there, "p"))
	})
	t.Run("equal texts keep their own", func(t *testing.T) {
		here, there, snapshot := open(t)
		require.NoError(t, there.PutAll(t.Context(), []state.UnitState{first, second}))
		// The snapshot is from a document with a paragraph above both.
		moved := []state.UnitState{first, second}
		moved[0].Unit, moved[1].Unit = "p#2", "p#3"
		snapshot(0, moved...)
		want := []string{ReviewDecisionApproved, ReviewDecisionRejected}
		assert.Equal(t, want, verdicts(here, "p#2", "p#3"))
		assert.Equal(t, want, verdicts(there, "p", "p#2"))
	})
}
