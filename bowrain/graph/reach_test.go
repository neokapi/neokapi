package graph

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextgraph"
	coreg "github.com/neokapi/neokapi/core/graph"
)

// TestConceptReach: a concept reaches the items whose blocks use it, in the
// source or a translation, in every project and stream of its workspace and
// no other. In one stream the uses are told by block, with the languages of the
// translations and "" for the source. No concept named reaches every item that uses any concept of the
// workspace, and the limit says when there are more.
func TestConceptReach(t *testing.T) {
	store := newSQLTestStore(t)
	ctx := t.Context()

	var nodes []*coreg.Node
	var edges []*coreg.Edge
	seen := map[string]bool{}
	addNode := func(n coreg.Node) {
		if !seen[n.ID] {
			seen[n.ID] = true
			nodes = append(nodes, &n)
		}
	}
	use := func(ws, project, stream, doc, key, concept, locale string) {
		s := contextgraph.Scope{Workspace: ws, Project: project, Stream: stream}
		addNode(contextgraph.BlockNode(s, contextgraph.Block{ContentKey: key, Document: doc}))
		addNode(contextgraph.ConceptNode(s, concept, concept))
		e := contextgraph.UsesTermEdge(s, contextgraph.UsesTerm{
			ContentKey: key, ConceptID: concept, Term: concept, Locale: locale, Document: doc,
		})
		edges = append(edges, &e)
	}
	use("ws1", "p1", "main", "a.json", "k1", "c-cloud", "")
	use("ws1", "p1", "main", "a.json", "k2", "c-cloud", "fr")
	use("ws1", "p1", "main", "b.json", "k3", "c-other", "")
	use("ws1", "p1", "feature", "a.json", "k1", "c-cloud", "")
	use("ws1", "p2", "main", "c.json", "k4", "c-cloud", "fr")
	use("ws2", "p3", "main", "d.json", "k5", "c-cloud", "")
	require.NoError(t, store.BulkCreateNodes(ctx, nodes))
	require.NoError(t, store.BulkCreateEdges(ctx, edges))

	got, more, err := store.ConceptReach(ctx, "ws1", []string{"c-cloud"}, 100)
	require.NoError(t, err)
	assert.False(t, more)
	assert.Equal(t, []ReachedItem{
		{ProjectID: "p1", Stream: "feature", Item: "a.json"},
		{ProjectID: "p1", Stream: "main", Item: "a.json"},
		{ProjectID: "p2", Stream: "main", Item: "c.json"},
	}, got)

	uses, err := store.ConceptUses(ctx, "ws1", "p1", "main", []string{"c-cloud", "c-unused"})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"k1": {""}, "k2": {"fr"}}, uses)

	got, _, err = store.ConceptReach(ctx, "ws1", nil, 100)
	require.NoError(t, err)
	assert.Len(t, got, 4, "every item using a concept of the workspace")

	got, more, err = store.ConceptReach(ctx, "ws1", nil, 2)
	require.NoError(t, err)
	assert.True(t, more)
	assert.Len(t, got, 2)

	got, _, err = store.ConceptReach(ctx, "ws1", []string{"c-unused"}, 100)
	require.NoError(t, err)
	assert.Empty(t, got)
}
