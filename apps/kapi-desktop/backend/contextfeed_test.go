package backend

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
)

// The feed is tested against a real workspace, real operations recorded
// through the host API, and a second host handle on the same workspace root
// standing in for the agent's process. Nothing here is mocked: the point of
// the surface is that two processes meet in one store, and a test that faked
// one of them would assert nothing about that.

// scaffoldCoordinateProject writes a recipe with a point of its own, so a rule
// proposed against it carries coordinates worth widening past.
func scaffoldCoordinateProject(t *testing.T, dir, id, name string) string {
	t.Helper()
	require.NoError(t, project.Save(filepath.Join(dir, project.RecipeFileName), &project.KapiProject{
		Version: project.CurrentVersion,
		ID:      id,
		Name:    name,
		Defaults: project.Defaults{
			SourceLanguage: "en-US",
			Coordinates:    map[string]string{"brand": "kapimart", "product": "store"},
		},
	}))
	return filepath.Join(dir, project.RecipeFileName)
}

// agentProcess is a second host.App on the same workspace root: the process an
// agent records from while the desktop is open.
func agentProcess(t *testing.T, app *App) *host.App {
	t.Helper()
	other := &host.App{}
	other.InitRegistries()
	other.SetWorkspaceRoot(workspaceRootOf(t, app))
	return other
}

// openFeedProject scaffolds a project, opens it in the app (which registers
// it) and returns the recipe path and the project's workspace key.
func openFeedProject(t *testing.T, app *App, name string) (recipe, key string) {
	t.Helper()
	dir := t.TempDir()
	id := project.NewID()
	recipe = scaffoldCoordinateProject(t, dir, id, name)
	tab, err := app.OpenProject(recipe)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	return recipe, id
}

// agentSuggest records a term rule the way an agent's MCP server does: an
// agent actor, a session id, and the evidence the rule came from.
func agentSuggest(t *testing.T, engine *host.App, recipe, session, term, replacement, path, quote string) host.ContextOperation {
	t.Helper()
	op, err := engine.RecordContextObservation(context.Background(), host.ContextObserveRequest{
		Actor:   optypes.Actor{Kind: optypes.ActorAgent, Name: "claude@studio", Session: session},
		Project: recipe,
		Term:    replacement, InsteadOf: []string{term},
		Evidence: []optypes.Evidence{{
			Path: path, Unit: "unit-1", Quote: quote,
		}},
	})
	require.NoError(t, err)
	return op
}

// TestFeedCarriesWhatAnotherProcessRecorded: an agent proposes in its own
// process, and the desktop's feed shows the proposal with its evidence, its
// actor and the session it belongs to.
func TestFeedCarriesWhatAnotherProcessRecorded(t *testing.T) {
	app := newWorkspaceApp(t)
	recipe, key := openFeedProject(t, app, "KapiMart")
	engine := agentProcess(t, app)

	agentSuggest(t, engine, recipe, "sess-1", "sign in", "log in", "docs/pricing.md", "Please sign in to continue.")

	feed, err := app.ContextFeed("", 0)
	require.NoError(t, err)
	require.Len(t, feed.Groups, 1)

	group := feed.Groups[0]
	assert.Equal(t, "session:sess-1", group.ID)
	assert.Equal(t, "sess-1", group.Session)
	assert.Equal(t, "agent", group.Actor.Kind)
	assert.Equal(t, "claude", group.Actor.Name, "an actor named <client>@<host> shows the client")
	assert.Equal(t, "studio", group.Actor.Host, "and the machine it ran on")
	assert.Equal(t, "KapiMart", group.ProjectName)
	assert.Equal(t, 1, group.Recorded)
	assert.Equal(t, 1, group.Awaiting)

	require.Len(t, group.Entries, 1)
	entry := group.Entries[0]
	assert.Equal(t, "observe", entry.Kind)
	assert.Equal(t, "suggested", entry.Status)
	assert.True(t, entry.Decidable)
	assert.Equal(t, "sign in", entry.Subject.Term)
	assert.Equal(t, "log in", entry.Subject.Replacement)
	require.Len(t, entry.Evidence, 1)
	assert.Equal(t, "docs/pricing.md", entry.Evidence[0].Path)
	assert.Equal(t, "unit-1", entry.Evidence[0].Unit)
	assert.Equal(t, "Please sign in to continue.", entry.Evidence[0].Quote)
	assert.NotEmpty(t, entry.Recipe, "a checkout is here, so the entry can be decided on")

	assert.Equal(t, key, group.ProjectKey)
}

// TestKeepingWithAnEditIsWhatTheAgentReadsNext: the person changes the
// replacement before accepting, and the agent's own process sees the edited
// rule established on its next read.
func TestKeepingWithAnEditIsWhatTheAgentReadsNext(t *testing.T) {
	app := newWorkspaceApp(t)
	recipe, key := openFeedProject(t, app, "KapiMart")
	engine := agentProcess(t, app)

	proposal := agentSuggest(t, engine, recipe, "sess-1", "sign in", "log in", "docs/pricing.md", "Please sign in.")

	_, err := app.KeepContextSuggestion(ContextDecisionRequest{
		Project:     key,
		ID:          proposal.ID,
		Replacement: "sign in",
		Advisory:    new(true),
		Note:        "the store says sign in",
	})
	require.NoError(t, err)

	read, err := engine.ContextOperations(context.Background(), host.ContextLogRequest{
		Project: recipe, Subjects: true,
	})
	require.NoError(t, err)
	require.Len(t, read.Operations, 1)
	assert.Equal(t, optypes.StatusEstablished, read.Operations[0].Status)
	rule, ok := read.Operations[0].Rule()
	require.True(t, ok)
	assert.Equal(t, "sign in", rule.Replacement, "the person's edit is the rule in force")
	assert.True(t, rule.Advisory)

	feed, err := app.ContextFeed(key, 0)
	require.NoError(t, err)
	assert.Zero(t, awaitingIn(feed), "a decided candidate awaits nobody")
	confirmed := findFeedEntry(t, feed, proposal.ID)
	assert.Equal(t, "established", confirmed.Status)
	assert.True(t, confirmed.Droppable, "a rule in force can be dropped")
	assert.False(t, confirmed.Decidable)
	assert.Contains(t, confirmed.WidenTo, "workspace")
	assert.Contains(t, confirmed.WidenTo, "brand")
}

// TestAKeptNoteWidensWithinItsProject: a note in prose holds within its
// project at the widest, so the feed offers its axes and never the workspace,
// which the host refuses for a note.
func TestAKeptNoteWidensWithinItsProject(t *testing.T) {
	app := newWorkspaceApp(t)
	recipe, key := openFeedProject(t, app, "KapiMart")
	engine := agentProcess(t, app)

	noted, err := engine.RecordContextObservation(context.Background(), host.ContextObserveRequest{
		Actor:    optypes.Actor{Kind: optypes.ActorAgent, Name: "claude@studio", Session: "sess-note"},
		Project:  recipe,
		Text:     "The store copy addresses the shopper as you.",
		Evidence: []optypes.Evidence{{Path: "docs/pricing.md"}},
	})
	require.NoError(t, err)
	_, err = app.KeepContextSuggestion(ContextDecisionRequest{Project: key, ID: noted.ID})
	require.NoError(t, err)

	feed, err := app.ContextFeed(key, 0)
	require.NoError(t, err)
	kept := findFeedEntry(t, feed, noted.ID)
	assert.Equal(t, "established", kept.Status)
	assert.NotContains(t, kept.WidenTo, host.WidenToWorkspace)
	assert.Contains(t, kept.WidenTo, "brand")
}

// TestDroppingStopsASuggestionAnswering: a dropped suggestion leaves the feed's
// awaiting count and stays on the record as dropped.
func TestDroppingStopsASuggestionAnswering(t *testing.T) {
	app := newWorkspaceApp(t)
	recipe, key := openFeedProject(t, app, "KapiMart")
	engine := agentProcess(t, app)

	proposal := agentSuggest(t, engine, recipe, "sess-1", "utilise", "use", "docs/guide.md", "Utilise the store.")

	_, err := app.DropContextSuggestion(ContextDecisionRequest{
		Project: key, ID: proposal.ID, Note: "house style keeps utilise",
	})
	require.NoError(t, err)

	feed, err := app.ContextFeed(key, 0)
	require.NoError(t, err)
	assert.Zero(t, awaitingIn(feed))
	assert.Equal(t, "dropped", findFeedEntry(t, feed, proposal.ID).Status)
}

// TestAnEntryNamesTheRuleItActsOn: a decision and a reset state nothing
// themselves, so each carries what it is about, also when the rule is older
// than the last entry shown.
func TestAnEntryNamesTheRuleItActsOn(t *testing.T) {
	app := newWorkspaceApp(t)
	recipe, key := openFeedProject(t, app, "KapiMart")
	engine := agentProcess(t, app)

	kept := agentSuggest(t, engine, recipe, "sess-1", "utilise", "use", "docs/b.md", "Utilise this.")
	_, err := app.KeepContextSuggestion(ContextDecisionRequest{Project: key, ID: kept.ID})
	require.NoError(t, err)

	newest := func(limit int) ContextFeedEntry {
		t.Helper()
		feed, ferr := app.ContextFeed(key, limit)
		require.NoError(t, ferr)
		var at ContextFeedEntry
		for _, group := range feed.Groups {
			for _, entry := range group.Entries {
				if entry.ID > at.ID {
					at = entry
				}
			}
		}
		return at
	}
	for _, limit := range []int{0, 1} {
		keep := newest(limit)
		require.Equal(t, "keep", keep.Kind)
		assert.Empty(t, keep.Subject.Kind)
		require.NotNil(t, keep.About, "limit %d", limit)
		assert.Equal(t, "utilise", keep.About.Term)
		assert.Equal(t, "use", keep.About.Replacement)
	}

	_, err = app.ResetContext(ContextResetRequest{Project: key, Before: "sess-1"})
	require.NoError(t, err)
	reset := newest(1)
	require.Equal(t, "reset", reset.Kind)
	require.NotNil(t, reset.About)
	assert.Equal(t, "utilise", reset.About.Term)
}

// TestResettingToBeforeASessionNamesWhatItSetsAside: the confirmation is read
// before anything moves, the reset sets aside every suggestion and rule the
// session recorded, and a later reset to before it brings them back.
func TestResettingToBeforeASessionNamesWhatItSetsAside(t *testing.T) {
	app := newWorkspaceApp(t)
	recipe, key := openFeedProject(t, app, "KapiMart")
	engine := agentProcess(t, app)

	first := agentSuggest(t, engine, recipe, "sess-1", "sign in", "log in", "docs/a.md", "Sign in here.")
	agentSuggest(t, engine, recipe, "sess-1", "utilise", "use", "docs/b.md", "Utilise this.")
	_, err := app.KeepContextSuggestion(ContextDecisionRequest{Project: key, ID: first.ID})
	require.NoError(t, err)

	scope, err := app.ContextResetScope(ContextResetRequest{Project: key, Before: "sess-1"})
	require.NoError(t, err)
	assert.Equal(t, 2, scope.SetAside, "the confirmation names how many suggestions and rules go")
	assert.Equal(t, 1, scope.Decisions, "the keep goes with them")
	assert.Len(t, scope.Rules, 1, "one of them is in force")
	assert.Empty(t, scope.Reset, "a preview records nothing")

	result, err := app.ResetContext(ContextResetRequest{Project: key, Before: "sess-1"})
	require.NoError(t, err)
	assert.Equal(t, "sess-1", result.Before)
	assert.Equal(t, 2, result.SetAside)
	require.NotEmpty(t, result.Reset)

	feed, err := app.ContextFeed(key, 0)
	require.NoError(t, err)
	assert.Zero(t, awaitingIn(feed))
	for _, group := range feed.Groups {
		for _, entry := range group.Entries {
			if entry.Kind == "observe" {
				assert.Equal(t, "reset", entry.Status)
			}
		}
	}

	back, err := app.ResetContext(ContextResetRequest{Project: key, Before: result.Reset})
	require.NoError(t, err)
	assert.Equal(t, 2, back.Restored, "resetting to before the reset brings back what it set aside")
}

// TestWidenReachListsTheOtherProjectsAndWhatItDidNotRead: widening to the
// workspace names every other registered project, and the preview says which
// projects it read units from and which it could not, so the dialog states
// coverage rather than showing a zero.
func TestWidenReachListsTheOtherProjectsAndWhatItDidNotRead(t *testing.T) {
	app := newWorkspaceApp(t)
	recipe, key := openFeedProject(t, app, "KapiMart")
	_, second := openFeedProject(t, app, "BowMart")
	engine := agentProcess(t, app)

	proposal := agentSuggest(t, engine, recipe, "sess-1", "sign in", "log in", "docs/a.md", "Sign in here.")
	_, err := app.KeepContextSuggestion(ContextDecisionRequest{Project: key, ID: proposal.ID})
	require.NoError(t, err)

	preview, err := app.ContextWidenReach(key, proposal.ID, host.WidenToWorkspace)
	require.NoError(t, err)
	assert.Equal(t, "workspace", preview.Scope.Level)
	assert.Equal(t, "project", preview.From.Level)
	assert.Equal(t, "sign in", preview.Rule.Term)

	require.Len(t, preview.Projects, 1, "the rule already answers in its own project")
	assert.Equal(t, second, preview.Projects[0].ProjectKey)
	assert.Equal(t, "BowMart", preview.Projects[0].ProjectName)
	assert.True(t, preview.Projects[0].CheckedOut)

	// Neither checkout has a projection built, so no units were read, and
	// the preview says so for each rather than counting nothing.
	assert.Empty(t, preview.Units)
	assert.Empty(t, preview.Coverage.Examined)
	reasons := map[string]string{}
	for _, gap := range preview.Coverage.NotExamined {
		reasons[gap.ProjectKey] = gap.Reason
	}
	assert.Equal(t, host.ContextWidenNoProjection, reasons[key])
	assert.Equal(t, host.ContextWidenNoProjection, reasons[second])
}

// TestWidenPastAnAxisNamesThePointsItWouldNewlyCover: dropping an axis widens
// the rule inside its own project, and the preview lists the declared points
// the widened rule reaches.
func TestWidenPastAnAxisNamesThePointsItWouldNewlyCover(t *testing.T) {
	app := newWorkspaceApp(t)
	dir := t.TempDir()
	id := project.NewID()
	recipe := filepath.Join(dir, project.RecipeFileName)
	require.NoError(t, project.Save(recipe, &project.KapiProject{
		Version: project.CurrentVersion,
		ID:      id,
		Name:    "KapiMart",
		Defaults: project.Defaults{
			SourceLanguage: "en-US",
			Coordinates:    map[string]string{"product": "store"},
		},
		Profiles: map[string]project.Profile{
			"marketing": {Channels: []project.Channel{{ID: "web"}}},
		},
	}))
	tab, err := app.OpenProject(recipe)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })

	engine := agentProcess(t, app)
	proposal := agentSuggest(t, engine, recipe, "sess-1", "sign in", "log in", "docs/a.md", "Sign in here.")
	_, err = app.KeepContextSuggestion(ContextDecisionRequest{Project: id, ID: proposal.ID})
	require.NoError(t, err)

	preview, err := app.ContextWidenReach(id, proposal.ID, "product")
	require.NoError(t, err)
	assert.Equal(t, "project", preview.Scope.Level, "dropping an axis keeps the rule in its project")
	assert.NotContains(t, preview.Scope.Coordinates, "product")
	require.NotEmpty(t, preview.Points, "the recipe declares a point the widened rule newly covers")
	assert.Equal(t, "marketing/web", preview.Points[0].Ref)
	assert.Equal(t, id, preview.Points[0].ProjectKey)
}

// TestAProjectWithNoCheckoutIsDecidedOnThroughTheWorkspace: a project
// registered from another machine has its log and its stores in this
// workspace and none of its files. The feed reads it, a decision on it is
// recorded and lands in the stores the workspace holds for it, and the widen
// preview says its files were not here to read.
func TestAProjectWithNoCheckoutIsDecidedOnThroughTheWorkspace(t *testing.T) {
	app := newWorkspaceApp(t)
	ctx := context.Background()
	ws, err := app.hostEngine().Workspace(ctx)
	require.NoError(t, err)
	key := project.NewID()
	_, err = ws.Register(ctx, workspace.ProjectKey(key), "Archive", "")
	require.NoError(t, err)
	rule := contextop.ObservedRule("log in", []string{"sign in"})
	suggested, err := contextop.NewLedger(ws, contextop.PersonDecides).Append(ctx, contextop.Record{
		Actor:    optypes.Actor{Kind: optypes.ActorAgent, Name: "claude@studio", Session: "sess-1"},
		Kind:     contextop.KindObserve,
		Project:  workspace.ProjectKey(key),
		Subject:  optypes.Subject{Kind: optypes.SubjectTerm, Term: &rule},
		Evidence: []optypes.Evidence{{Path: "docs/a.md", Unit: "unit-1"}},
		Scope:    contextop.Scope{Level: contextop.LevelProject},
	})
	require.NoError(t, err)

	feed, err := app.ContextFeed("", 0)
	require.NoError(t, err)
	entry := findFeedEntry(t, feed, suggested.ID)
	assert.Empty(t, entry.Recipe, "no checkout is here")
	assert.Equal(t, "Archive", entry.ProjectName)
	assert.True(t, entry.Decidable)

	kept, err := app.KeepContextSuggestion(ContextDecisionRequest{Project: key, ID: suggested.ID})
	require.NoError(t, err)
	assert.Equal(t, "keep", kept.Kind)
	assert.Equal(t, "Archive", kept.ProjectName)

	feed, err = app.ContextFeed(key, 0)
	require.NoError(t, err)
	assert.Equal(t, "established", findFeedEntry(t, feed, suggested.ID).Status)
	assert.Zero(t, awaitingIn(feed))

	preview, err := app.ContextWidenReach(key, suggested.ID, host.WidenToWorkspace)
	require.NoError(t, err)
	require.Len(t, preview.Coverage.NotExamined, 1)
	assert.Equal(t, key, preview.Coverage.NotExamined[0].ProjectKey)
	assert.Equal(t, host.ContextWidenNoCheckout, preview.Coverage.NotExamined[0].Reason)
}

// TestAPersonsWorkGroupsByDay: a person at a terminal records no session, so
// their operations group by actor and day rather than by session.
func TestAPersonsWorkGroupsByDay(t *testing.T) {
	app := newWorkspaceApp(t)
	recipe, _ := openFeedProject(t, app, "KapiMart")
	engine := agentProcess(t, app)

	_, err := engine.RecordContextObservation(context.Background(), host.ContextObserveRequest{
		Actor:    optypes.Actor{Kind: optypes.ActorPerson, Name: "asgeir"},
		Project:  recipe,
		Text:     "the store writes prices without a space before the currency",
		Evidence: []optypes.Evidence{{Path: "docs/pricing.md"}},
	})
	require.NoError(t, err)

	feed, err := app.ContextFeed("", 0)
	require.NoError(t, err)
	require.Len(t, feed.Groups, 1)
	group := feed.Groups[0]
	assert.Empty(t, group.Session)
	assert.Equal(t, "person", group.Actor.Kind)
	assert.Equal(t, time.Now().Local().Format(time.DateOnly), group.Day)
	assert.Equal(t, "actor:person/asgeir:"+group.Day, group.ID)
	assert.Equal(t, 1, group.Recorded)
	assert.Zero(t, group.Awaiting, "an observation states no rule, so there is nothing to decide")
	assert.False(t, group.Entries[0].Decidable)
}

// awaitingIn sums the suggestions awaiting a decision over a feed's groups.
func awaitingIn(feed *ContextFeed) int {
	n := 0
	for _, g := range feed.Groups {
		n += g.Awaiting
	}
	return n
}

// TestFeedNarrowsToOneProject: a project's own feed shows its operations only,
// and the workspace's shows every project's.
func TestFeedNarrowsToOneProject(t *testing.T) {
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	app := newWorkspaceApp(t)
	first, firstKey := openFeedProject(t, app, "KapiMart")
	second, secondKey := openFeedProject(t, app, "BowMart")
	engine := agentProcess(t, app)

	agentSuggest(t, engine, first, "sess-1", "sign in", "log in", "docs/a.md", "Sign in.")
	agentSuggest(t, engine, second, "sess-2", "utilise", "use", "docs/b.md", "Utilise.")

	feed, err := app.ContextFeed(firstKey, 0)
	require.NoError(t, err)
	require.Len(t, feed.Groups, 1)
	assert.Equal(t, firstKey, feed.Groups[0].ProjectKey)

	feed, err = app.ContextFeed("", 0)
	require.NoError(t, err)
	projects := make([]string, 0, len(feed.Groups))
	for _, group := range feed.Groups {
		projects = append(projects, group.ProjectKey)
	}
	assert.ElementsMatch(t, []string{firstKey, secondKey}, projects)
}

// TestDecidingNeedsACheckoutOnThisMachine: a project registered from a machine
// that no longer holds it can be read here and not decided on, and the refusal
// says why.
func TestDecidingNeedsACheckoutOnThisMachine(t *testing.T) {
	app := newWorkspaceApp(t)
	_, err := app.KeepContextSuggestion(ContextDecisionRequest{Project: "absent", ID: "1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "absent")
}

// TestAQuietSessionIsSummarised: a session nothing has been added to for a
// while carries the counts a one-line summary reads out.
func TestAQuietSessionIsSummarised(t *testing.T) {
	app := newWorkspaceApp(t)
	recipe, key := openFeedProject(t, app, "KapiMart")
	engine := agentProcess(t, app)

	first := agentSuggest(t, engine, recipe, "sess-1", "sign in", "log in", "docs/a.md", "Sign in.")
	agentSuggest(t, engine, recipe, "sess-1", "utilise", "use", "docs/b.md", "Utilise.")
	_, err := app.KeepContextSuggestion(ContextDecisionRequest{Project: key, ID: first.ID})
	require.NoError(t, err)

	feed, err := app.ContextFeed(key, 0)
	require.NoError(t, err)
	var session ContextFeedGroup
	for _, group := range feed.Groups {
		if group.Session == "sess-1" {
			session = group
		}
	}
	require.Equal(t, "sess-1", session.Session)
	assert.Equal(t, 2, session.Recorded)
	assert.Equal(t, 1, session.Awaiting)
	assert.False(t, session.Quiet, "a session recorded a moment ago is still running")
	assert.NotEmpty(t, session.First)
	assert.NotEmpty(t, session.Last)
}

// findFeedEntry reads one entry out of a feed by id.
func findFeedEntry(t *testing.T, feed *ContextFeed, id string) ContextFeedEntry {
	t.Helper()
	for _, group := range feed.Groups {
		for _, entry := range group.Entries {
			if entry.ID == id {
				return entry
			}
		}
	}
	t.Fatalf("the feed holds no operation %s", id)
	return ContextFeedEntry{}
}

// hookRun records one Stop hook run the way `kapi hook stop` does: a check
// operation under the session, over docs/a.md. A zero at is the moment of
// recording.
func hookRun(t *testing.T, app *App, key, session, turn string, at time.Time, run contextop.CheckRun) {
	t.Helper()
	ws, err := app.hostEngine().Workspace(context.Background())
	require.NoError(t, err)
	run.Hook, run.Turn, run.Files, run.Edited, run.Covered = "stop", turn, []string{"docs/a.md"}, true, 1
	_, err = contextop.NewLedger(ws, nil).Append(context.Background(), contextop.Record{
		Project: workspace.ProjectKey(key),
		Actor:   optypes.Actor{Kind: optypes.ActorAgent, Name: "claude-code@studio", Session: session},
		Kind:    contextop.KindCheck,
		At:      at,
		Check:   &run,
	})
	require.NoError(t, err)
}

// logInFinding is the failing finding the hook runs in these tests report.
var logInFinding = contextop.CheckFinding{File: "docs/a.md", Rule: "terms.vocabulary", Quote: "Log in"}

// failingRun is a run that reached a verdict with logInFinding failing.
func failingRun() contextop.CheckRun {
	return contextop.CheckRun{Verdict: "failed", Failing: 1, Rules: []string{"terms.vocabulary"}, Findings: []contextop.CheckFinding{logInFinding}}
}

// cleanRun is a run that reached a verdict with nothing failing.
func cleanRun() contextop.CheckRun {
	return contextop.CheckRun{Verdict: "passed", Clean: true}
}

// feedGroups indexes a feed's groups by session.
func feedGroups(feed *ContextFeed) map[string]ContextFeedGroup {
	out := map[string]ContextFeedGroup{}
	for _, group := range feed.Groups {
		out[group.Session] = group
	}
	return out
}

// TestASessionCountsWhatItsChecksCaught: the Stop hook's check runs are
// counted into the session that recorded them and never listed as entries.
func TestASessionCountsWhatItsChecksCaught(t *testing.T) {
	app := newWorkspaceApp(t)
	recipe, key := openFeedProject(t, app, "KapiMart")
	engine := agentProcess(t, app)
	agentSuggest(t, engine, recipe, "sess-1", "sign in", "log in", "docs/a.md", "Sign in.")

	hookRun(t, app, key, "sess-1", "t1", time.Time{}, failingRun())
	lastRun := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
	hookRun(t, app, key, "sess-1", "t2", lastRun, cleanRun())

	feed, err := app.ContextFeed(key, 0)
	require.NoError(t, err)
	for _, group := range feed.Groups {
		for _, entry := range group.Entries {
			assert.NotEqual(t, string(contextop.KindCheck), entry.Kind, "a check run is counted, not listed")
		}
	}
	one := feedGroups(feed)["sess-1"]
	assert.Equal(t, 1, one.Recorded)
	assert.Len(t, one.Entries, 1)
	assert.Equal(t, [4]int{2, 0, 1, 1}, [4]int{one.Checked, one.Failing, one.Caught, one.Files})
	assert.True(t, one.Failed, "the first run failed")
	assert.False(t, one.Clean)
	assert.Equal(t, lastRun.Format(time.RFC3339), one.Last, "a session's span runs to its last check")
	assert.False(t, one.Quiet, "a session still running checks is not finished")
}

// TestASessionThatOnlyRanChecksIsAGroup: a session whose only operations are
// check runs is a group with no entries, the actor and the span of its runs,
// and its counts. A session whose every run was clean says so.
func TestASessionThatOnlyRanChecksIsAGroup(t *testing.T) {
	app := newWorkspaceApp(t)
	recipe, key := openFeedProject(t, app, "KapiMart")
	engine := agentProcess(t, app)
	agentSuggest(t, engine, recipe, "sess-1", "sign in", "log in", "docs/a.md", "Sign in.")

	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	hookRun(t, app, key, "sess-2", "t1", start, failingRun())
	hookRun(t, app, key, "sess-2", "t2", start.Add(2*time.Minute), failingRun())
	hookRun(t, app, key, "sess-3", "t1", start.Add(3*time.Minute), cleanRun())
	hookRun(t, app, key, "sess-3", "t2", start.Add(4*time.Minute), cleanRun())

	feed, err := app.ContextFeed(key, 0)
	require.NoError(t, err)
	groups := feedGroups(feed)
	require.Contains(t, groups, "sess-2")
	two := groups["sess-2"]
	assert.Equal(t, "session:sess-2", two.ID)
	assert.Empty(t, two.Entries)
	assert.Equal(t, "agent", two.Actor.Kind)
	assert.Equal(t, "claude-code", two.Actor.Name)
	assert.Equal(t, "studio", two.Actor.Host)
	assert.Equal(t, key, two.ProjectKey)
	assert.Equal(t, "KapiMart", two.ProjectName)
	assert.Equal(t, start.Format(time.RFC3339), two.First)
	assert.Equal(t, start.Add(2*time.Minute).Format(time.RFC3339), two.Last)
	assert.True(t, two.Quiet, "an hour-old session is finished")
	assert.Equal(t, [4]int{2, 1, 0, 1}, [4]int{two.Checked, two.Failing, two.Caught, two.Files})
	assert.True(t, two.Failed)
	assert.False(t, two.Clean)
	assert.Zero(t, two.Recorded+two.Corrected+two.Kept+two.Dropped+two.Awaiting)

	three := groups["sess-3"]
	assert.Equal(t, [4]int{2, 0, 0, 1}, [4]int{three.Checked, three.Failing, three.Caught, three.Files})
	assert.True(t, three.Clean)
	assert.False(t, three.Failed)

	// Newest first: the session with entries, then the hook-only sessions by
	// their last run.
	ids := make([]string, 0, len(feed.Groups))
	for _, group := range feed.Groups {
		ids = append(ids, group.Session)
	}
	assert.Equal(t, []string{"sess-1", "sess-3", "sess-2"}, ids)
}

// TestASessionSortsByItsLastCheck: a session that noted something and ran a
// check since sorts by that check, above a session that only ran a check in
// between.
func TestASessionSortsByItsLastCheck(t *testing.T) {
	app := newWorkspaceApp(t)
	recipe, key := openFeedProject(t, app, "KapiMart")
	engine := agentProcess(t, app)
	agentSuggest(t, engine, recipe, "sess-a", "sign in", "log in", "docs/a.md", "Sign in.")
	now := time.Now().UTC().Truncate(time.Second)
	hookRun(t, app, key, "sess-b", "t1", now.Add(time.Minute), cleanRun())
	hookRun(t, app, key, "sess-a", "t1", now.Add(2*time.Minute), cleanRun())

	feed, err := app.ContextFeed(key, 0)
	require.NoError(t, err)
	ids := make([]string, 0, len(feed.Groups))
	for _, group := range feed.Groups {
		ids = append(ids, group.Session)
	}
	assert.Equal(t, []string{"sess-a", "sess-b"}, ids)
	assert.Equal(t, now.Add(2*time.Minute).Format(time.RFC3339), feedGroups(feed)["sess-a"].Last)
}

// TestACutFeedLeavesOutOlderHookOnlySessions: when the limit cuts the feed
// short, a session that only ran checks before the oldest entry shown is not
// added, and one that ran checks since is.
func TestACutFeedLeavesOutOlderHookOnlySessions(t *testing.T) {
	app := newWorkspaceApp(t)
	recipe, key := openFeedProject(t, app, "KapiMart")
	engine := agentProcess(t, app)

	hookRun(t, app, key, "sess-old", "t1", time.Now().UTC().Add(-time.Hour), failingRun())
	agentSuggest(t, engine, recipe, "sess-1", "sign in", "log in", "docs/a.md", "Sign in.")
	agentSuggest(t, engine, recipe, "sess-1", "utilise", "use", "docs/b.md", "Utilise.")
	hookRun(t, app, key, "sess-new", "t1", time.Now().UTC().Add(time.Minute), cleanRun())

	cut, err := app.ContextFeed(key, 1)
	require.NoError(t, err)
	require.True(t, cut.Truncated)
	groups := feedGroups(cut)
	assert.NotContains(t, groups, "sess-old", "a hook-only session older than the oldest entry shown is cut")
	assert.Contains(t, groups, "sess-new")

	whole, err := app.ContextFeed(key, 0)
	require.NoError(t, err)
	require.False(t, whole.Truncated)
	assert.Contains(t, feedGroups(whole), "sess-old", "a feed nothing cut shows every session")
}

// TestACheckRunNamesItsHook: a run carries the hook that ran it, so the
// session's run list marks the edit hook's runs apart from the Stop hook's.
// A record that names no hook was written by the Stop hook.
func TestACheckRunNamesItsHook(t *testing.T) {
	rec := func(hook string) contextop.Record {
		run := cleanRun()
		run.Hook, run.Files, run.Edited = hook, []string{"docs/a.md"}, true
		return contextop.Record{ID: "op-" + hook, Project: "p", Kind: contextop.KindCheck, At: time.Now(), Check: &run}
	}
	assert.Equal(t, "edit", checkRunDTO(rec(contextop.CheckHookEdit), nil).Hook)
	assert.Equal(t, "stop", checkRunDTO(rec(contextop.CheckHookStop), nil).Hook)
	assert.Equal(t, "stop", checkRunDTO(rec(""), nil).Hook)
}

func TestAnImportNamesItsFileAndWhatItRead(t *testing.T) {
	read := contextop.Record{Kind: contextop.KindImport, Import: &contextop.ImportSource{
		Source: contextop.ImportDecisions, Path: "context/state", Count: 285,
	}}
	assert.Equal(t, &ContextImportDTO{Source: "decisions", Path: "context/state", Count: 285},
		contextFeedEntry(read, "", "").Import)

	read.Import.Attributes = true
	assert.Nil(t, contextFeedEntry(read, "", "").Import, "who wrote a file is no import of it")
	assert.Nil(t, contextFeedEntry(contextop.Record{Kind: contextop.KindEdit}, "", "").Import)
}

func TestSubjectDTO_StatesAStandingOrALanguage(t *testing.T) {
	plain := subjectDTO(optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{Replacement: "sign in"}})
	assert.Equal(t, "sign in", plain.Replacement)
	assert.Empty(t, plain.Sentence, "the fields say it all")
	said := subjectDTO(optypes.Subject{
		Kind: optypes.SubjectTerm, Term: &profile.TermRule{Replacement: "logg på"},
		Entry: &optypes.TermEntry{Status: model.TermAdmitted, Locale: "nb"},
	})
	assert.Equal(t, "In nb, accept logg på.", said.Sentence)
}
