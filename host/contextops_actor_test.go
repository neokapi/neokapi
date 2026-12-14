package host

import (
	"testing"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
)

// The command line's half of the decision model.
//
// An operation recorded from a shell states no actor, so the environment
// answers. These tests drive the host API with an empty actor, which is what
// `kapi context note` and its neighbours pass, and assert on what the log
// holds afterwards.

// asAgent puts the environment an agent host leaves on a command in place for
// one test. KAPI_ACTOR is set, which is also what takes this process past the
// carve-out commandActor makes for a test binary.
func asAgent(t *testing.T, name, session string) {
	t.Helper()
	t.Setenv(EnvActor, "agent")
	t.Setenv(EnvAgentName, name)
	t.Setenv(EnvAgentSession, session)
}

// TestACommandLineAgentIsRecordedAsOne is issue #2912: the skill drives the
// command line for the three write habits, and every one of them went into the
// log as a person.
func TestACommandLineAgentIsRecordedAsOne(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "ctxops-cli-agent")
	asAgent(t, "codex", "s-cli-1")

	observed, err := app.RecordContextObservation(t.Context(), ContextObserveRequest{
		Project:  recipeOf(root),
		Text:     "the docs address the reader as you",
		Evidence: []optypes.Evidence{{Path: "config/app.yaml"}},
	})
	require.NoError(t, err)
	assert.Equal(t, optypes.ActorAgent, observed.Actor.Kind)
	assert.Equal(t, "codex", observed.Actor.Name)
	assert.Equal(t, "s-cli-1", observed.Actor.Session)

	proposed, err := app.RecordContextObservation(t.Context(), ContextObserveRequest{
		Project: recipeOf(root),
		Term:    "use", InsteadOf: []string{"utilise"},
		Evidence: []optypes.Evidence{{Path: "config/app.yaml", Quote: "We utilise the widget"}},
	})
	require.NoError(t, err)
	assert.Equal(t, optypes.ActorAgent, proposed.Actor.Kind)

	corrected, err := app.RecordContextCorrection(t.Context(), ContextCorrectRequest{
		Project:  recipeOf(root),
		From:     "sign in",
		To:       "log in",
		Evidence: []optypes.Evidence{{Path: "config/app.yaml"}},
	})
	require.NoError(t, err)
	assert.Equal(t, optypes.ActorAgent, corrected.Actor.Kind)

	// The three filters a person reviews an agent run with.
	byKind, err := app.ContextOperations(t.Context(), ContextLogRequest{Project: recipeOf(root), Actor: "agent"})
	require.NoError(t, err)
	assert.Len(t, byKind.Operations, 3)

	bySession, err := app.ContextOperations(t.Context(), ContextLogRequest{Project: recipeOf(root), Session: "s-cli-1"})
	require.NoError(t, err)
	assert.Len(t, bySession.Operations, 3)

	mine, err := app.ContextOperations(t.Context(), ContextLogRequest{
		Project: recipeOf(root), Session: ContextLogSessionSelf,
	})
	require.NoError(t, err)
	assert.Len(t, mine.Operations, 3, "an agent reads its own run back without being told the id")
}

// TestACommandLineAgentSessionReachesTheWorkspace: the desktop feed draws who
// is working in a project from the workspace's session rows, which the MCP
// server writes for its own run. A run that reached kapi from a shell is at
// work in the same sense.
func TestACommandLineAgentSessionReachesTheWorkspace(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "ctxops-cli-session")
	asAgent(t, "codex", "s-cli-feed")

	_, err := app.RecordContextObservation(t.Context(), ContextObserveRequest{
		Project: recipeOf(root),
		Text:    "the docs address the reader as you",
	})
	require.NoError(t, err)

	ws, err := app.Workspace(t.Context())
	require.NoError(t, err)
	sessions, err := ws.AgentSessions(t.Context(), "", 0)
	require.NoError(t, err)
	require.Len(t, sessions, 1)
	assert.Equal(t, "s-cli-feed", sessions[0].ID)
	assert.Equal(t, "codex", sessions[0].Agent)
	assert.NotEmpty(t, sessions[0].Project, "the row says which project the run is working in")
}

// TestACommandLineAgentsDecisionsAreSuggestions is the other half of #2912:
// with the actor resolved, admission reaches the command line, and what an
// agent decides is recorded as a suggestion a person decides about, leaving
// the rule as it stood.
func TestACommandLineAgentsDecisionsAreSuggestions(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "ctxops-cli-policy")
	proposed := proposeUtilise(t, app, root, person)
	asAgent(t, "codex", "s-cli-2")

	standing := func(msg string) {
		t.Helper()
		got, err := app.ContextOperations(t.Context(), ContextLogRequest{Project: recipeOf(root)})
		require.NoError(t, err)
		for _, op := range got.Operations {
			if op.ID == proposed.ID {
				assert.Equal(t, optypes.StatusSuggested, op.Status, msg)
				return
			}
		}
		t.Fatalf("the log no longer holds %s", proposed.ID)
	}

	kept, err := app.KeepContextOperation(t.Context(), ContextKeepRequest{
		Project: recipeOf(root), ID: proposed.ID,
	})
	require.NoError(t, err)
	assert.True(t, kept.Demoted, "an agent's keep is a suggestion")
	assert.Empty(t, kept.Landed, "an agent's keep lands nothing")
	standing("an agent's keep establishes nothing")

	dropped, err := app.DropContextOperation(t.Context(), ContextDropRequest{
		Project: recipeOf(root), ID: proposed.ID,
	})
	require.NoError(t, err)
	assert.True(t, dropped.Demoted, "an agent's drop is a suggestion")
	standing("an agent's drop sets nothing aside")

	reset, err := app.ResetContext(t.Context(), ContextResetRequest{
		Project: recipeOf(root), Before: proposed.ID,
	})
	require.NoError(t, err)
	require.NotNil(t, reset.Reset)
	assert.True(t, reset.Reset.Demoted, "an agent's reset is a suggestion")
	standing("an agent's reset sets nothing aside")

	_, err = app.WidenContextOperation(t.Context(), ContextWidenRequest{
		Project: recipeOf(root), ID: proposed.ID, To: WidenToWorkspace,
	})
	require.Error(t, err, "a suggestion is kept before it is widened")
}

// TestACommandLineAgentWithdrawsItsOwnCandidate: the policy already lets an
// actor clean up after itself inside its own session, and the command line
// reaches that the same way the MCP tools do.
func TestACommandLineAgentWithdrawsItsOwnSuggestion(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "ctxops-cli-withdraw")
	asAgent(t, "codex", "s-cli-3")

	proposed, err := app.RecordContextObservation(t.Context(), ContextObserveRequest{
		Project: recipeOf(root),
		Term:    "use", InsteadOf: []string{"utilise"},
		Evidence: []optypes.Evidence{{Path: "config/app.yaml", Quote: "We utilise the widget"}},
	})
	require.NoError(t, err)

	_, err = app.WithdrawContextOperation(t.Context(), ContextWithdrawRequest{
		Project: recipeOf(root), ID: proposed.ID,
	})
	require.NoError(t, err, "an agent may withdraw what it suggested in this session")

	held, err := app.ContextOperations(t.Context(), ContextLogRequest{
		Project: recipeOf(root), Subjects: true,
	})
	require.NoError(t, err)
	require.Len(t, held.Operations, 1)
	assert.Equal(t, optypes.StatusWithdrawn, held.Operations[0].Status)
}

// TestAPersonRefusedAWithdrawalIsToldWhatTheyCanDo: a person who tries to
// withdraw an agent's suggestion is the one who decides, so the refusal says
// how to drop it rather than to go and ask a person.
func TestAPersonRefusedAWithdrawalIsToldWhatTheyCanDo(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "ctxops-person-withdraw")

	proposed, err := app.RecordContextObservation(t.Context(), ContextObserveRequest{
		Actor: agentIn("s1"), Project: recipeOf(root),
		Term: "use", InsteadOf: []string{"utilise"},
		Evidence: []optypes.Evidence{{Path: "config/app.yaml", Quote: "We utilise the widget"}},
	})
	require.NoError(t, err)

	_, err = app.WithdrawContextOperation(t.Context(), ContextWithdrawRequest{
		Actor: optypes.Actor{Kind: optypes.ActorPerson}, Project: recipeOf(root), ID: proposed.ID,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "kapi context review --drop "+contextop.ShortID(proposed.ID))
	assert.NotContains(t, err.Error(), "deciding belongs to the person working here")

	_, err = app.WithdrawContextOperation(t.Context(), ContextWithdrawRequest{
		Actor: agentIn("s2"), Project: recipeOf(root), ID: proposed.ID,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "deciding belongs to the person working here", "an agent is still sent to the person")
}

// TestAPersonInAnAgentShellIsOnTheRecord: the override exists for a person
// typing in an agent host's shell, and an operation that used it says so on
// its actor. The note stays what the person typed.
func TestAPersonInAnAgentShellIsOnTheRecord(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "ctxops-cli-override")
	t.Setenv("CLAUDECODE", "1")
	t.Setenv(EnvActor, "person")

	observed, err := app.RecordContextObservation(t.Context(), ContextObserveRequest{
		Project: recipeOf(root),
		Text:    "the docs address the reader as you",
	})
	require.NoError(t, err)
	assert.Equal(t, optypes.ActorPerson, observed.Actor.Kind)
	assert.Empty(t, observed.Note)
	assert.Equal(t, "claude-code", observed.Actor.AgentHost)

	confirmed, err := app.KeepContextOperation(t.Context(), ContextKeepRequest{
		Project: recipeOf(root),
		ID:      proposeUtilise(t, app, root, person).ID,
		Note:    "we say use everywhere",
	})
	require.NoError(t, err, "the override carries a person's rights, which is what it is for")
	assert.Equal(t, "we say use everywhere", confirmed.Note)
	assert.Equal(t, "claude-code", confirmed.Actor.AgentHost)
}

// TestAStatedActorIsTakenAtItsWord: the MCP tools and the desktop name the
// actor, and the environment does not overrule them.
func TestAStatedActorIsTakenAtItsWord(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "ctxops-cli-stated")
	asAgent(t, "codex", "s-cli-4")

	observed, err := app.RecordContextObservation(t.Context(), ContextObserveRequest{
		Actor:   person,
		Project: recipeOf(root),
		Text:    "the docs address the reader as you",
	})
	require.NoError(t, err)
	assert.Equal(t, person, observed.Actor)
	assert.Empty(t, observed.Note)
}

// TestReadingThisSessionNeedsOne: a person typing at their own shell has no
// session, and `--session this` says so rather than answering with nothing.
func TestReadingThisSessionNeedsOne(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "ctxops-cli-nosession")

	_, err := app.ContextOperations(t.Context(), ContextLogRequest{
		Project: recipeOf(root), Session: ContextLogSessionSelf,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), ContextLogSessionSelf)
}

// TestObservationOfABareTermIsRefused pins that a term with nothing to avoid is
// refused rather than stored: the term is the form the project uses, and a
// rule holding it alone would flag that very form.
func TestObservationOfABareTermIsRefused(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "ctxops-bare-term")
	_, err := app.RecordContextObservation(t.Context(), ContextObserveRequest{
		Project:  recipeOf(root),
		Term:     "Swapboard",
		Evidence: []optypes.Evidence{{Path: "docs/a.md", Quote: "Open the Swapboard"}},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"Swapboard" is the form the project uses`)

	_, err = app.RecordContextObservation(t.Context(), ContextObserveRequest{
		Project:   recipeOf(root),
		Term:      "Swapboard",
		InsteadOf: []string{"Swap Board"},
		Evidence:  []optypes.Evidence{{Path: "docs/a.md", Quote: "Open the Swapboard"}},
	})
	require.NoError(t, err, "a term with a form to avoid is a rule")
}
