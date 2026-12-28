package backend

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newProjectWithMatches opens a project whose content memory has the French of
// the given texts, out of the project's three: Hello, Goodbye and Buy now.
func newProjectWithMatches(t *testing.T, app *App, materialize string, french map[string]string) (*TabInfo, string) {
	t.Helper()
	tab, root := newCoverageProject(t, app)
	op := app.getOpenProject(tab.ID)
	op.Project.Collections[0].TargetLanguages = op.Project.Defaults.TargetLanguages
	op.Project.Defaults.TargetLanguages = nil
	op.Project.Defaults.Materialize = materialize
	require.NoError(t, app.SaveProject(tab.ID))
	db, err := app.projectStore(op)
	require.NoError(t, err)
	for en, fr := range french {
		require.NoError(t, db.Memory().Add(t.Context(), memory.Entry{
			ID:          en,
			HintSrcLang: "en-US",
			Variants: map[model.LocaleID][]model.Run{
				"en-US": {{Text: &model.TextRun{Text: en}}},
				"fr-FR": {{Text: &model.TextRun{Text: fr}}},
			},
		}))
	}
	return tab, root
}

// TestSyncProjectStore_WritesNoFileUnderManual: with the default policy a
// person delivers the translated files, so opening the project writes none. The
// match stays in the plan for a run.
func TestSyncProjectStore_WritesNoFileUnderManual(t *testing.T) {
	for _, materialize := range []string{"", project.MaterializeManual} {
		t.Run("materialize="+materialize, func(t *testing.T) {
			app := newTestApp(t)
			tab, root := newProjectWithMatches(t, app, materialize, map[string]string{"Goodbye": "Au revoir"})
			existing := filepath.Join(root, "locales", "de-DE.json")
			require.NoError(t, os.WriteFile(existing, []byte(`{"greeting": "Hallo"}`), 0o644))
			var events []string
			InjectEventSink(app, func(name string, _ any) { events = append(events, name) })

			res, err := app.SyncProjectStore(tab.ID)
			require.NoError(t, err)
			assert.Zero(t, res.Recycled)
			assert.NotContains(t, events, "project:recycled")

			_, err = os.Stat(filepath.Join(root, "locales", "fr-FR.json"))
			assert.True(t, os.IsNotExist(err), "no target file is written")
			de, err := os.ReadFile(existing)
			require.NoError(t, err)
			assert.Equal(t, `{"greeting": "Hallo"}`, string(de), "and an existing one stays as it is")

			plan, err := app.GetConvergePlan(tab.ID)
			require.NoError(t, err)
			assert.Nil(t, plan.Recycled)
			assert.Equal(t, 1, plan.Plan.Totals.MemoryExact, "the match is left for a run")
		})
	}
}

// TestSyncProjectStore_RecyclesExactMatches: under `materialize: on-converge`
// the first sync fills the targets that the content memory has and nothing
// else, and the plan reports what it filled. A language gets its file when no
// text is missing in it.
func TestSyncProjectStore_RecyclesExactMatches(t *testing.T) {
	for _, tc := range []struct {
		name   string
		french map[string]string
		file   bool
	}{
		{"one of three texts", map[string]string{"Goodbye": "Au revoir"}, false},
		{"every text", map[string]string{"Hello": "Bonjour", "Goodbye": "Au revoir", "Buy now": "Acheter"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newTestApp(t)
			tab, root := newProjectWithMatches(t, app, project.MaterializeOnConverge, tc.french)
			var events []string
			InjectEventSink(app, func(name string, _ any) { events = append(events, name) })

			res, err := app.SyncProjectStore(tab.ID)
			require.NoError(t, err)
			assert.Equal(t, len(tc.french), res.Recycled)
			assert.Contains(t, events, "project:recycled")

			fr, err := os.ReadFile(filepath.Join(root, "locales", "fr-FR.json"))
			if tc.file {
				require.NoError(t, err)
				assert.JSONEq(t, `{"greeting":"Bonjour","farewell":"Au revoir","cta":"Acheter"}`, string(fr))
			} else {
				assert.True(t, os.IsNotExist(err), "a language with a text missing gets no file")
			}
			_, err = os.Stat(filepath.Join(root, "locales", "de-DE.json"))
			assert.True(t, os.IsNotExist(err), "the content memory has no German")

			plan, err := app.GetConvergePlan(tab.ID)
			require.NoError(t, err)
			require.NotNil(t, plan.Recycled)
			assert.Equal(t, len(tc.french), plan.Recycled.Blocks)
			assert.Zero(t, plan.Plan.Totals.MemoryExact, "nothing exact is left for a run")

			again, err := app.SyncProjectStore(tab.ID)
			require.NoError(t, err)
			assert.Zero(t, again.Recycled, "a current cache is not recycled again")
		})
	}
}

// TestSyncProjectStore_RecyclesNothingWithoutAMatch keeps the sync's events
// to the extraction alone when the content memory answers nothing.
func TestSyncProjectStore_RecyclesNothingWithoutAMatch(t *testing.T) {
	app := newTestApp(t)
	tab, root := newCoverageProject(t, app)
	res, err := app.SyncProjectStore(tab.ID)
	require.NoError(t, err)
	assert.Zero(t, res.Recycled)
	_, err = os.Stat(filepath.Join(root, "locales", "fr-FR.json"))
	assert.True(t, os.IsNotExist(err), "no target file is written")
	plan, err := app.GetConvergePlan(tab.ID)
	require.NoError(t, err)
	assert.Nil(t, plan.Recycled)
}
