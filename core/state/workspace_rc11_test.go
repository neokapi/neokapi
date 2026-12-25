package state_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/storage"
)

// A workspace that kapi 1.5.0-rc11 decided in reads the same here, with every
// verdict and person, until a text moves. Then each decision stays with its text.
func TestAWorkspaceOfRC11(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	db, err := storage.OpenWith(filepath.Join(root, "harbor.db"), storage.ProjectOptions())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	dump, err := os.ReadFile("testdata/workspace-1.5.0-rc11.sql")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(dump))
	require.NoError(t, err)

	committed := filepath.Join(root, "harbor", ".kapi", "state")
	other, err := storage.OpenWith(filepath.Join(root, "other.db"), storage.ProjectOptions())
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close() })
	here, err := state.OpenWorkFromDB(ctx, other, committed)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE unit_view SET checkout = ?`, here.Checkout())
	require.NoError(t, err)

	const scope = "d-fecccc97532467ad"
	was := map[string][]string{
		"p": {"approved", "ada"}, "p#2": {"rejected", "bo", "meaning"},
		"p#3": {"approved", ""}, "p#4": {"rejected", "", "grammar"},
	}
	reads := func(w *state.WorkStore) map[string][]string {
		held, err := w.Priors(ctx, scope)
		require.NoError(t, err)
		out := map[string][]string{}
		for _, u := range held {
			got, ok := w.Get(ctx, u.Key())
			require.True(t, ok)
			assert.Equal(t, u, got)
			out[u.Unit] = append([]string{u.Decision.ReviewState, u.Decision.By}, u.Decision.Reasons...)
		}
		return out
	}
	w, err := state.OpenWorkFromDB(ctx, db, committed)
	require.NoError(t, err)
	assert.Equal(t, was, reads(w))
	lost, err := w.DropLost(ctx)
	require.NoError(t, err)
	assert.Empty(t, lost)
	w, err = state.OpenWorkFromDB(ctx, db, committed)
	require.NoError(t, err)
	assert.Equal(t, was, reads(w), "opened again")

	doc := document(
		texts("Wear a vest.", "Bruk vest."), texts("Open", "Åpen"), texts("Open", "Åpen"),
		texts("Moor the boat.", "Fortøy båten."), texts("Unload the crates.", "Loss kassene."), texts("Sign the list.", "Signer listen."))
	doc.Units = []string{"p", "p#2", "p#3", "p#4", "p#5", "p#6"}
	held, err := w.Priors(ctx, scope)
	require.NoError(t, err)
	left, err := w.Refile(ctx, scope, model.Variant("nb"), state.Follow(held, doc))
	require.NoError(t, err)
	assert.Empty(t, left)
	assert.Equal(t, map[string][]string{"p#2": was["p"], "p#3": was["p#2"], "p#4": was["p#3"], "p#5": was["p#4"]}, reads(w))
}
