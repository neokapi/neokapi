//go:build !js

package host_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/facetest"
)

// navFixture is the conformance fixture, extracted, with an App bound to it.
func navFixture(t *testing.T) (*host.App, facetest.Project, host.Command) {
	t.Helper()
	p := facetest.Write(t)
	a := &host.App{}
	a.InitRegistries()
	t.Cleanup(a.Shutdown)
	return a, p, hostCommand(t, t.Context(), "context-nav", p)
}

// storeDigest fingerprints everything a navigation question must leave as it
// found it: the block cache, the decision ledger and its views, the terms
// store, the voice profiles and their revisions, the context graph and the
// operation log. The text index the wording search reconciles
// (block_texts) is left out: it is the search's own index, built before a
// search by design (Note: Context graph, "Finding a term inside blocks").
func storeDigest(t *testing.T, a *host.App, p facetest.Project) string {
	t.Helper()
	db, err := a.ProjectDB(t.Context(), filepath.Dir(p.Recipe))
	require.NoError(t, err)
	h := sha256.New()
	dump := func(s *storage.DB, query string) {
		rows, err := s.QueryContext(t.Context(), query)
		require.NoError(t, err, query)
		defer rows.Close()
		cols, err := rows.Columns()
		require.NoError(t, err)
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			require.NoError(t, rows.Scan(ptrs...))
			_, _ = fmt.Fprintf(h, "%v\x00", vals)
		}
		require.NoError(t, rows.Err())
	}
	dump(db.Projection(), `SELECT hash, collection, translatable, payload FROM blocks ORDER BY hash`)
	dump(db.Projection(), `SELECT kind, block_hash, payload FROM overlays ORDER BY kind, block_hash`)
	dump(db.Raw(), `SELECT id, revoked, payload FROM unit_decision ORDER BY id`)
	dump(db.Raw(), `SELECT checkout, scope, unit, variant FROM unit_view ORDER BY 1, 2, 3, 4`)
	dump(db.Raw(), `SELECT id, definition, updated_at FROM tb_concepts ORDER BY id`)
	dump(db.Raw(), `SELECT id, version, updated_at FROM voice_profiles ORDER BY id`)
	dump(db.Raw(), `SELECT profile_id, version, created_at FROM voice_profile_versions ORDER BY 1, 2`)
	dump(db.Graph(), `SELECT seq, id, kind FROM workspace_ops ORDER BY seq`)
	dump(db.Graph(), `SELECT id, label, properties FROM graph_nodes ORDER BY id`)
	dump(db.Graph(), `SELECT id, label, properties FROM graph_edges ORDER BY id`)
	return hex.EncodeToString(h.Sum(nil))
}

// blockKeyOf finds the content key of the fixture block whose text contains
// needle, through the navigation API itself: the document's blocks.
func blockKeyOf(t *testing.T, a *host.App, cmd host.Command, document, needle string) string {
	t.Helper()
	ans, err := a.ContextNeighbours(t.Context(), cmd, contextnav.NeighboursRequest{
		Node: contextnav.Ref{Kind: contextnav.KindDocument, ID: document},
	})
	require.NoError(t, err)
	for _, s := range ans.Shelves {
		for _, it := range s.Items {
			if it.Ref.Kind == contextnav.KindBlock && strings.Contains(it.Text, needle) {
				return it.Ref.ID
			}
		}
	}
	t.Fatalf("no block in %s holds %q", document, needle)
	return ""
}

func shelf(t *testing.T, shelves []contextnav.Shelf, relation string) contextnav.Shelf {
	t.Helper()
	for _, s := range shelves {
		if s.Relation == relation {
			return s
		}
	}
	t.Fatalf("no %q shelf in %+v", relation, shelves)
	return contextnav.Shelf{}
}

func TestContextNeighboursOfAConcept(t *testing.T) {
	a, p, cmd := navFixture(t)
	before := storeDigest(t, a, p)

	ans, err := a.ContextNeighbours(t.Context(), cmd, contextnav.NeighboursRequest{
		Node: contextnav.Ref{Kind: contextnav.KindConcept, ID: "c-memory"},
	})
	require.NoError(t, err)
	assert.Equal(t, "content memory", ans.Subject.Ref.Label, "labelled by the spelling the project keeps")

	used := shelf(t, ans.Shelves, "used_in")
	assert.Equal(t, 2, used.Total, "the guide and the legacy page each use the concept once")
	docs := []string{}
	for _, it := range used.Items {
		docs = append(docs, it.Document)
	}
	assert.ElementsMatch(t, []string{"docs/guide.md", "docs/legacy.md"}, docs)

	points := shelf(t, ans.Shelves, "sits_at")
	require.Len(t, points.Items, 1)
	assert.Equal(t, "support/docs", points.Items[0].Ref.ID)
	assert.Equal(t, 2, points.Items[0].Weight)
	assert.NotContains(t, shelf(t, ans.Shelves, "decided").Note, "does not read", "the decisions on the blocks using it come from the ledger")

	assert.Equal(t, before, storeDigest(t, a, p), "neighbours wrote nothing")
}

func TestContextNeighboursOfABlockAndPaging(t *testing.T) {
	a, p, cmd := navFixture(t)
	key := blockKeyOf(t, a, cmd, "docs/legacy.md", "translation memory")
	before := storeDigest(t, a, p)

	ans, err := a.ContextNeighbours(t.Context(), cmd, contextnav.NeighboursRequest{Node: contextnav.Ref{Kind: contextnav.KindBlock, ID: key}})
	require.NoError(t, err)
	terms := shelf(t, ans.Shelves, "uses_term")
	require.Len(t, terms.Items, 1)
	assert.Equal(t, "c-memory", terms.Items[0].Ref.ID)
	assert.Equal(t, "deprecated", terms.Items[0].Status, "the block reached for the retired spelling")
	assert.Equal(t, "support/docs", shelf(t, ans.Shelves, "sits_at").Items[0].Ref.ID)
	assert.Equal(t, 1, shelf(t, ans.Shelves, "same_document").Total, "the page's heading is its one neighbour")
	require.NotNil(t, ans.Content, "a block's page carries its text")
	assert.Contains(t, ans.Content.Source.Text, "translation memory")
	assert.Equal(t, "en", ans.Content.Source.Locale)
	assert.NotContains(t, shelf(t, ans.Shelves, "previous_versions").Note, "does not read", "the project reads its content memory's version chain")
	assert.Empty(t, shelf(t, ans.Shelves, "blessed_by").Note, "the project reads its decision ledger")

	// One shelf, paged.
	page, err := a.ContextNeighbours(t.Context(), cmd, contextnav.NeighboursRequest{
		Node: contextnav.Ref{Kind: contextnav.KindConcept, ID: "c-memory"}, Relation: "used_in", Limit: 1, Offset: 1,
	})
	require.NoError(t, err)
	require.Len(t, page.Shelves, 1)
	assert.Equal(t, 2, page.Shelves[0].Total)
	assert.Equal(t, 1, page.Shelves[0].Offset)
	assert.Len(t, page.Shelves[0].Items, 1)

	assert.Equal(t, before, storeDigest(t, a, p), "neighbours wrote nothing")
}

func TestContextNeighboursOfAPointAndAVoice(t *testing.T) {
	a, p, cmd := navFixture(t)
	before := storeDigest(t, a, p)

	ans, err := a.ContextNeighbours(t.Context(), cmd, contextnav.NeighboursRequest{Node: contextnav.Ref{Kind: contextnav.KindPoint, ID: "support/docs"}})
	require.NoError(t, err)
	holds := shelf(t, ans.Shelves, "holds")
	require.Len(t, holds.Items, 1)
	assert.Equal(t, "Docs", holds.Items[0].Ref.ID)
	assert.Equal(t, 4, holds.Items[0].Weight, "two pages, a heading and a paragraph each")

	def, err := a.ContextNeighbours(t.Context(), cmd, contextnav.NeighboursRequest{Node: contextnav.Ref{Kind: contextnav.KindPoint}})
	require.NoError(t, err)
	assert.Equal(t, "App", shelf(t, def.Shelves, "holds").Items[0].Ref.ID, "the App collection sits at the project default")

	assert.Equal(t, before, storeDigest(t, a, p), "neighbours wrote nothing")
}

func TestContextSimilar(t *testing.T) {
	a, p, cmd := navFixture(t)
	guide := blockKeyOf(t, a, cmd, "docs/guide.md", "content memory")
	before := storeDigest(t, a, p)

	byTerms, err := a.ContextSimilar(t.Context(), cmd, contextnav.SimilarRequest{Block: guide, Mode: contextnav.SimilarTerms})
	require.NoError(t, err)
	require.Len(t, byTerms.Shelf.Items, 1)
	assert.Equal(t, "docs/legacy.md", byTerms.Shelf.Items[0].Document, "the legacy page uses the same concept")

	atPoint, err := a.ContextSimilar(t.Context(), cmd, contextnav.SimilarRequest{Block: guide, Mode: contextnav.SimilarPoint})
	require.NoError(t, err)
	for _, it := range atPoint.Shelf.Items {
		assert.Equal(t, "support/docs", it.Point)
		assert.NotEqual(t, guide, it.Ref.ID, "a block is not like itself")
	}
	assert.NotEmpty(t, atPoint.Shelf.Items)

	wording, err := a.ContextSimilar(t.Context(), cmd, contextnav.SimilarRequest{Block: guide, Mode: contextnav.SimilarWording})
	require.NoError(t, err)
	assert.True(t, wording.Approximate)
	require.NotEmpty(t, wording.Shelf.Items, "the legacy page shares the word memory")
	assert.Equal(t, "docs/legacy.md", wording.Shelf.Items[0].Document)

	assert.Equal(t, before, storeDigest(t, a, p), "similar wrote nothing")
}

func TestContextMap(t *testing.T) {
	a, p, cmd := navFixture(t)
	before := storeDigest(t, a, p)

	m, err := a.ContextMap(t.Context(), cmd, contextnav.MapRequest{})
	require.NoError(t, err)
	byPoint := map[string]contextnav.Tile{}
	for _, tile := range m.Tiles {
		byPoint[tile.Point] = tile
	}
	assert.Equal(t, 4, byPoint["support/docs"].Blocks)
	assert.Equal(t, 3, byPoint[""].Blocks, "the app catalog's three strings sit at the project default")
	assert.Equal(t, 7, m.Blocks)
	require.NotNil(t, byPoint["support/docs"].Health.Stale, "the local project grades its decisions per file")
	assert.Zero(t, *byPoint["support/docs"].Health.Stale, "the fixture records no decision")
	require.NotNil(t, byPoint["support/docs"].Health.AwaitingReview)
	assert.Zero(t, *byPoint["support/docs"].Health.AwaitingReview)
	for _, u := range m.Unavailable {
		assert.NotContains(t, u, "stale", "only the measures the project cannot give are listed")
	}

	zoom, err := a.ContextMap(t.Context(), cmd, contextnav.MapRequest{Zoom: true, Point: "support/docs"})
	require.NoError(t, err)
	docs := map[string]int{}
	for _, tile := range zoom.Tiles {
		docs[tile.Ref.ID] = tile.Blocks
	}
	assert.Equal(t, map[string]int{"docs/guide.md": 2, "docs/legacy.md": 2}, docs)

	assert.Equal(t, before, storeDigest(t, a, p), "the map wrote nothing")
}

func TestContextNavOverMCPIsTheHostAnswer(t *testing.T) {
	a, p, cmd := navFixture(t)
	want, err := a.ContextNeighbours(t.Context(), cmd, contextnav.NeighboursRequest{Node: contextnav.Ref{Kind: contextnav.KindConcept, ID: "c-memory"}})
	require.NoError(t, err)

	session := mcpSession(t, a)
	res, err := session.CallTool(t.Context(), mcpCall("context_neighbours", map[string]any{"node": "term:c-memory", "project": p.Recipe}))
	require.NoError(t, err)
	require.False(t, res.IsError, "%+v", res.Content)
	var got contextnav.NeighboursAnswer
	require.NoError(t, json.Unmarshal(structuredJSON(t, res), &got))
	assert.Equal(t, want, &got)

	wantMap, err := a.ContextMap(t.Context(), cmd, contextnav.MapRequest{})
	require.NoError(t, err)
	res, err = session.CallTool(t.Context(), mcpCall("context_map", map[string]any{"project": p.Recipe}))
	require.NoError(t, err)
	require.False(t, res.IsError, "%+v", res.Content)
	var gotMap contextnav.MapSummary
	require.NoError(t, json.Unmarshal(structuredJSON(t, res), &gotMap))
	assert.Equal(t, wantMap, &gotMap)
}

func mcpCall(name string, args map[string]any) *mcp.CallToolParams {
	return &mcp.CallToolParams{Name: name, Arguments: args}
}

// A block with no term uses says why: either no term matched its text, or the
// project's terms store holds no concept at all. The server answers alike
// (bowrain/server TestContextNeighbours_ABlockPageListsTermsAddedAfterThePush).
func TestContextNeighboursOfABlockSayWhyNoTermIsListed(t *testing.T) {
	a, p, cmd := navFixture(t)
	key := blockKeyOf(t, a, cmd, "docs/legacy.md", "Legacy")

	ans, err := a.ContextNeighbours(t.Context(), cmd, contextnav.NeighboursRequest{Node: contextnav.Ref{Kind: contextnav.KindBlock, ID: key}})
	require.NoError(t, err)
	terms := shelf(t, ans.Shelves, "uses_term")
	assert.Empty(t, terms.Items)
	assert.Empty(t, terms.Empty, "the store holds terms; none is in the heading")

	db, err := a.ProjectDB(t.Context(), filepath.Dir(p.Recipe))
	require.NoError(t, err)
	concepts, err := db.Terms().Concepts(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, concepts)
	for _, c := range concepts {
		require.NoError(t, db.Terms().DeleteConcept(t.Context(), c.ID))
	}
	ans, err = a.ContextNeighbours(t.Context(), cmd, contextnav.NeighboursRequest{Node: contextnav.Ref{Kind: contextnav.KindBlock, ID: key}})
	require.NoError(t, err)
	terms = shelf(t, ans.Shelves, "uses_term")
	assert.Empty(t, terms.Items)
	assert.Equal(t, contextnav.EmptyNoTerms, terms.Empty, "a store with no concept is not a block with no match")
}

// A term added after the last extraction is listed on the block pages that use
// it, and a term removed leaves them. The terms change through the projector,
// the path `kapi terms`, `kapi context review --keep` and an import take, and
// no extraction runs between. The server answers alike
// (bowrain/server TestContextNeighbours_ABlockPageListsTermsAddedAfterThePush).
func TestContextNeighboursOfABlockFollowTheTerms(t *testing.T) {
	a, p, cmd := navFixture(t)
	root := filepath.Dir(p.Recipe)
	key := blockKeyOf(t, a, cmd, "docs/legacy.md", "Legacy")
	termsOf := func() []string {
		t.Helper()
		ans, err := a.ContextNeighbours(t.Context(), cmd, contextnav.NeighboursRequest{Node: contextnav.Ref{Kind: contextnav.KindBlock, ID: key}})
		require.NoError(t, err)
		ids := []string{}
		for _, it := range shelf(t, ans.Shelves, "uses_term").Items {
			ids = append(ids, it.Ref.ID)
		}
		return ids
	}
	require.Empty(t, termsOf(), "no term is in the heading yet")

	w, err := a.Projector(t.Context(), root)
	require.NoError(t, err)
	require.NoError(t, w.Terms().AddConcept(t.Context(), termtypes.Concept{
		ID:    "c-legacy",
		Terms: []termtypes.Term{{Text: "Legacy", Locale: "en", Status: model.TermApproved}},
	}))
	assert.Equal(t, []string{"c-legacy"}, termsOf(), "the next read rebuilt the heading's term uses")

	proj, err := project.LoadWithOptions(p.Recipe, project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	rebuilt, err := a.RefreshContextGraph(t.Context(), root, proj)
	require.NoError(t, err)
	assert.False(t, rebuilt, "a graph already in step with the terms is left as it is")

	require.NoError(t, w.Terms().DeleteConcept(t.Context(), "c-legacy"))
	assert.Empty(t, termsOf(), "a removed term leaves the page")
}
