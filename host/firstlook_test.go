package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
)

// firstLookDocs writes files that write one word in two forms and address the
// reader as you, and returns what the folder holds.
func firstLookDocs(t *testing.T, root string) []string {
	t.Helper()
	files := map[string]string{
		"README.md":     "# Docs\n\nYou read the email you get.\n",
		"docs/guide.md": "# Start\n\nInvite your team by e-mail address.\n\nEach person you invite gets an email.\n\nYou answer the email.\n",
		"docs/faq.md":   "# Questions\n\nYou change your email in the settings.\n\nYou get an e-mail with a link.\n",
	}
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	}
	return pathsUnder(t, root)
}

// pathsUnder lists the paths under root.
func pathsUnder(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	require.NoError(t, filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		if err == nil && path != root {
			out = append(out, relSlash(root, path))
		}
		return err
	}))
	return out
}

// firstLookRecipe is the recipe kapi init writes for the folder at root.
func firstLookRecipe(t *testing.T, a *App, root, id string) []byte {
	t.Helper()
	a.InitRegistries()
	proposals, err := ProposeCollections(t.Context(), root, ProposeOptions{Formats: a.FormatReg, SourceLocale: "en"})
	require.NoError(t, err)
	return ScaffoldRecipe("acme-docs", id, "en", nil, proposals)
}

func newLookApp(t *testing.T) *App {
	t.Helper()
	a := &App{}
	a.SetWorkspaceRoot(filepath.Join(t.TempDir(), "workspace"))
	t.Cleanup(a.closeProjectStores)
	return a
}

// A folder opened without a kapi.yaml answers as `kapi explain` answers for the
// same files with one, writes nothing into the folder, and keeps what was found
// once the recipe is there.
func TestFirstLookOverAFolderWithoutARecipe(t *testing.T) {
	devenvtest.DataRoot(t)
	ctx := t.Context()

	with := newLookApp(t)
	initialised := t.TempDir()
	firstLookDocs(t, initialised)
	recipe := filepath.Join(initialised, project.RecipeFileName)
	require.NoError(t, os.WriteFile(recipe, firstLookRecipe(t, with, initialised, project.NewID()), 0o644))
	want, err := with.LookProject(lookCommand(ctx, recipe))
	require.NoError(t, err)
	require.NotEmpty(t, want.Suggestions)
	require.Positive(t, want.Findings)

	a := newLookApp(t)
	root := t.TempDir()
	before := firstLookDocs(t, root)
	id := project.NewID()
	key := workspace.ProjectKey(id)
	draft := firstLookRecipe(t, a, root, id)
	recipe = filepath.Join(root, project.RecipeFileName)
	require.NoError(t, a.BindDraftProject(root, key, filepath.Join(t.TempDir(), "draft"), draft))

	// Before the look: nothing found, and no error either way of naming it.
	assert.True(t, a.FirstLookDue(ctx, recipe))
	for _, req := range []ContextDigestRequest{{Key: key}, {Project: recipe}} {
		digest, err := a.ContextDigest(ctx, req)
		require.NoError(t, err)
		assert.Zero(t, digest.Numbers.Suggested)
		assert.Equal(t, "acme-docs", digest.ProjectName)
	}

	require.NoError(t, a.FirstLook(ctx, recipe))
	assert.False(t, a.FirstLookDue(ctx, recipe))
	got, err := a.LookProject(lookCommand(ctx, recipe))
	require.NoError(t, err)
	assert.Equal(t, want.Suggests, got.Suggests)
	assert.Equal(t, want.Findings, got.Findings)
	assert.Equal(t, want.Failing, got.Failing)
	assert.Equal(t, want.Steps, got.Steps)

	log, err := a.ContextOperations(ctx, ContextLogRequest{Project: string(key), Subjects: true})
	require.NoError(t, err)
	assert.Len(t, log.Operations, want.Suggests, "the look files each finding once")
	assert.Equal(t, before, pathsUnder(t, root), "a look writes nothing into the folder")

	ws, err := a.Workspace(ctx)
	require.NoError(t, err)
	regs, err := ws.Projects(ctx)
	require.NoError(t, err)
	assert.Empty(t, regs, "a draft registers nothing")
	all, err := a.ContextOperations(ctx, ContextLogRequest{AllProjects: true})
	require.NoError(t, err)
	assert.Empty(t, all.Operations, "a read of every project leaves out one the workspace does not register")

	// The recipe is written: the project is registered under the id the draft
	// carried, with what was found before.
	require.NoError(t, os.WriteFile(recipe, draft, 0o644))
	require.NoError(t, a.UnbindDraftProject(root))
	assert.False(t, a.FirstLookDue(ctx, recipe), "the look runs once")
	after, err := a.LookProject(lookCommand(ctx, recipe))
	require.NoError(t, err)
	assert.Equal(t, want.Suggests, after.Suggests)
	assert.Equal(t, want.Findings, after.Findings)
	log, err = a.ContextOperations(ctx, ContextLogRequest{Project: string(key), Subjects: true})
	require.NoError(t, err)
	assert.Len(t, log.Operations, want.Suggests)
}

// Without a draft bound and with no file there, a recipe path is still an
// error.
func TestAMissingRecipeIsStillAnError(t *testing.T) {
	a := newLookApp(t)
	missing := filepath.Join(t.TempDir(), project.RecipeFileName)
	_, err := a.ContextDigest(t.Context(), ContextDigestRequest{Project: missing})
	require.ErrorContains(t, err, "does not exist")
	_, err = a.ContextDigest(t.Context(), ContextDigestRequest{Key: "prj_aaaaaaaaaaaaaaaaaaaaaaaaaa"})
	require.ErrorContains(t, err, "has no project")
}

// A look cancelled while it reads files nothing, and runs whole the next time.
func TestACancelledFirstLookStaysDue(t *testing.T) {
	devenvtest.DataRoot(t)
	a := newLookApp(t)
	root := t.TempDir()
	firstLookDocs(t, root)
	recipe := filepath.Join(root, project.RecipeFileName)
	require.NoError(t, os.WriteFile(recipe, firstLookRecipe(t, a, root, project.NewID()), 0o644))
	s, err := a.contextOps(t.Context(), recipe)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = s.suggestFromFiles(ctx, false)
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, a.FirstLookDue(t.Context(), recipe))
	log, err := a.ContextOperations(t.Context(), ContextLogRequest{Project: recipe})
	require.NoError(t, err)
	assert.Empty(t, log.Operations)

	require.NoError(t, a.FirstLook(t.Context(), recipe))
	assert.False(t, a.FirstLookDue(t.Context(), recipe))
}

// What the project shows was done before comes from its log and its stamps.
func TestProjectStepsTaken(t *testing.T) {
	devenvtest.DataRoot(t)
	ctx := t.Context()
	a := newLookApp(t)
	a.ActAs(optypes.Actor{Kind: optypes.ActorPerson})
	root := t.TempDir()
	firstLookDocs(t, root)
	recipe := filepath.Join(root, project.RecipeFileName)
	require.NoError(t, os.WriteFile(recipe, firstLookRecipe(t, a, root, project.NewID()), 0o644))
	require.NoError(t, a.FirstLook(ctx, recipe))

	taken, err := a.ProjectStepsTaken(ctx, recipe)
	require.NoError(t, err)
	assert.Equal(t, StepsTaken{}, taken, "suggestions nobody has answered are no step taken")

	require.NoError(t, a.NoteProjectChecked(ctx, recipe, check.VerdictDidNotRun))
	taken, err = a.ProjectStepsTaken(ctx, recipe)
	require.NoError(t, err)
	assert.False(t, taken.Checked, "a check that did not run is not a check")

	require.NoError(t, a.NoteProjectChecked(ctx, recipe, check.VerdictPassed))
	log, err := a.ContextOperations(ctx, ContextLogRequest{Project: recipe, Kinds: []contextop.Kind{contextop.KindObserve}})
	require.NoError(t, err)
	require.NotEmpty(t, log.Operations)
	_, err = a.DropContextOperation(ctx, ContextDropRequest{Actor: optypes.Actor{Kind: optypes.ActorPerson}, Project: recipe, ID: log.Operations[0].ID})
	require.NoError(t, err)

	taken, err = a.ProjectStepsTaken(ctx, recipe)
	require.NoError(t, err)
	assert.True(t, taken.Checked)
	assert.True(t, taken.Decided)
	assert.False(t, taken.RulesChanged.IsZero())
}
