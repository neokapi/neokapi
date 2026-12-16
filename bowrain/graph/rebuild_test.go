package graph

import (
	"context"
	"fmt"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// graphRow is one stored node or edge without its timestamps, which a
// rebuild is free to differ in.
type graphRow struct {
	Table, ID, Label, Source, Target, Properties, Validity string
}

// graphRows reads every row of both graph tables, in id order.
func (f *writerFixture) graphRows(t *testing.T, ctx context.Context) []graphRow {
	t.Helper()
	rows, err := f.graph.pool.Query(ctx, `
		SELECT 'node', id, label, '', '', properties::text, '' FROM graph_nodes
		UNION ALL
		SELECT 'edge', id, label, source, target, properties::text, COALESCE(validity::text, '') FROM graph_edges`)
	require.NoError(t, err)
	defer rows.Close()
	var out []graphRow
	for rows.Next() {
		var r graphRow
		require.NoError(t, rows.Scan(&r.Table, &r.ID, &r.Label, &r.Source, &r.Target, &r.Properties, &r.Validity))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	sort.Slice(out, func(i, j int) bool {
		if out[i].Table != out[j].Table {
			return out[i].Table < out[j].Table
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// tupleVersions maps each graph row's id to the transaction that wrote its
// current version (xmin). A row a pass left alone keeps its xmin.
func (f *writerFixture) tupleVersions(t *testing.T, ctx context.Context) map[string]string {
	t.Helper()
	rows, err := f.graph.pool.Query(ctx, `
		SELECT 'node:' || id, xmin::text FROM graph_nodes
		UNION ALL
		SELECT 'edge:' || id, xmin::text FROM graph_edges`)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, xmin string
		require.NoError(t, rows.Scan(&id, &xmin))
		out[id] = xmin
	}
	require.NoError(t, rows.Err())
	return out
}

// fullRebuild is the reference the incremental rebuild must match: clear
// every row the project stream owns in its scope, then write the projection
// from nothing.
func (f *writerFixture) fullRebuild(t *testing.T, ctx context.Context, proj *platstore.Project) {
	t.Helper()
	scope := contextgraph.Scope{Workspace: proj.WorkspaceID, Project: proj.ID, Stream: writerStream}.Properties()
	_, err := f.graph.DeleteEdgesByLabelInScope(ctx, scope, projectEdgeLabels...)
	require.NoError(t, err)
	_, err = f.graph.DeleteNodesByLabelInScope(ctx, scope, projectNodeLabels...)
	require.NoError(t, err)
	f.materialize(t, ctx, proj)
}

// An incremental rebuild over a graph that already holds an older projection
// leaves exactly the rows a rebuild from nothing writes: rows that no longer
// project are gone, changed rows carry their new values, and another
// project's rows are untouched.
func TestIncrementalRebuildMatchesAFullRebuild(t *testing.T) {
	f := newWriterFixture(t)
	ctx := t.Context()
	for _, c := range []struct{ id, text string }{
		{"c-memory", "content memory"}, {"c-wording", "wording"}, {"c-review", "review"},
	} {
		require.NoError(t, f.terms.AddConcept(ctx, termtypes.Concept{
			ID: c.id, Terms: []termtypes.Term{{Text: c.text, Locale: "en", Status: model.TermApproved}},
		}))
	}
	docs := f.seedProject(t, ctx, "docs-site", "docs", "docs", "The content memory recycles wording.")
	app := f.seedProject(t, ctx, "app", "web", "web", "Content memory in the app.")

	// More blocks than one upsert statement carries, across two items, with
	// decisions on some of them.
	writeBlocks := func(item string, n int, text func(int) string) {
		t.Helper()
		blocks := make([]*model.Block, n)
		for i := range blocks {
			b := &model.Block{ID: fmt.Sprintf("%s-%04d", item, i), Translatable: true}
			b.SetSourceText(text(i))
			blocks[i] = b
		}
		require.NoError(t, f.content.StoreBlocksForItem(ctx, docs.ID, writerStream, item, blocks))
	}
	require.NoError(t, f.content.StoreItem(ctx, docs.ID, writerStream, &platstore.Item{
		ProjectID: docs.ID, Name: "guide.json", Format: "json", ItemType: "file", CollectionID: docs.ID + "-docs",
	}))
	writeBlocks("docs.json", upsertChunk+20, func(i int) string {
		return fmt.Sprintf("Block %d keeps its wording in the content memory.", i)
	})
	writeBlocks("guide.json", 40, func(i int) string { return fmt.Sprintf("Guide %d asks for a review.", i) })
	decisions, ok := f.content.(platstore.DecisionStore)
	require.True(t, ok)
	decide := func(item, unit, revision string) {
		t.Helper()
		_, err := decisions.UpsertUnitDecisions(ctx, docs.ID, writerStream, []venue.UnitDecision{{
			ItemName: item, Unit: unit, Variant: "nb",
			Status: "established", ReviewState: "approved", Revision: revision, Basis: "r:aaaaaaaaaaaaaaaa",
		}})
		require.NoError(t, err)
	}
	decide("docs.json", "docs.json-0001", "r:1111111111111111")
	decide("guide.json", "guide.json-0002", "r:2222222222222222")

	f.materialize(t, ctx, docs)
	f.materialize(t, ctx, app)
	before := f.graphRows(t, ctx)

	// Change what the project holds: one item goes, the other's wording moves
	// between concepts, a decision is revised, a concept is added and the
	// project is renamed.
	require.NoError(t, f.content.DeleteItem(ctx, docs.ID, writerStream, "guide.json"))
	writeBlocks("docs.json", upsertChunk+10, func(i int) string {
		if i%2 == 0 {
			return fmt.Sprintf("Block %d is up for review.", i)
		}
		return fmt.Sprintf("Block %d keeps its wording in the content memory.", i)
	})
	decide("docs.json", "docs.json-0001", "r:3333333333333333")
	require.NoError(t, f.terms.AddConcept(ctx, termtypes.Concept{
		ID: "c-block", Terms: []termtypes.Term{{Text: "block", Locale: "en", Status: model.TermApproved}},
	}))
	docs.Name = "documentation"
	require.NoError(t, f.content.UpdateProject(ctx, docs))

	f.materialize(t, ctx, docs)
	incremental := f.graphRows(t, ctx)
	require.NotEqual(t, before, incremental, "the changes reach the graph")

	f.fullRebuild(t, ctx, docs)
	full := f.graphRows(t, ctx)
	assert.Equal(t, full, incremental, "an incremental rebuild leaves what a rebuild from nothing leaves")

	appBlocks, err := f.graph.FindNodes(ctx, contextgraph.NodeBlock, map[string]string{contextgraph.PropProject: app.ID})
	require.NoError(t, err)
	assert.Len(t, appBlocks, 1, "another project's rows stand")
}

// A rebuild over unchanged state writes no row: every stored row keeps the
// version the previous pass left, so the pass costs reads and no writes.
func TestUnchangedRebuildWritesNothing(t *testing.T) {
	f := newWriterFixture(t)
	ctx := t.Context()
	require.NoError(t, f.terms.AddConcept(ctx, termtypes.Concept{
		ID: "c-memory", Terms: []termtypes.Term{{Text: "content memory", Locale: "en", Status: model.TermApproved}},
	}))
	proj := f.seedProject(t, ctx, "docs-site", "docs", "docs", "The content memory recycles wording.")
	f.materialize(t, ctx, proj)
	before := f.tupleVersions(t, ctx)
	require.NotEmpty(t, before)

	f.materialize(t, ctx, proj)
	assert.Equal(t, before, f.tupleVersions(t, ctx), "an unchanged rebuild rewrites no row")
}

// Two rebuilds of one scope at once both succeed and leave one projection:
// the second waits for the first rather than deadlocking with it.
func TestConcurrentRebuildsOfOneScope(t *testing.T) {
	f := newWriterFixture(t)
	ctx := t.Context()
	require.NoError(t, f.terms.AddConcept(ctx, termtypes.Concept{
		ID: "c-memory", Terms: []termtypes.Term{{Text: "content memory", Locale: "en", Status: model.TermApproved}},
	}))
	proj := f.seedProject(t, ctx, "docs-site", "docs", "docs", "The content memory recycles wording.")
	blocks := make([]*model.Block, upsertChunk+1)
	for i := range blocks {
		b := &model.Block{ID: fmt.Sprintf("b%04d", i), Translatable: true}
		b.SetSourceText(fmt.Sprintf("Block %d keeps its wording in the content memory.", i))
		blocks[i] = b
	}
	require.NoError(t, f.content.StoreBlocksForItem(ctx, proj.ID, writerStream, "docs.json", blocks))

	in := ProjectSubgraph{
		Content: f.content, Terms: f.terms, WorkspaceID: proj.WorkspaceID,
		ProjectID: proj.ID, ProjectName: proj.Name, Stream: writerStream,
	}
	errs := make(chan error, 4)
	for range 4 {
		go func() {
			_, err := MaterializeProjectContextGraph(ctx, f.graph, in)
			errs <- err
		}()
	}
	for range 4 {
		require.NoError(t, <-errs)
	}
	got := f.graphRows(t, ctx)
	f.fullRebuild(t, ctx, proj)
	assert.Equal(t, f.graphRows(t, ctx), got)
}
