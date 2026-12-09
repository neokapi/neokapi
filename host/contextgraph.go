package host

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"sort"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/contextgraph"
	coreg "github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/occurrence"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/state"
	graphstore "github.com/neokapi/neokapi/host/storage/graph"
	"github.com/neokapi/neokapi/terms"
)

// ProjectScope is the scope tuple a project's context-graph rows are written
// under.
//
// Locally the dimensions are pinned: the store IS one project, so there is no
// workspace to name and no stream to distinguish. The project dimension is
// carried anyway, because the ids have to be the qualified scheme for a local
// subgraph and a server one to describe the same world.
//
// The dimension is project.Identity: the recipe's stable `id:`, falling back to
// its `name:` for a recipe that carries none. Keying on the id keeps a rename
// out of the graph, and gives two checkouts of one recipe one scope. A recipe
// stating neither leaves the dimension empty, which is the honest answer where
// there is no identity to state.
func ProjectScope(proj *project.KapiProject) contextgraph.Scope {
	if proj == nil {
		return contextgraph.Scope{}
	}
	return contextgraph.Scope{Project: proj.Identity()}
}

// MaterializeContextGraph rebuilds the project's context graph and reports the
// number of edges written. The graph holds term occurrences, collection
// membership, the coordinates governing them, and the unit-state records
// blessing their translations.
//
// This is the App entry point, using the memoized project graph handle. The
// shared body is materializeContextGraph; MaterializeContextGraphInDB is the
// same work for an embedding host that holds a project store but not an App.
func (a *App) MaterializeContextGraph(ctx context.Context, root string, proj *project.KapiProject) (int, error) {
	g, err := a.ProjectGraph(ctx, root)
	if err != nil {
		return 0, err
	}
	db, err := a.ProjectDB(ctx, root)
	if err != nil {
		return 0, err
	}
	return stampedMaterialize(ctx, db, func() (int, error) {
		return materializeContextGraph(ctx, g, ProjectScope(proj), proj, projector.TermsView(db), a.projectBlocksAutocommit(db), db.Work())
	})
}

// MaterializeContextGraphInDB rebuilds the context graph for an already-open
// project store. It is the reuse seam for an embedding host that drives
// extraction directly and holds a project store but not an App (the desktop's
// Re-extract), so the graph can stay in step with the block cache on that
// surface the same way `kapi up` keeps it in step. A closed store is a no-op.
//
// The rows land wherever the store's graph pool is: the workspace database for
// a project bound to a workspace, the checkout's own projection otherwise.
func MaterializeContextGraphInDB(ctx context.Context, db *projectdb.DB, proj *project.KapiProject) (int, error) {
	if db == nil || db.Graph() == nil {
		return 0, nil
	}
	g, err := graphstore.NewSQLiteGraphStore(db.Graph())
	if err != nil {
		return 0, fmt.Errorf("materialize context graph: open graph: %w", err)
	}
	return stampedMaterialize(ctx, db, func() (int, error) {
		return materializeContextGraph(ctx, g, ProjectScope(proj), proj, projector.TermsView(db), db.BlocksAutocommit(), db.Work())
	})
}

// stampedMaterialize runs one rebuild and records the terms it was computed
// from (projectdb.MetaGraphTermsFingerprint), so RefreshContextGraph can tell
// when a terms change has left the uses_term edges behind.
//
// The fingerprint is read before the rebuild. A terms write that lands during
// the rebuild then leaves a stamp that differs from the store, and the next
// read rebuilds again. A failed stamp write is not an error: with no stamp, the
// next read rebuilds.
func stampedMaterialize(ctx context.Context, db *projectdb.DB, rebuild func() (int, error)) (int, error) {
	fp, ferr := termsFingerprint(ctx, db)
	n, err := rebuild()
	if err != nil || ferr != nil {
		return n, err
	}
	_ = db.PutMeta(ctx, projectdb.MetaGraphTermsFingerprint, fp)
	return n, nil
}

// termsFingerprint is the project's terms store's fingerprint
// (terms.SQLiteStore.Fingerprint). A store with no terms subsystem has none.
func termsFingerprint(ctx context.Context, db *projectdb.DB) (string, error) {
	if db == nil || db.Terms() == nil {
		return "", projectdb.ErrNoStore
	}
	return db.Terms().Fingerprint(ctx)
}

// refreshContextGraphQuietly brings the graph's term uses up to the terms after
// a write that may have changed them, such as an import, so the next read finds
// them current and writes nothing. A recipe that does not load, or a rebuild
// that fails, leaves the rebuild to that read.
func (a *App) refreshContextGraphQuietly(ctx context.Context, layout project.Layout) {
	proj, err := project.LoadWithOptions(layout.RecipePath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return
	}
	_, _ = a.RefreshContextGraph(ctx, layout.Root, proj)
}

// RefreshContextGraph rebuilds the project's context graph when its terms have
// changed since the graph was built, and reports whether it rebuilt.
//
// The uses_term edges are computed from the blocks and the terms together.
// Extraction rebuilds them, but the terms also change without one: `kapi terms`
// edits a concept, `kapi context review --keep` keeps a rule, an import adds
// concepts, and a pull or another checkout writes the shared terms store. Each
// of those leaves the edges as the last rebuild computed them, so a block page
// lists no term added since. Every navigation read calls this first. The check
// costs one read of the terms rows, and the rebuild runs only when they differ
// from the stamp the last rebuild wrote.
//
// A graph built before stamps existed carries none, and the first read
// rebuilds it.
func (a *App) RefreshContextGraph(ctx context.Context, root string, proj *project.KapiProject) (bool, error) {
	db, err := a.ProjectDB(ctx, root)
	if err != nil {
		return false, err
	}
	fp, err := termsFingerprint(ctx, db)
	if err != nil {
		if errors.Is(err, projectdb.ErrNoStore) {
			return false, nil
		}
		return false, err
	}
	stamped, ok, err := db.Meta(ctx, projectdb.MetaGraphTermsFingerprint)
	if err != nil {
		return false, err
	}
	if ok && stamped == fp {
		return false, nil
	}
	if _, err := a.MaterializeContextGraph(ctx, root, proj); err != nil {
		return false, err
	}
	return true, nil
}

// ExtractToProjectStore is the one extract-into-the-cache path. It rebuilds the
// block set from the resolved content (project.ExtractToBlockStore) and then the
// context graph projected from it, in that order and on the same store. No
// surface can refresh the blocks and leave the graph, and every usage count read
// from it, describing the previous extraction. `kapi up` takes it on source
// drift and the desktop's Re-extract takes it on demand.
//
// The graph rebuild is best-effort, exactly as the drift stamps are: the graph
// is a projection the next pass rebuilds, so a failed rebuild is a warning on
// the stats rather than a failed extraction, and it must never fail a converge
// over a derived index.
func (a *App) ExtractToProjectStore(
	ctx context.Context,
	reg *registry.FormatRegistry,
	root string,
	pctx *project.ProjectContext,
	files []project.ResolvedFile,
) (project.ExtractStats, error) {
	db, err := a.ProjectDB(ctx, root)
	if err != nil {
		return project.ExtractStats{}, err
	}
	store := a.projectBlocks(db)
	if store == nil {
		return project.ExtractStats{}, fmt.Errorf("extract into the block cache: %w", projectdb.ErrNoStore)
	}
	// Session-transactional, not autocommit: extraction purges the prior block
	// set and refills it, and a half-applied purge is a project with no blocks.
	stats, err := project.ExtractToBlockStore(ctx, reg, pctx, store, db, files)
	if err != nil {
		return stats, err
	}
	// The block set just changed, so the graph it projects is stale. This runs
	// AFTER the extraction transaction commits (the write gate is per handle and
	// not reentrant) and searches the freshly written blocks, keeping the
	// occurrence FTS index off the block write path.
	if _, gerr := a.MaterializeContextGraph(ctx, root, pctx.Project); gerr != nil {
		stats.Warnings = append(stats.Warnings, fmt.Sprintf(
			"could not rebuild the context graph: %v. `kapi context` navigation and term usage counts may be stale until the next extract", gerr))
	}
	return stats, nil
}

// materializeContextGraph is the shared rebuild. The subgraph is a projection of
// the current recipe, terms, blocks and unit state, as the block cache is a
// projection of the source tree. Each pass clears and rebuilds the labels this
// writer owns.
//
// Node ids carry the scope tuple. The pass deletes what it owns before writing,
// so a change to the project's identity leaves no rows under the old key.
//
// Concept nodes are refreshed rather than purged: they mirror the terms store.
// Coordinate nodes are purged, because the recipe is the whole of their
// vocabulary here, and a profile deleted from it is a point the project no
// longer occupies.
//
// It runs after extraction has committed its block-write transaction, never
// inside it. The write gate is per handle and not reentrant, and searching the
// blocks here keeps the occurrence FTS index off the block write path.
func materializeContextGraph(
	ctx context.Context,
	g *graphstore.SQLiteGraphStore,
	scope contextgraph.Scope,
	proj *project.KapiProject,
	tb terms.Terminology,
	blocks blockstore.Store,
	work *state.WorkStore,
) (int, error) {
	if tb == nil || blocks == nil {
		return 0, nil
	}

	delta, err := occurrence.BuildGraph(ctx, occurrence.Sources{Terms: tb, Blocks: blocks}, scope)
	if err != nil {
		return 0, fmt.Errorf("materialize context graph: %w", err)
	}

	governance := governanceDelta(scope, proj)
	delta.Nodes = append(delta.Nodes, governance.Nodes...)
	delta.Edges = append(delta.Edges, governance.Edges...)

	blessings, err := blessingDelta(ctx, scope, blocks, work)
	if err != nil {
		return 0, fmt.Errorf("materialize context graph: %w", err)
	}
	delta.Nodes = append(delta.Nodes, blessings.Nodes...)
	delta.Edges = append(delta.Edges, blessings.Edges...)

	// Edges reference nodes, so edges go first. Both deletes and both inserts are
	// separate gated writes; a crash between them leaves the projection empty,
	// which the next pass rebuilds.
	if _, err := g.DeleteEdgesByLabel(ctx,
		contextgraph.EdgeUsesTerm, contextgraph.EdgeInCollection,
		contextgraph.EdgeGovernedBy, contextgraph.EdgeBlesses); err != nil {
		return 0, fmt.Errorf("materialize context graph: clear edges: %w", err)
	}
	if _, err := g.DeleteNodesByLabel(ctx,
		contextgraph.NodeBlock, contextgraph.NodeCollection,
		contextgraph.NodeCoordinate, contextgraph.NodeUnitState); err != nil {
		return 0, fmt.Errorf("materialize context graph: clear nodes: %w", err)
	}

	nodes := dedupeNodes(delta.Nodes)
	edges := make([]*coreg.Edge, len(delta.Edges))
	for i := range delta.Edges {
		edges[i] = &delta.Edges[i]
	}
	if err := g.BulkUpsertNodes(ctx, nodes); err != nil {
		return 0, fmt.Errorf("materialize context graph: write nodes: %w", err)
	}
	if err := g.BulkUpsertEdges(ctx, edges); err != nil {
		return 0, fmt.Errorf("materialize context graph: write edges: %w", err)
	}
	return len(delta.Edges), nil
}

// dedupeNodes collapses nodes contributed by more than one builder, such as a
// block reached both by a term occurrence and by a unit-state record. It keeps
// the richest description of each and a deterministic order.
func dedupeNodes(in []coreg.Node) []*coreg.Node {
	byID := make(map[string]coreg.Node, len(in))
	for _, n := range in {
		if prev, ok := byID[n.ID]; ok && len(prev.Properties) >= len(n.Properties) {
			continue
		}
		byID[n.ID] = n
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]*coreg.Node, len(ids))
	for i, id := range ids {
		n := byID[id]
		out[i] = &n
	}
	return out
}

// governanceDelta builds the coordinate nodes the recipe declares and the
// governed_by edges binding each named collection to the point that governs it.
//
// The points come from resolution, not from the literal `channel:` strings: a
// collection that declares nothing is governed at the project's default point,
// which is a real place its content sits even though the recipe names no
// coordinate for it. Each edge carries the governing profile's declared window,
// so "what governed this collection in March" is answered by the same half-open
// temporal model the recipe writes.
func governanceDelta(scope contextgraph.Scope, proj *project.KapiProject) *occurrence.GraphDelta {
	d := &occurrence.GraphDelta{}
	if proj == nil {
		return d
	}
	seen := map[string]bool{}
	for _, c := range proj.Collections {
		if c.Name == "" {
			// A point is resolved by collection name, so a bare entry has
			// nothing to bind.
			continue
		}
		// The as-declared view: every binding, its window carried onto the edge
		// rather than applied here. A materialization that dropped an expired
		// binding would make the graph unable to answer what governed last year.
		rc, err := proj.ResolveGovernance(c.Name)
		if err != nil {
			// A channel that does not resolve is a recipe error the loader
			// already reports; the projection has nothing to place.
			continue
		}
		ref := rc.Ref()
		coord := contextgraph.CoordinateNode(scope, ref.Profile, ref.Channel)
		if !seen[coord.ID] {
			seen[coord.ID] = true
			d.Nodes = append(d.Nodes, coord)
		}
		label := project.CollectionLabel(c.Name)
		d.Nodes = append(d.Nodes, contextgraph.CollectionNode(scope, label))
		d.Edges = append(d.Edges, contextgraph.GovernedByEdge(scope, label, ref.Profile, ref.Channel, rc.Validity))
	}
	return d
}

// blessingDelta builds the unit-state nodes the working set holds and the
// blesses edges binding each to the block it decided.
//
// The join is (document, unit): a decision records the document it was made in
// and the block's structural key within it, which is the same pair the review
// path and the sync protocol address a unit by. A record whose document or unit
// no longer resolves to a block still gets its node, since the decision exists,
// but no edge, because there is nothing to point at. An edge for a unit whose
// block is gone would make a deleted block look governed.
func blessingDelta(ctx context.Context, scope contextgraph.Scope, blocks blockstore.Store, work *state.WorkStore) (*occurrence.GraphDelta, error) {
	d := &occurrence.GraphDelta{}
	if work == nil || blocks == nil {
		return d, nil
	}
	units, err := work.All(ctx)
	if err != nil {
		return nil, fmt.Errorf("read block state: %w", err)
	}
	if len(units) == 0 {
		return d, nil
	}

	byDocUnit, err := blocksByDocumentAndID(ctx, blocks)
	if err != nil {
		return nil, err
	}
	// A decision names its document by identity; a stored block names its
	// document by path, because the block store places a block by where it was
	// read from. The two meet here, so the key is turned back into the address
	// before the join. Otherwise a document with a key would lose every
	// blesses edge.
	docPaths, err := work.DocumentPaths(ctx)
	if err != nil {
		return nil, fmt.Errorf("read document paths: %w", err)
	}

	seenBlocks := map[string]bool{}
	for _, u := range units {
		variant, err := u.Variant.MarshalText()
		if err != nil {
			return nil, fmt.Errorf("render variant of block %q: %w", u.Unit, err)
		}
		gu := contextgraph.UnitState{
			Document:    u.Scope,
			Unit:        u.Unit,
			Variant:     string(variant),
			Status:      string(u.Status),
			ReviewState: u.Decision.ReviewState,
			TargetHash:  u.TargetHash,
			ContentHash: u.ContentHash,
			Revision:    u.Revision,
			Basis:       u.Basis,
		}
		d.Nodes = append(d.Nodes, contextgraph.UnitStateNode(scope, gu))

		document := u.Scope
		if p, known := docPaths[document]; known && p != "" {
			document = p
		}
		b, ok := byDocUnit[documentUnitKey(document, u.Unit)]
		if !ok {
			continue
		}
		if !seenBlocks[b.Hash] {
			seenBlocks[b.Hash] = true
			d.Nodes = append(d.Nodes, contextgraph.BlockNode(scope, contextgraph.Block{
				ContentKey: b.Hash,
				BlockID:    b.ID,
				Document:   b.Document,
			}))
		}
		d.Edges = append(d.Edges, contextgraph.BlessesEdge(scope, gu, b.Hash))
	}
	return d, nil
}

// blocksByDocumentAndID indexes the block cache by the pair a unit-state record
// names its block with: the document and the unit key (Key, else Name, else
// id), which a store that lists its units indexes (blockstore.UnitLister). A
// store without it is indexed by each block's id. Where two blocks in one
// document share a unit key the first in store order wins, so a rebuild
// resolves the same way twice.
func blocksByDocumentAndID(ctx context.Context, blocks blockstore.Store) (map[[2]string]blockstore.UnitBlock, error) {
	index := map[[2]string]blockstore.UnitBlock{}
	add := func(u blockstore.UnitBlock) {
		if u.Unit == "" {
			return
		}
		key := documentUnitKey(u.Document, u.Unit)
		if _, taken := index[key]; !taken {
			index[key] = u
		}
	}
	if ul, ok := blocks.(blockstore.UnitLister); ok {
		if err := ul.BlockUnits(ctx, func(u blockstore.UnitBlock) error { add(u); return nil }); err != nil {
			return nil, fmt.Errorf("list block units: %w", err)
		}
		return index, nil
	}

	sess, err := blocks.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("open block store session: %w", err)
	}
	defer func() { _ = sess.Rollback() }()
	for b, err := range sess.Blocks(blockstore.BlockFilter{}) {
		if err != nil {
			return nil, fmt.Errorf("stream blocks: %w", err)
		}
		if b == nil {
			continue
		}
		add(blockstore.UnitBlock{Document: b.Properties.File, Unit: b.ID, Hash: b.Hash, ID: b.ID})
	}
	return index, nil
}

// documentUnitKey normalizes the (document, unit) pair both sides spell. The
// document is a path, and a path written with the platform's separator and one
// written with slashes name the same file.
func documentUnitKey(document, unit string) [2]string {
	if document == "" {
		return [2]string{"", unit}
	}
	return [2]string{path.Clean(filepath.ToSlash(document)), unit}
}
