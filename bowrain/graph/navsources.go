package graph

import (
	"context"
	"errors"
	"fmt"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	blockwire "github.com/neokapi/neokapi/bowrain/store/blockstore"
	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/contextnav"
	fwproject "github.com/neokapi/neokapi/core/project"
)

// NavSources assembles what the server offers the navigation questions
// (core/contextnav) for one project's stream: the block store over the content
// tables, the workspace context graph, the decision ledger's grading, and the
// recipe's governance document the last push carried, which places each
// collection and traces governance at a point through the framework's
// resolver (project.KapiProject.TraceGovernance). A stream that holds no
// document places each collection at the point its push recorded and traces
// nothing. The local project assembles the same sources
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
	governance, err := platstore.GovernanceProject(ctx, content, projectID, stream)
	if err != nil {
		return contextnav.Sources{}, fmt.Errorf("navigation: read the governance document: %w", err)
	}
	if governance != nil {
		src.Trace = governance
		src.Placements = contextnav.RecipePlacements(governance)
		src.At = time.Now().UTC()
	}
	names := map[string]string{}
	for _, c := range collections {
		if c == nil || c.Name == "" {
			continue
		}
		names[c.ID] = c.Name
		if governance != nil {
			continue
		}
		// The point comes off the collection's recorded context, as the
		// graph writer reads it (governanceSubgraph).
		src.Placements = append(src.Placements, contextnav.Placement{
			Collection: c.Name,
			Profile:    c.Context[fwproject.ProductAxis],
			Channel:    c.Context[fwproject.ChannelAxis],
		})
	}
	if r, ok := content.(platstore.UnitDecisionReader); ok {
		src.Decision = decisionReader{reader: r, projectID: projectID, stream: stream}
	}
	if ds, ok := content.(platstore.DecisionStore); ok {
		src.Health = decisionHealth{content: content, decisions: ds, projectID: projectID, stream: stream, collections: names}
	}
	if gt, ok := content.(platstore.GoverningTallier); ok {
		src.Approvals = approvalTallies{content: content, tallier: gt, projectID: projectID, stream: stream, collections: names}
	}
	return src, nil
}

// approvalTallies grades the server's approvals by the governing fingerprint
// each recorded, through the ledger's one grouped read (TallyGoverningBases).
type approvalTallies struct {
	content     platstore.ContentStore
	tallier     platstore.GoverningTallier
	projectID   string
	stream      string
	collections map[string]string
}

func (a approvalTallies) GoverningTallies(ctx context.Context) (contextnav.GoverningTallies, error) {
	rows, err := a.tallier.TallyGoverningBases(ctx, a.projectID, a.stream)
	if err != nil {
		return contextnav.GoverningTallies{}, fmt.Errorf("navigation: tally approvals: %w", err)
	}
	out := contextnav.GoverningTallies{Rows: make([]contextnav.GoverningTally, 0, len(rows))}
	if len(rows) == 0 {
		return out, nil
	}
	items, err := a.content.ListItems(ctx, a.projectID, a.stream)
	if err != nil {
		return contextnav.GoverningTallies{}, fmt.Errorf("navigation: list items: %w", err)
	}
	collectionOf := make(map[string]string, len(items))
	for _, it := range items {
		if it != nil {
			collectionOf[it.Name] = a.collections[it.CollectionID]
		}
	}
	for _, r := range rows {
		out.Rows = append(out.Rows, contextnav.GoverningTally{
			Collection: collectionOf[r.ItemName], Document: r.ItemName,
			Locale: r.Variant, Basis: r.Fingerprint, Approvals: r.Approvals,
		})
	}
	return out, nil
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

// decisionReader reads one decision from the server's ledger, one row per
// question (UnitDecisionReader). The server keeps no operation log of its voice
// profiles and terms, so it offers no ContextHistory: the decision context
// reports the decision and says the reconstruction is unavailable.
type decisionReader struct {
	reader    platstore.UnitDecisionReader
	projectID string
	stream    string
}

func (r decisionReader) DecisionOf(ctx context.Context, document, unit, variant string) (*contextnav.Decision, error) {
	d, err := r.reader.GetUnitDecision(ctx, r.projectID, r.stream, document, unit, variant)
	if err != nil || d == nil {
		return nil, err
	}
	at, _ := time.Parse(time.RFC3339Nano, d.DecidedAt)
	return &contextnav.Decision{
		Document:             d.ItemName,
		Path:                 d.ItemName,
		Unit:                 d.Unit,
		Variant:              d.Variant,
		Status:               d.Status,
		ReviewState:          d.ReviewState,
		Actor:                d.DecidedBy,
		At:                   at,
		GoverningFingerprint: d.GoverningFingerprint,
	}, nil
}
