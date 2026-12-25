package graph

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextgraph"
	coreg "github.com/neokapi/neokapi/core/graph"
)

// TestConceptReach: a concept reaches the streams with texts that use it, in the
// source or a translation, in every project of its workspace and no other. In one
// stream the uses are told by text, with the languages of the translations and ""
// for the source. No concept named asks for the texts that use any.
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

	got, err := store.ConceptReach(ctx, "ws1", []string{"c-cloud"})
	require.NoError(t, err)
	assert.Equal(t, []ReachedStream{
		{ProjectID: "p1", Stream: "feature", Texts: 1},
		{ProjectID: "p1", Stream: "main", Texts: 2},
		{ProjectID: "p2", Stream: "main", Texts: 1},
	}, got)

	uses, err := store.ConceptUses(ctx, "ws1", "p1", "main", []string{"c-cloud", "c-unused"})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"k1": {""}, "k2": {"fr"}}, uses)
	uses, err = store.ConceptUses(ctx, "ws1", "p1", "main", nil)
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"k1": {""}, "k2": {"fr"}, "k3": {""}}, uses)

	got, err = store.ConceptReach(ctx, "ws1", nil)
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, 3, got[1].Texts, "every text using a concept of the workspace")

	got, err = store.ConceptReach(ctx, "ws1", []string{"c-unused"})
	require.NoError(t, err)
	assert.Empty(t, got)
}
