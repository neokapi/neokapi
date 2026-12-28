package store_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store"
)

// addItem stores an item on the project's main stream.
func (be convergeBackend) addItem(t *testing.T, project, name string) {
	t.Helper()
	_, err := be.db.ExecContext(t.Context(),
		`INSERT INTO items (id, project_id, stream, name) VALUES ($1, $2, 'main', $3)`, project+"/"+name, project, name)
	require.NoError(t, err)
}

func (be convergeBackend) setPolicy(t *testing.T, project, policy string) {
	t.Helper()
	_, err := be.db.ExecContext(t.Context(), `UPDATE projects SET converge_policy = $2 WHERE id = $1`, project, policy)
	require.NoError(t, err)
}

// The files of a first import wait. Marks of the whole stream, of a language or
// for a check start nothing for them. A changed source of one file releases that
// file, and a person's start releases the rest with one run.
func TestConvergenceWork_FirstImport(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := t.Context()
			be.newProject(t, "proj")
			rs := store.NewConvergenceRunStore(be.db)
			waiting := func() map[string]bool {
				t.Helper()
				w, err := rs.FirstImportItems(ctx, "proj", "main")
				require.NoError(t, err)
				return w
			}
			files := func() []store.FirstImport {
				t.Helper()
				f, err := rs.FirstImports(ctx, []string{"proj", "other"})
				require.NoError(t, err)
				return f
			}
			hasWork := func() bool {
				t.Helper()
				unread, err := unreadStreams(ctx, rs, "proj")
				require.NoError(t, err)
				return len(unread) > 0
			}

			// old.json is in the project already, with work held on credits and
			// a draft that failed. The import changes it, brings a.json and
			// b.json, and stops before it stores gone.json.
			be.addItem(t, "proj", "old.json")
			be.addItem(t, "proj", "same.json")
			require.NoError(t, rs.HoldWork(ctx, "proj", "main", "fr", []string{"old.json"}, "needs_credits"))
			read := []string{"a.json", "b.json", "old.json", "same.json", "gone.json", "a.json"}
			require.NoError(t, rs.HoldNewItems(ctx, "proj", "main", "site", read))
			assert.Equal(t, map[string]bool{"a.json": true, "b.json": true, "gone.json": true}, waiting(),
				"a file the project has already is not kept back before it changed")
			assert.Empty(t, files(), "a file that is not stored yet is not counted")
			be.addItem(t, "proj", "a.json")
			be.addItem(t, "proj", "b.json")
			require.NoError(t, rs.HoldImported(ctx, "proj", "main", "site", []string{"a.json", "b.json", "old.json"}))
			all := map[string]bool{"a.json": true, "b.json": true, "old.json": true}
			assert.Equal(t, all, waiting(), "a file that was not stored waits no more")
			assert.Equal(t, []store.FirstImport{{ProjectID: "proj", Stream: "main", ConnectorID: "site", Files: 3}}, files())
			held, err := rs.HeldWork(ctx, "proj", "main")
			require.NoError(t, err)
			assert.NotContains(t, held, "needs_credits", "the changed source starts its languages again")
			assert.False(t, hasWork())

			// Nothing that is about more than the source of one file starts them.
			for _, m := range []store.WorkMark{
				{Kind: store.WorkDraft, Source: true},
				{Kind: store.WorkCheck, Decisions: "d1"},
				{Locale: "de", Kind: store.WorkDraft},
				{Item: "a.json", Kind: store.WorkCheck, Decisions: "d2"},
			} {
				require.NoError(t, rs.MarkWork(ctx, "proj", "main", []store.WorkMark{m}))
				assert.Equal(t, all, waiting(), "%+v", m)
			}
			clearRead(t, rs, "proj", "main")
			assert.Equal(t, all, waiting(), "a run that ends leaves them")

			// The project starts no run by itself: a sync leaves the changed
			// file with the rest, and the stream holds nothing back.
			be.setPolicy(t, "proj", platstore.ConvergePolicyManual)
			require.NoError(t, rs.MarkWork(ctx, "proj", "main", []store.WorkMark{{Item: "a.json", Kind: store.WorkDraft, Source: true}}))
			assert.Equal(t, all, waiting())
			st, err := rs.StreamStateOf(ctx, "proj", "main", time.Now())
			require.NoError(t, err)
			assert.Zero(t, st.HeldCount())
			assert.Equal(t, 3, st.NeedsWork)
			reason, err := rs.StreamHoldReason(ctx, "proj", "main")
			require.NoError(t, err)
			assert.Empty(t, reason)

			// It starts runs on a push: the changed file goes, the rest wait.
			be.setPolicy(t, "proj", platstore.ConvergePolicyOnPush)
			require.NoError(t, rs.MarkWork(ctx, "proj", "main", []store.WorkMark{{Item: "a.json", Kind: store.WorkDraft, Source: true}}))
			assert.Equal(t, map[string]bool{"b.json": true, "old.json": true}, waiting())
			rows := readWork(t, rs, "proj", "main")
			require.Len(t, rows, 1)
			assert.Equal(t, "a.json", rows[0].Item)
			clearRead(t, rs, "proj", "main")
			st, err = rs.StreamStateOf(ctx, "proj", "main", time.Now())
			require.NoError(t, err)
			assert.Equal(t, map[string]int{store.FirstImportHold: 2}, st.Held)

			// A person starts them, and a second start finds none.
			run := &store.ConvergenceRun{ProjectID: "proj", Trigger: "manual"}
			n, opened, err := rs.ReleaseHeldAndOpenRun(ctx, run, store.FirstImportHold)
			require.NoError(t, err)
			assert.True(t, opened)
			assert.Equal(t, 2, n)
			assert.Empty(t, waiting())
			assert.Empty(t, files())
			assert.True(t, hasWork())
			again := &store.ConvergenceRun{ProjectID: "proj", Trigger: "manual"}
			n, opened, err = rs.ReleaseHeldAndOpenRun(ctx, again, store.FirstImportHold)
			require.NoError(t, err)
			assert.False(t, opened)
			assert.Zero(t, n)
		})
	}
}
