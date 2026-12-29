package backend

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/screens/screentypes"
)

// twoSpellings writes a folder with no recipe whose files write one word in two
// forms, and returns it.
func twoSpellings(t *testing.T, name string) string {
	t.Helper()
	dir := contentFolder(t, name)
	for rel, body := range map[string]string{
		"docs/guide.md": "# Start\n\nInvite your team by e-mail address.\n\nEach person you invite gets an email.\n",
		"docs/faq.md":   "# Questions\n\nYou change your email in the settings.\n\nYou get an e-mail with a link.\n\nYou answer the email.\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, filepath.FromSlash(rel)), []byte(body), 0o644))
	}
	return dir
}

// filesUnder lists the paths under dir.
func filesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	require.NoError(t, filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		out = append(out, path)
		return err
	}))
	return out
}

// explained is what `kapi explain` reports for a copy of the files with a
// kapi.yaml, in a workspace of its own.
func explained(t *testing.T, dir string) *host.LookProject {
	t.Helper()
	app := newWorkspaceApp(t)
	recipe := filepath.Join(dir, project.RecipeFileName)
	e := &host.App{}
	e.InitRegistries()
	proposals, err := host.ProposeCollections(t.Context(), dir, host.ProposeOptions{Formats: e.FormatReg, SourceLocale: "en"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(recipe, host.ScaffoldRecipe("handbook", project.NewID(), "en", nil, proposals), 0o644))
	cmd := host.NewEnvCommand(t.Context(), "explain")
	cmd.Flags().String("project", recipe, "")
	out, err := app.hostEngine().LookProject(cmd)
	require.NoError(t, err)
	return out
}

// stepsOf reads the first steps of a tab, by id.
func stepsOf(t *testing.T, app *App, tabID string) map[string]screentypes.OverviewStepDTO {
	t.Helper()
	got, err := app.OverviewSummary(tabID)
	require.NoError(t, err)
	out := map[string]screentypes.OverviewStepDTO{}
	for _, s := range got.Steps {
		out[s.ID] = s
	}
	return out
}

// Opening a folder with no kapi.yaml shows what `kapi explain` shows for the
// same files, ticks no step, answers every read of Home and Context without an
// error, and writes nothing into the folder. Connecting an assistant writes the
// recipe and keeps what was found.
func TestOpeningAFolderShowsWhatKapiExplainShows(t *testing.T) {
	want := explained(t, twoSpellings(t, "Handbook"))
	require.NotEmpty(t, want.Suggestions)
	require.Positive(t, want.Findings)

	app := newWorkspaceApp(t)
	dir := twoSpellings(t, "Handbook")
	before := filesUnder(t, dir)
	tab, err := app.OpenProject(dir)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	op := app.getOpenProject(tab.ID)

	res, err := app.RunFirstChecks(tab.ID, ProjectFilter{})
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.False(t, op.looking(), "the run follows the look")

	summary, err := app.OverviewSummary(tab.ID)
	require.NoError(t, err)
	assert.False(t, summary.Looking)
	assert.Equal(t, want.Suggests, summary.Awaiting)
	require.NotNil(t, summary.Findings)
	assert.Equal(t, want.Findings, *summary.Findings)
	for id, step := range stepsOf(t, app, tab.ID) {
		assert.False(t, step.Done, "nobody has done %s", id)
	}

	decide, err := app.RulesDecideView(tab.ID)
	require.NoError(t, err)
	assert.Len(t, decide.Decisions, want.Suggests)
	feed, err := app.ContextFeed(string(op.workspaceKey), 0)
	require.NoError(t, err)
	require.Len(t, feed.Groups, 1)
	assert.True(t, feed.Groups[0].Quiet, "the look has ended")
	everywhere, err := app.ContextFeed("", 0)
	require.NoError(t, err)
	assert.Empty(t, everywhere.Groups, "the workspace holds no project yet")
	_, err = app.ProjectContextDigest(tab.ID, "")
	require.NoError(t, err)
	_, err = app.ProjectContextAtlas(tab.ID)
	require.NoError(t, err)
	_, err = app.KeptRules(tab.ID)
	require.NoError(t, err)
	_, err = app.AssistantsView(tab.ID)
	require.NoError(t, err)

	assert.Equal(t, before, filesUnder(t, dir), "opening a folder writes nothing into it")
	assert.Empty(t, registeredDirs(t, app))

	_, err = app.ConnectAssistant(tab.ID, "cursor")
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(dir, project.RecipeFileName))
	assert.Len(t, registeredDirs(t, app), 1)
	summary, err = app.OverviewSummary(tab.ID)
	require.NoError(t, err)
	assert.Equal(t, want.Suggests, summary.Awaiting, "what was found before stays")
	steps := stepsOf(t, app, tab.ID)
	assert.True(t, steps[screentypes.StepConnect].Done)
	assert.False(t, steps[screentypes.StepDecide].Done)
}

// A step is done after a person did it, and stays done when the project opens
// again.
func TestFirstStepsAreDoneByThePerson(t *testing.T) {
	app := newWorkspaceApp(t)
	dir := twoSpellings(t, "Handbook")
	tab, err := app.OpenProject(dir)
	require.NoError(t, err)

	_, err = app.RunFirstChecks(tab.ID, ProjectFilter{})
	require.NoError(t, err)
	assert.False(t, stepsOf(t, app, tab.ID)[screentypes.StepCheck].Done, "the app ran this one")

	view, err := app.RulesDecideView(tab.ID)
	require.NoError(t, err)
	require.NotEmpty(t, view.Decisions)
	for _, d := range view.Decisions {
		answer := host.RuleAnswerDrop
		if d.Kind == host.RuleDecisionName {
			answer = host.RuleAnswerKeep
		}
		assert.False(t, stepsOf(t, app, tab.ID)[screentypes.StepDecide].Done, "something still waits")
		_, err = app.DecideRule(tab.ID, d.ID, answer, "", "", nil, false)
		require.NoError(t, err)
	}
	steps := stepsOf(t, app, tab.ID)
	assert.True(t, steps[screentypes.StepDecide].Done)
	assert.False(t, steps[screentypes.StepCheck].Done)
	assert.False(t, steps[screentypes.StepFix].Done, "the last run was before the rule was kept")

	res, err := app.RunChecks(tab.ID, ProjectFilter{})
	require.NoError(t, err)
	assert.Equal(t, "failed", res.Verdict)
	steps = stepsOf(t, app, tab.ID)
	assert.True(t, steps[screentypes.StepCheck].Done)
	assert.False(t, steps[screentypes.StepFix].Done)
	assert.Equal(t, 2, steps[screentypes.StepFix].Count)

	for _, rel := range []string{"docs/guide.md", "docs/faq.md"} {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.WriteFile(path, []byte("# Page\n\nYou get an email.\n"), 0o644))
	}
	app.CloseProject(tab.ID)
	tab, err = app.OpenProject(dir)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	steps = stepsOf(t, app, tab.ID)
	assert.True(t, steps[screentypes.StepDecide].Done)
	assert.True(t, steps[screentypes.StepCheck].Done, "the check was made before")
	assert.False(t, steps[screentypes.StepFix].Done, "nothing has read the files since")
	_, err = app.RunFirstChecks(tab.ID, ProjectFilter{})
	require.NoError(t, err)
	assert.True(t, stepsOf(t, app, tab.ID)[screentypes.StepFix].Done)
}

// While the look runs, Home and Review say so, and a run over the project
// waits for it.
func TestWhileTheFirstLookRuns(t *testing.T) {
	app := newWorkspaceApp(t)
	tab, err := app.OpenProject(twoSpellings(t, "Handbook"))
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	op := app.getOpenProject(tab.ID)
	op.awaitFirstLook()

	_, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	op.look.mu.Lock()
	op.look.cancel, op.look.done = cancel, done
	op.look.mu.Unlock()

	summary, err := app.OverviewSummary(tab.ID)
	require.NoError(t, err)
	assert.True(t, summary.Looking)
	assert.Positive(t, summary.Files, "the files show at once")
	view, err := app.RulesDecideView(tab.ID)
	require.NoError(t, err)
	assert.True(t, view.Looking)

	ran := make(chan error, 1)
	go func() {
		_, err := app.RunFirstChecks(tab.ID, ProjectFilter{})
		ran <- err
	}()
	select {
	case err := <-ran:
		t.Fatalf("the run did not wait for the look (error %v)", err)
	case <-time.After(50 * time.Millisecond):
	}
	op.look.mu.Lock()
	op.look.done = nil
	op.look.mu.Unlock()
	close(done)
	require.NoError(t, <-ran)
}

// Closing a project stops its first look. The look files all it found or
// nothing, and one that filed nothing runs when the folder opens again.
func TestClosingAProjectStopsTheFirstLook(t *testing.T) {
	app := newWorkspaceApp(t)
	dir := twoSpellings(t, "Handbook")
	for i := range 400 {
		body := fmt.Sprintf("# Page %d\n\nYou read page %d.\n", i, i)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "docs", fmt.Sprintf("page-%03d.md", i)), []byte(body), 0o644))
	}
	tab, err := app.OpenProject(dir)
	require.NoError(t, err)
	op := app.getOpenProject(tab.ID)
	app.CloseProject(tab.ID)
	assert.False(t, op.looking())

	ctx := t.Context()
	ws, err := app.hostEngine().Workspace(ctx)
	require.NoError(t, err)
	head, err := ws.Head(ctx)
	require.NoError(t, err)

	tab, err = app.OpenProject(dir)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	due := app.getOpenProject(tab.ID).looking()
	assert.Equal(t, due, head == 0, "a look that is due again filed nothing")
	app.getOpenProject(tab.ID).awaitFirstLook()
	summary, err := app.OverviewSummary(tab.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, summary.Awaiting)
}
