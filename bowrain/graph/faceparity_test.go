package graph

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	blockwire "github.com/neokapi/neokapi/bowrain/store/blockstore"
	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/contextnav"
	coregraph "github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	fwproject "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host/facetest/fixture"
)

// The platform leg of the face parity contract.
//
// The local faces read a term's usage off the uses_term edges their own
// extraction wrote, and host/facetest records the number. The platform's
// concept page reads the same edges off the workspace graph the server writer
// produces, so the record can hold the server to the same count: the fixture's
// extracted blocks are stored as one pushed project, the workspace vocabulary
// is seeded with the fixture's concepts, the writer materializes, and the
// per-term counts read back through contextgraph.UsesByProject are compared
// against what the record says every local face reports.

// usesFacts is the part of a TermFacts row the graph answers for.
type usesFacts struct{ uses, blocks int }

func TestFaceParity_ServerGraphMatchesTheRecord(t *testing.T) {
	p := fixture.Write(t)
	f := newWriterFixture(t)
	ctx := t.Context()
	want := fixture.Golden(t)

	for _, c := range fixture.Concepts() {
		require.NoError(t, f.terms.AddConcept(ctx, c))
	}
	proj := f.pushFixture(t, ctx, p)
	require.Positive(t, f.materialize(t, ctx, proj))

	got := map[[2]string]usesFacts{}
	scope := contextgraph.Scope{Workspace: writerWorkspace, Project: proj.ID}
	for _, c := range fixture.Concepts() {
		rollup, err := contextgraph.UsesByProject(ctx, f.graph, scope, c.ID, coregraph.Scope{})
		require.NoError(t, err)
		for _, pu := range rollup {
			for _, tu := range pu.Terms {
				got[[2]string{c.ID, tu.Term}] = usesFacts{uses: tu.Occurrences, blocks: tu.Blocks}
			}
		}
	}

	require.NotEmpty(t, want.ContextSearch.Terms, "the record has terms to agree about")
	for _, term := range want.ContextSearch.Terms {
		key := [2]string{term.ConceptID, term.Term}
		assert.Equal(t, usesFacts{uses: term.Uses, blocks: term.UseBlocks}, got[key],
			"%s/%q: the server's edges count what the record says every local face counts", term.ConceptID, term.Term)
	}
}

// The navigation questions, asked of the server's own sources over the pushed
// fixture, answer what the record says every local face answers.
func TestFaceParity_ServerNavigationMatchesTheRecord(t *testing.T) {
	p := fixture.Write(t)
	f := newWriterFixture(t)
	ctx := t.Context()
	want := fixture.Golden(t)

	for _, c := range fixture.Concepts() {
		require.NoError(t, f.terms.AddConcept(ctx, c))
	}
	proj := f.pushFixture(t, ctx, p)
	require.Positive(t, f.materialize(t, ctx, proj))

	src, err := NavSources(ctx, f.content, f.graph, writerWorkspace, proj.ID, writerStream)
	require.NoError(t, err)
	// The slices read the coordinate rows the push filled: they were
	// resolved under the governance document the stream holds.
	require.NotNil(t, src.CoordinateIndex)
	digest, files, err := src.CoordinateIndex.CoordinateState(ctx)
	require.NoError(t, err)
	assert.Equal(t, src.Coordinates.CoordinateDigest(), digest)
	assert.Equal(t, 3, files, "one row set per file the map counts")
	before := f.navDigest(t, ctx, proj.ID)
	assert.Equal(t, want.Nav, fixture.NavFactsFrom(fixture.AskNav(t, ctx, src)),
		"the server walks the graph the record describes")
	assert.Equal(t, before, f.navDigest(t, ctx, proj.ID), "navigation wrote nothing")
}

// The impact question, asked of the server's own sources and governance over
// the pushed fixture, predicts what the record says every local face
// predicts: the same collections re-governed, priced alike.
func TestFaceParity_ServerImpactMatchesTheRecord(t *testing.T) {
	p := fixture.Write(t)
	f := newWriterFixture(t)
	ctx := t.Context()
	want := fixture.Golden(t)

	for _, c := range fixture.Concepts() {
		require.NoError(t, f.terms.AddConcept(ctx, c))
	}
	proj := f.pushFixture(t, ctx, p)
	require.Positive(t, f.materialize(t, ctx, proj))

	src, err := NavSources(ctx, f.content, f.graph, writerWorkspace, proj.ID, writerStream)
	require.NoError(t, err)
	src.Governance = ImpactGovernance{Content: f.content, Binding: jobs.TranslateBinding{
		Store: f.content, Terms: f.terms, Project: proj, WorkspaceID: writerWorkspace,
		ProjectID: proj.ID, Stream: writerStream,
	}}
	before := f.navDigest(t, ctx, proj.ID)
	ans, err := contextnav.Impact(ctx, src, fixture.NavImpactChange())
	require.NoError(t, err)
	assert.Equal(t, want.Impact, fixture.ImpactFactsFrom(ans), "the server predicts what the record says")
	assert.Equal(t, before, f.navDigest(t, ctx, proj.ID), "impact wrote nothing")

	move, err := contextnav.Impact(ctx, src, contextnav.Change{Kind: contextnav.ChangeMove, Collection: "App", To: fixture.NavPoint})
	require.NoError(t, err)
	assert.False(t, move.Evaluated, "without the project's operation log the server resolves no move")
}

// Explain, asked of the server's own sources over the pushed fixture and the
// governance document its push carried, traces what the record says every
// local face traces: the same point, the same winning voice and terms, the
// same layers.
func TestFaceParity_ServerExplainMatchesTheRecord(t *testing.T) {
	p := fixture.Write(t)
	f := newWriterFixture(t)
	ctx := t.Context()
	want := fixture.Golden(t)

	proj := f.pushFixture(t, ctx, p)
	src, err := NavSources(ctx, f.content, f.graph, writerWorkspace, proj.ID, writerStream)
	require.NoError(t, err)
	ans, err := contextnav.Explain(ctx, src, contextnav.ExplainRequest{Path: fixture.ExplainPath})
	require.NoError(t, err)
	assert.Equal(t, want.Governance.Explain, fixture.ExplainFactsFrom(ans), "the server traces what the record says")
}

// navDigest counts what a navigation question must leave as it found it on
// the server: the project's blocks, its decisions and its graph rows.
func (f *writerFixture) navDigest(t *testing.T, ctx context.Context, projectID string) [3]int {
	t.Helper()
	blocks, err := f.content.GetBlocks(ctx, platstore.BlockQuery{ProjectID: projectID, Stream: writerStream})
	require.NoError(t, err)
	ds, ok := f.content.(platstore.DecisionStore)
	require.True(t, ok, "the Postgres store keeps the decision ledger")
	decisions, err := ds.ListUnitDecisions(ctx, projectID, writerStream)
	require.NoError(t, err)
	nodes, err := f.graph.FindNodes(ctx, contextgraph.NodeBlock, map[string]string{contextgraph.PropProject: projectID})
	require.NoError(t, err)
	return [3]int{len(blocks), len(decisions), len(nodes)}
}

// pushFixture stores the fixture's extracted blocks as one project on the
// server, collection by collection and document by document, the way a push
// lands them: the blocks the local faces counted are the blocks the server
// writer reads.
func (f *writerFixture) pushFixture(t *testing.T, ctx context.Context, p fixture.Project) *platstore.Project {
	t.Helper()
	// The recipe as the local faces hold it once they imported the project's
	// context: the import binds the stored voice as defaults.voice.
	require.NoError(t, fwproject.BindVoice(ctx, p.Recipe, "", fixture.VoiceID))
	recipe, err := fwproject.Load(p.Recipe)
	require.NoError(t, err)

	proj := &platstore.Project{
		Name:                  recipe.Name,
		DefaultSourceLanguage: "en",
		TargetLanguages:       recipe.Defaults.TargetLanguages,
		WorkspaceID:           writerWorkspace,
		DefaultStream:         writerStream,
		Properties:            map[string]string{},
	}
	require.NoError(t, f.content.CreateProject(ctx, proj))

	collections := map[string]bool{}
	byDocument := map[string][]*model.Block{}
	var order []string
	for _, eb := range fixture.Extract(t, p) {
		collID := proj.ID + "-" + eb.Collection
		if !collections[eb.Collection] {
			collections[eb.Collection] = true
			// The collection carries the point the recipe resolves it to, as a
			// push records it, so the server places it where the local faces
			// do.
			coords := map[string]string{}
			if rc, rerr := recipe.ResolveGovernance(eb.Collection); rerr == nil {
				if ref := rc.Ref(); ref.Profile != "" || ref.Channel != "" {
					coords[fwproject.ProductAxis], coords[fwproject.ChannelAxis] = ref.Profile, ref.Channel
				}
			}
			require.NoError(t, f.content.CreateCollection(ctx, &platstore.Collection{
				ID:        collID,
				ProjectID: proj.ID,
				Name:      eb.Collection,
				Kind:      platstore.CollectionUploaded,
				Stream:    writerStream,
				Context:   coords,
				Owner:     venue.ContextOwnerRecipe,
			})) //nolint:exhaustruct // the writer reads name, context and stream
		}
		if _, seen := byDocument[eb.Document]; !seen {
			order = append(order, eb.Document)
			require.NoError(t, f.content.StoreItem(ctx, proj.ID, writerStream, &platstore.Item{
				ProjectID: proj.ID, Name: eb.Document, Format: "file", ItemType: "file",
				CollectionID: collID,
			}))
		}
		blk := model.NewRunsBlock(eb.Block.ID, eb.Block.SourceRuns())
		blk.Translatable = eb.Block.Translatable
		byDocument[eb.Document] = append(byDocument[eb.Document], blk)
	}
	for _, doc := range order {
		require.NoError(t, f.content.StoreBlocksForItem(ctx, proj.ID, writerStream, doc, byDocument[doc]))
	}
	f.pushGovernance(t, ctx, proj.ID, recipe)
	// The coordinate rows a push fills after it commits.
	require.NoError(t, blockwire.RefreshItemCoordinates(ctx, f.content, proj.ID, writerStream))
	return proj
}

// pushGovernance stores the recipe's governance document for the stream, on a
// push's transaction, as a push that carries it lands it.
func (f *writerFixture) pushGovernance(t *testing.T, ctx context.Context, projectID string, recipe *fwproject.KapiProject) {
	t.Helper()
	doc, digest, err := fwproject.EncodeGovernance(recipe)
	require.NoError(t, err)
	applier, ok := f.content.(platstore.PushApplyStore)
	require.True(t, ok, "the Postgres store applies a push")
	require.NoError(t, applier.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		w, ok := tx.(platstore.GovernanceWriter)
		require.True(t, ok, "a push's transaction writes the governance document")
		return w.PutProjectGovernance(ctx, &platstore.ProjectGovernance{
			ProjectID: projectID, Stream: writerStream, Digest: digest, Document: doc,
		})
	}))
}
