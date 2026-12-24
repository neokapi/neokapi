package host

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
)

// A note recording that a workspace's terminology arrived is provenance: the
// log keeps it, and the digest that `kapi rules` asks its questions from
// offers it as nothing to keep. A note a tool files as a suggestion is still
// offered.
func TestAnArrivalNoteIsNotOfferedAsARule(t *testing.T) {
	ctx := t.Context()
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "ctxops-arrival")
	tool := optypes.Actor{Kind: optypes.ActorTool, Name: "acme-workspace"}

	arrival, err := app.RecordContextObservation(ctx, ContextObserveRequest{
		Actor: tool, Project: recipeOf(root),
		Text:   "terminology from acme-workspace: 3 concepts in the project's terms store",
		Import: &contextop.ImportSource{Source: contextop.ImportTerms, Count: 3},
	})
	require.NoError(t, err)
	suggestion, err := app.RecordContextObservation(ctx, ContextObserveRequest{
		Actor: tool, Project: recipeOf(root), Text: "Release notes name the version in the title.",
	})
	require.NoError(t, err)

	digest, err := app.ContextDigest(ctx, ContextDigestRequest{Project: recipeOf(root)})
	require.NoError(t, err)
	var offered []string
	for _, theme := range digest.Suggested {
		for _, g := range theme.Groups {
			for _, it := range g.Items {
				offered = append(offered, it.ID)
			}
		}
	}
	assert.Contains(t, offered, suggestion.ID, "a tool's note suggestion is offered")
	assert.NotContains(t, offered, arrival.ID, "the arrival is a record of what happened")

	// The history has both, and gives only the suggestion a standing.
	log, err := app.ContextOperations(ctx, ContextLogRequest{Project: recipeOf(root)})
	require.NoError(t, err)
	for _, op := range log.Operations {
		assert.Equal(t, op.ID == suggestion.ID, strings.Contains(op.line(), "[suggested]"), op.line())
	}
	require.Len(t, log.Operations, 2)
	open, err := app.ContextOperations(ctx, ContextLogRequest{Project: recipeOf(root), Status: optypes.StatusSuggested})
	require.NoError(t, err)
	require.Len(t, open.Operations, 1)
	assert.Equal(t, suggestion.ID, open.Operations[0].ID)
}
