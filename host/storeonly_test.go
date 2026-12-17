package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
)

// A file in either checkout affects the project only after an import.
// The gate and retrieval then read the same rules from the shared store.

// twoCheckoutProject builds two checkouts of one project on one workspace, the
// way two git worktrees sit on one machine. The recipe is identical in both,
// which is what makes the workspace key them to one context store.
type twoCheckoutProject struct {
	a           *App
	aRoot       string
	aRecipe     string
	b           *App
	bRoot       string
	bRecipe     string
	workspaceAt string
}

const twoCheckoutRecipe = `version: v1
name: two-checkouts
id: prj_twocheckoutsaaaaaaaaaaaaaaaaaaaa
defaults:
  source_language: en
  target_languages: [nb]
  voice:
    profile: audit-voice
collections:
  - name: docs
    path: "docs/*.md"
    target: "docs/{lang}/*.md"
`

func newTwoCheckoutProject(t *testing.T) *twoCheckoutProject {
	t.Helper()
	workspace := t.TempDir()

	build := func() (*App, string, string) {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, project.StateDirName), 0o755))
		recipe := filepath.Join(root, project.RecipeFileName)
		require.NoError(t, os.WriteFile(recipe, []byte(twoCheckoutRecipe), 0o644))
		app := &App{}
		app.InitRegistries()
		app.SetWorkspaceRoot(workspace)
		t.Cleanup(app.Shutdown)
		return app, root, recipe
	}

	c := &twoCheckoutProject{workspaceAt: workspace}
	c.a, c.aRoot, c.aRecipe = build()
	c.b, c.bRoot, c.bRecipe = build()
	return c
}

// conceptTexts lists the source terms that kapi check enforces.
func conceptTexts(t *testing.T, app *App, recipe string) []string {
	t.Helper()
	cmd := newProjectCmd(t, recipe)
	concepts, err := app.projectConcepts(cmd, project.GovernancePoint{})
	require.NoError(t, err)
	var out []string
	for _, c := range concepts {
		for _, term := range c.Terms {
			if term.Locale == "en" {
				out = append(out, term.Text)
			}
		}
	}
	return out
}

// newProjectCmd is a command bound to one project, with the flags a terms
// resolution reads.
func newProjectCmd(t *testing.T, recipe string) Command {
	t.Helper()
	cmd := NewEnvCommand(context.Background(), "test")
	cmd.Flags().String("project", recipe, "")
	cmd.Flags().String("termstore", "", "")
	return cmd
}

// A bundle on one branch must leave the shared store alone until a person
// imports it (#2917).
func TestTwoCheckouts_ATermsFileEnforcesNothingUntilItIsRead(t *testing.T) {
	c := newTwoCheckoutProject(t)
	writeTermsSource(t, c.aRoot, map[string]string{"widget": "dings"})

	// Opening A's store, which is what any command there does first.
	_, err := c.a.ProjectDB(context.Background(), c.aRoot)
	require.NoError(t, err)

	assert.Empty(t, conceptTexts(t, c.a, c.aRecipe),
		"the checkout holding the bundle enforces nothing from it")
	assert.Empty(t, conceptTexts(t, c.b, c.bRecipe),
		"and the checkout without one enforces nothing either")

	// Reading it in is a decision about the PROJECT, so it is in force in both.
	_, err = c.a.ImportProjectContext(context.Background(), c.aRecipe, ContextImportRequest{})
	require.NoError(t, err)

	assert.Equal(t, []string{"widget"}, conceptTexts(t, c.a, c.aRecipe))
	assert.Equal(t, []string{"widget"}, conceptTexts(t, c.b, c.bRecipe),
		"one store, one answer, whichever checkout asks")
}

// The gate and context search must agree even when the checkout carries
// an unread bundle (#2919).
func TestTwoCheckouts_RetrievalAnswersWhatTheGateEnforces(t *testing.T) {
	c := newTwoCheckoutProject(t)
	ctx := context.Background()

	writeTermsSource(t, c.bRoot, map[string]string{"sidebar": "sidefelt"})
	writeTermsSource(t, c.aRoot, map[string]string{"widget": "dings"})
	_, err := c.a.ImportProjectContext(ctx, c.aRecipe, ContextImportRequest{})
	require.NoError(t, err)

	for _, checkout := range []struct {
		name   string
		app    *App
		recipe string
	}{
		{"the checkout that read the bundle in", c.a, c.aRecipe},
		{"the checkout carrying an unread one", c.b, c.bRecipe},
	} {
		t.Run(checkout.name, func(t *testing.T) {
			gate := conceptTexts(t, checkout.app, checkout.recipe)
			assert.Equal(t, []string{"widget"}, gate, "the gate enforces what the store holds")

			src, release := checkout.app.ContextSearchSourcesFor(newProjectCmd(t, checkout.recipe), "", "")
			defer release()
			require.NotNil(t, src.Terms)
			res, err := SearchContext(ctx, src, ContextSearchRequest{Query: "widget"})
			require.NoError(t, err)
			require.NotEmpty(t, res.Terms, "retrieval answers the same store")
			assert.Equal(t, "widget", res.Terms[0].Term)

			sidebar, err := SearchContext(ctx, src, ContextSearchRequest{Query: "sidebar"})
			require.NoError(t, err)
			assert.Empty(t, sidebar.Terms, "an unread bundle answers nowhere")
		})
	}
}

// Every checkout reads the voice profile the project imported (#2918).
func TestTwoCheckouts_BothSeeTheProfileTheStoreHolds(t *testing.T) {
	c := newTwoCheckoutProject(t)
	ctx := context.Background()

	writeVoiceProfile(t, c.aRoot, "name: Audit Voice\nversion: 1\ntone:\n  formality: neutral\n")
	writeVoiceProfile(t, c.bRoot, "name: Audit Voice\nversion: 1\ntone:\n  formality: casual\n")

	_, err := c.a.ImportProjectContext(ctx, c.aRecipe, ContextImportRequest{})
	require.NoError(t, err)

	for _, checkout := range []struct {
		name   string
		app    *App
		root   string
		recipe string
	}{
		{"the checkout the profile was read from", c.a, c.aRoot, c.aRecipe},
		{"the checkout carrying a different copy", c.b, c.bRoot, c.bRecipe},
	} {
		t.Run(checkout.name, func(t *testing.T) {
			proj, err := project.Load(checkout.recipe)
			require.NoError(t, err)
			store, release, err := checkout.app.ProjectVoiceStore(ctx, checkout.root)
			require.NoError(t, err)
			defer release()

			profile, _, found, err := checkout.app.ResolveVoiceProfile(ctx, proj, checkout.root,
				VoiceResolveOptions{Store: store})
			require.NoError(t, err)
			require.True(t, found, "the binding resolves against the store")
			assert.Equal(t, "neutral", profile.Tone.Formality,
				"the profile the store holds, not the file in this tree")
		})
	}
}

// TestContextFilesUnread_NamesTheFilesAndTheCommand: a project whose recipe
// binds a terms source and whose store is empty gets told what it is carrying
// and what reads it, rather than an answer or a failure.
func TestContextFilesUnread_NamesTheFilesAndTheCommand(t *testing.T) {
	c := newTwoCheckoutProject(t)
	ctx := context.Background()
	writeTermsSource(t, c.aRoot, map[string]string{"widget": "dings"})
	writeVoiceProfile(t, c.aRoot, "name: Audit Voice\nversion: 1\n")

	notice, unread := c.a.ContextFilesUnread(ctx, c.aRecipe)
	require.True(t, unread, "a store that has never held context is unread")
	assert.Equal(t, []string{".kapi/terms.json", ".kapi/voice.yaml"}, notice.Files)
	assert.Equal(t, ContextImportCommand, notice.Command)
	assert.Contains(t, notice.Message(), "kapi store import")

	// The recipe still loads: a binding nobody has read in is a notice, never a
	// broken checkout.
	_, err := project.Load(c.aRecipe)
	require.NoError(t, err)
	assert.Empty(t, conceptTexts(t, c.a, c.aRecipe), "and it answers with nothing")

	_, err = c.a.ImportProjectContext(ctx, c.aRecipe, ContextImportRequest{})
	require.NoError(t, err)
	_, unread = c.a.ContextFilesUnread(ctx, c.aRecipe)
	assert.False(t, unread, "a store that holds context is not unread")
}

// TestContextFilesUnread_IsSilentWithoutFiles: a project carrying no context
// file has nothing to be told about, however empty its store.
func TestContextFilesUnread_IsSilentWithoutFiles(t *testing.T) {
	c := newTwoCheckoutProject(t)
	_, unread := c.b.ContextFilesUnread(context.Background(), c.bRecipe)
	assert.False(t, unread)
}

// writeVoiceProfile writes the project's conventional voice profile.
func writeVoiceProfile(t *testing.T, root, yaml string) {
	t.Helper()
	path := filepath.Join(root, project.RelStatePath(VoiceConventionalName))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(yaml), 0o644))
}

func TestTwoCheckouts_StoreReadsBeforeOpeningTheCheckout(t *testing.T) {
	c := newTwoCheckoutProject(t)
	ctx := t.Context()
	writeTermsSource(t, c.aRoot, map[string]string{"widget": "dings"})
	writeMemoryBundle(t, c.aRoot, "docs", map[string]string{"Open": "Åpne"})
	writeTermsSource(t, c.bRoot, map[string]string{"sidebar": "sidefelt"})
	_, err := c.a.ImportProjectContext(ctx, c.aRecipe, ContextImportRequest{})
	require.NoError(t, err)
	db, err := c.a.ProjectDB(ctx, c.aRoot)
	require.NoError(t, err)

	checkout := c.b.ProjectStorePath(c.bRoot)
	require.NoFileExists(t, checkout)
	_, unread := c.b.ContextFilesUnread(ctx, c.bRecipe)
	assert.False(t, unread, "the workspace already holds context for this project")
	cmd := newProjectCmd(t, c.bRecipe)
	tb, termsPath, releaseTerms, err := c.b.OpenTermsForRead(cmd)
	require.NoError(t, err)
	defer releaseTerms()
	assert.Equal(t, db.ContextPath(), termsPath)
	concepts, err := tb.Concepts(ctx)
	require.NoError(t, err)
	require.Len(t, concepts, 1)
	assert.Equal(t, "term:widget", concepts[0].ID)
	require.ErrorIs(t, tb.DeleteConcept(ctx, concepts[0].ID), projector.ErrReadOnlyView)

	mem, memoryPath, releaseMemory, err := c.b.OpenMemoryForRead(cmd)
	require.NoError(t, err)
	defer releaseMemory()
	assert.Equal(t, db.ContextPath(), memoryPath)
	_, found, err := mem.GetEntry(ctx, "docs:Open")
	require.NoError(t, err)
	assert.True(t, found)
	require.ErrorIs(t, mem.Delete(ctx, "docs:Open"), projector.ErrReadOnlyView)
	assert.NoFileExists(t, checkout)

	ws, err := c.b.Workspace(ctx)
	require.NoError(t, err)
	projects, err := ws.Projects(ctx)
	require.NoError(t, err)
	require.Len(t, projects, 1)
	assert.Equal(t, []string{NormalizeCheckoutPath(c.aRoot)}, projects[0].Checkouts)
}
