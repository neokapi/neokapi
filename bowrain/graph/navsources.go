package graph

import (
	"context"
	"errors"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	blockwire "github.com/neokapi/neokapi/bowrain/store/blockstore"
	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/contextnav"
	fwproject "github.com/neokapi/neokapi/core/project"
)

// NavSources assembles what the server offers the navigation questions
// (core/contextnav) for one project's stream: the block store over the content
// tables, the workspace context graph, the collections' recorded points and
// the decision ledger's grading. The local project assembles the same sources
// over its own stores (host.App.ContextNavSources), and both ask the same
// functions, so the server and kapi answer alike.
func NavSources(ctx context.Context, content platstore.ContentStore, g contextgraph.EdgeReader, workspaceID, projectID, stream string) (contextnav.Sources, error) {
	if content == nil {
		return contextnav.Sources{}, errors.New("navigation: no content store")
	}
	if stream == "" {
		stream = "main"
	}
	blocks, err := blockwire.Open(content, projectID, stream)
	if err != nil {
		return contextnav.Sources{}, fmt.Errorf("navigation: open the block store: %w", err)
	}
	collections, err := content.ListCollections(ctx, projectID, stream)
	if err != nil {
		return contextnav.Sources{}, fmt.Errorf("navigation: list collections: %w", err)
	}
	src := contextnav.Sources{
		Scope:  contextgraph.Scope{Workspace: workspaceID, Project: projectID, Stream: stream},
		Graph:  g,
		Blocks: blocks,
		Venue:  "the server",
	}
	names := map[string]string{}
	for _, c := range collections {
		if c == nil || c.Name == "" {
			continue
		}
		names[c.ID] = c.Name
		// The point comes off the collection's recorded context, as the
		// graph writer reads it (governanceSubgraph).
		src.Placements = append(src.Placements, contextnav.Placement{
			Collection: c.Name,
			Profile:    c.Context[fwproject.ProductAxis],
			Channel:    c.Context[fwproject.ChannelAxis],
		})
	}
	if ds, ok := content.(platstore.DecisionStore); ok {
		src.Health = decisionHealth{content: content, decisions: ds, projectID: projectID, stream: stream, collections: names}
	}
	return src, nil
}

// decisionHealth grades the server's decisions per file through the ledger's
// one aggregate (TallyDecisionBasis), live.
type decisionHealth struct {
	content     platstore.ContentStore
	decisions   platstore.DecisionStore
	projectID   string
	stream      string
	collections map[string]string
}

func (h decisionHealth) FileHealth(ctx context.Context) ([]contextnav.FileHealth, error) {
	tallies, err := h.decisions.TallyDecisionBasis(ctx, h.projectID, h.stream)
	if err != nil {
		return nil, fmt.Errorf("navigation: grade decisions: %w", err)
	}
	items, err := h.content.ListItems(ctx, h.projectID, h.stream)
	if err != nil {
		return nil, fmt.Errorf("navigation: list items: %w", err)
	}
	collectionOf := make(map[string]string, len(items))
	for _, it := range items {
		if it != nil {
			collectionOf[it.Name] = h.collections[it.CollectionID]
		}
	}
	byFile := map[string]*contextnav.FileHealth{}
	var order []string
	for _, t := range tallies {
		fh, ok := byFile[t.ItemName]
		if !ok {
			fh = &contextnav.FileHealth{Collection: collectionOf[t.ItemName], Document: t.ItemName}
			byFile[t.ItemName] = fh
			order = append(order, t.ItemName)
		}
		fh.Stale += t.Stale
		// The stale decisions a draft has already answered wait on a reviewer
		// (C-04, "stale awaiting review").
		fh.AwaitingReview += t.Stale - t.Owed
	}
	out := make([]contextnav.FileHealth, 0, len(order))
	for _, name := range order {
		out = append(out, *byFile[name])
	}
	return out, nil
}
