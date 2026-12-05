package occurrence

import (
	"context"
	"sort"
	"testing"

	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// deltaEdgeReader indexes a built GraphDelta's edges and answers EdgesOf, so the
// traversal can be exercised over the same edges BuildGraph produced without a
// database backend.
type deltaEdgeReader struct{ edges []graph.Edge }

func newDeltaEdgeReader(d *GraphDelta) *deltaEdgeReader { return &deltaEdgeReader{edges: d.Edges} }

func (r *deltaEdgeReader) EdgesOf(_ context.Context, nodeID string, dir graph.Direction, labels ...string) ([]*graph.Edge, error) {
	want := map[string]bool{}
	for _, l := range labels {
		want[l] = true
	}
	var out []*graph.Edge
	for i := range r.edges {
		e := r.edges[i]
		if len(want) > 0 && !want[e.Label] {
			continue
		}
		match := false
		switch dir {
		case graph.Outgoing:
			match = e.Source == nodeID
		case graph.Incoming:
			match = e.Target == nodeID
		case graph.Both:
			match = e.Source == nodeID || e.Target == nodeID
		}
		if match {
			ec := e
			out = append(out, &ec)
		}
	}
	return out, nil
}

// testScope pins the dimensions a local project's graph is written under: one
// project, no workspace, no stream.
var testScope = contextgraph.Scope{Project: "fixture"}

func TestBuildGraphShape(t *testing.T) {
	for name, src := range backends(t) {
		t.Run(name, func(t *testing.T) {
			delta, err := BuildGraph(t.Context(), src, testScope)
			require.NoError(t, err)
			require.NotEmpty(t, delta.Edges, "the graph has a first writer's worth of edges")

			byLabel := map[string]int{}
			for _, e := range delta.Edges {
				byLabel[e.Label]++
			}
			assert.Positive(t, byLabel[contextgraph.EdgeUsesTerm], "uses_term edges are written")

			nodeLabels := map[string]int{}
			for _, n := range delta.Nodes {
				nodeLabels[n.Label]++
			}
			assert.Positive(t, nodeLabels[contextgraph.NodeBlock])
			assert.Positive(t, nodeLabels[contextgraph.NodeConcept])

			// The block's collection is a store capability: the merged SQLite
			// store carries it, the browser build's in-memory fallback does not.
			// Where it is present, collection nodes and in_collection edges must
			// both be, and the production store must have them.
			assert.Equal(t, nodeLabels[contextgraph.NodeCollection] > 0, byLabel[contextgraph.EdgeInCollection] > 0,
				"collection nodes and in_collection edges appear together")
			if name == "sqlite" {
				assert.Positive(t, byLabel[contextgraph.EdgeInCollection], "the merged store materializes collections")
				assert.Positive(t, nodeLabels[contextgraph.NodeCollection])
			}

			// h2 uses "content memory" twice (source), folded onto one counted edge.
			var h2 *graph.Edge
			want := contextgraph.UsesTermEdge(testScope, contextgraph.UsesTerm{
				ContentKey: "h2", ConceptID: "c-memory", Term: "content memory",
			}).ID
			for i := range delta.Edges {
				if delta.Edges[i].ID == want {
					h2 = &delta.Edges[i]
				}
			}
			require.NotNil(t, h2, "the twice-using block has exactly one uses_term edge")
			assert.Equal(t, "2", h2.Properties["count"], "repeat uses are counted, not multiplied into edges")
			assert.Equal(t, string(model.TermApproved), h2.Properties[contextgraph.PropTermStatus],
				"the edge records how the term it names stands")

			// An unused concept contributes a node but no uses_term edge.
			for _, e := range delta.Edges {
				assert.NotEqual(t, contextgraph.ConceptNodeID(testScope, "c-unused"), e.Target, "an unused concept has no uses")
			}
		})
	}
}

func TestUsesMatchesTheJoin(t *testing.T) {
	for name, src := range backends(t) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			delta, err := BuildGraph(ctx, src, testScope)
			require.NoError(t, err)
			reader := newDeltaEdgeReader(delta)

			for _, conceptID := range []string{"c-memory", "c-term"} {
				// The graph traversal: term → blocks → collection.
				twoHop, err := contextgraph.Uses(ctx, reader, testScope, conceptID)
				require.NoError(t, err)
				assert.NotEmpty(t, twoHop, "a used concept reaches at least one collection")

				// The direct blocks×terms join: Find, grouped to (block, collection).
				res, err := Find(ctx, src, Query{Subject: conceptID})
				require.NoError(t, err)
				joinSet := map[[2]string]bool{}
				for _, o := range res.Occurrences {
					joinSet[[2]string{o.BlockHash, o.Collection}] = true
				}

				graphSet := map[[2]string]bool{}
				for _, u := range twoHop {
					graphSet[[2]string{u.ContentKey, u.Collection}] = true
				}

				assert.Equal(t, joinKeys(joinSet), joinKeys(graphSet),
					"two-hop graph query returns the same (block, collection) set as the direct join")
			}
		})
	}
}

func joinKeys(m map[[2]string]bool) [][2]string {
	out := make([][2]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i][0] != out[j][0] {
			return out[i][0] < out[j][0]
		}
		return out[i][1] < out[j][1]
	})
	return out
}

// EachConceptGraph hands over one concept's part at a time, so a writer holds
// one concept's subgraph rather than the project's. Each part must stand on its
// own: its uses_term edges name only its concept, and every edge joins nodes
// the same part carries, which a store with foreign keys between edges and
// nodes needs. Together the parts are BuildGraph's delta.
func TestEachConceptGraphPartsStandAlone(t *testing.T) {
	for name, src := range backends(t) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			nodes := map[string]bool{}
			edges := map[string]bool{}
			var parts []string
			err := EachConceptGraph(ctx, src, testScope, func(d *GraphDelta) error {
				var concept string
				ids := map[string]bool{}
				for _, n := range d.Nodes {
					ids[n.ID] = true
					nodes[n.ID] = true
					if n.Label == contextgraph.NodeConcept {
						require.Empty(t, concept, "a part carries one concept")
						concept = n.ID
					}
				}
				require.NotEmpty(t, concept)
				for _, e := range d.Edges {
					edges[e.ID] = true
					assert.True(t, ids[e.Source], "edge %s starts at a node of its own part", e.ID)
					assert.True(t, ids[e.Target], "edge %s ends at a node of its own part", e.ID)
					if e.Label == contextgraph.EdgeUsesTerm {
						assert.Equal(t, concept, e.Target, "a part's uses_term edges name its concept")
					}
				}
				parts = append(parts, concept)
				return nil
			})
			require.NoError(t, err)
			assert.Len(t, parts, 3, "one part per concept, the unused one included")

			whole, err := BuildGraph(ctx, src, testScope)
			require.NoError(t, err)
			wantNodes := map[string]bool{}
			for _, n := range whole.Nodes {
				wantNodes[n.ID] = true
			}
			wantEdges := map[string]bool{}
			for _, e := range whole.Edges {
				wantEdges[e.ID] = true
			}
			assert.Equal(t, wantNodes, nodes)
			assert.Equal(t, wantEdges, edges)
		})
	}
}
