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
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
)

// NavSources assembles what the server offers the navigation questions
// (core/contextnav) for one project's stream: the block store over the content
// tables, the workspace context graph, the decision ledger's grading, and the
// recipe's governance document the last push carried. The document places each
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
	if tu, ok := g.(contextnav.TermUseIndex); ok {
		src.TermUses = tu
	}
	var governance *fwproject.KapiProject
	digest := ""
	if r, ok := platstore.Governance(content); ok {
		g, gerr := r.GetProjectGovernance(ctx, projectID, stream)
		if gerr != nil {
			return contextnav.Sources{}, fmt.Errorf("navigation: read the governance document: %w", gerr)
		}
		if g != nil {
			if governance, err = platstore.DecodeGovernance(g); err != nil {
				return contextnav.Sources{}, fmt.Errorf("navigation: read the governance document: %w", err)
			}
			digest = g.Digest
		}
	}
	if governance != nil {
		// Each file's point resolves from the document, and the coordinate
		// rows the last push filled answer a slice when they were resolved
		// from this same document.
		src.Coordinates = contextnav.NewRecipeCoordinates(governance, digest)
		src.Axes = governance.AxisSpace()
		if idx, ok := platstore.ItemCoordinates(content); ok {
			src.CoordinateIndex = idx.ItemCoordinateIndex(projectID, stream)
		}
		// The surface profiles and the allowance come from the project's
		// operation log, attached to this request's copy of the document.
		if governance, err = platstore.WithProjectContextAssets(ctx, content, projectID, governance); err != nil {
			return contextnav.Sources{}, fmt.Errorf("navigation: read the surface profiles: %w", err)
		}
		src.Trace = governance
		src.Constraints = contextnav.RecipeConstraints{Project: governance}
		src.Placements = contextnav.RecipePlacements(governance)
		src.At = time.Now().UTC()
		src.SourceLocale = governance.Defaults.SourceLanguage
	}
	if src.SourceLocale == "" {
		if proj, perr := content.GetProject(ctx, projectID); perr == nil && proj != nil {
			src.SourceLocale = proj.DefaultSourceLanguage
		}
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
	if idx, ok := platstore.DecisionIndex(content); ok {
		src.Decisions = decisionIndex{index: idx, projectID: projectID, stream: stream}
	}
	if ds, ok := content.(platstore.DecisionStore); ok {
		src.Health = decisionHealth{content: content, decisions: ds, projectID: projectID, stream: stream, collections: names}
	}
	if tallies, ok := platstore.ItemCheckTallies(content); ok {
		src.OverLimits = overLimits{content: content, tallies: tallies, projectID: projectID, stream: stream, collections: names}
		src.FileChecks = fileChecks{content: content, tallies: tallies, projectID: projectID, stream: stream, collections: names}
	}
	if t, ok := platstore.DecisionTallies(content); ok {
		src.DecisionTallies = decisionTallies{tallier: t, projectID: projectID, stream: stream}
		src.Reviews = decisionTallies{tallier: t, projectID: projectID, stream: stream}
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
	if len(tallies) == 0 {
		return []contextnav.FileHealth{}, nil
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
		// (the block state and the decision record AD, "stale awaiting review").
		fh.AwaitingReview += t.Stale - t.Owed
	}
	out := make([]contextnav.FileHealth, 0, len(order))
	for _, name := range order {
		out = append(out, *byFile[name])
	}
	return out, nil
}

// decisionReader reads one decision from the server's ledger, one row per
// question (UnitDecisionReader). The reconstruction is ProjectContext's
// (History), which the route adds when the project has a governance document
// and an operation log.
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
	nd := navDecision(d)
	return &nd, nil
}

// decisionIndex answers navigation's ledger questions from the server's
// ledger, each through one indexed query (platstore.DecisionIndexReader): the
// decisions on a block, on a handful of blocks, and by one person.
type decisionIndex struct {
	index     platstore.DecisionIndexReader
	projectID string
	stream    string
}

func (x decisionIndex) DecisionsOn(ctx context.Context, document, unit string) ([]contextnav.Decision, error) {
	ds, err := x.index.ListUnitDecisionsOn(ctx, x.projectID, x.stream, document, unit)
	if err != nil {
		return nil, fmt.Errorf("navigation: decisions on %s: %w", unit, err)
	}
	return navDecisions(ds), nil
}

func (x decisionIndex) DecisionsOnBlocks(ctx context.Context, blocks []contextnav.BlockUnit, limit int) ([]contextnav.Decision, int, error) {
	units := make([]platstore.ItemUnit, len(blocks))
	for i, b := range blocks {
		units[i] = platstore.ItemUnit{ItemName: b.Document, Unit: b.Unit}
	}
	ds, total, err := x.index.ListUnitDecisionsOnUnits(ctx, x.projectID, x.stream, units, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("navigation: decisions on blocks: %w", err)
	}
	return navDecisions(ds), total, nil
}

func (x decisionIndex) DecisionsBy(ctx context.Context, actor string, limit int) ([]contextnav.Decision, int, error) {
	ds, total, err := x.index.ListUnitDecisionsBy(ctx, x.projectID, x.stream, actor, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("navigation: decisions by %q: %w", actor, err)
	}
	return navDecisions(ds), total, nil
}

func navDecisions(ds []venue.UnitDecision) []contextnav.Decision {
	out := make([]contextnav.Decision, 0, len(ds))
	for i := range ds {
		out = append(out, navDecision(&ds[i]))
	}
	return out
}

// navDecision describes a ledger row as navigation lists it. On the server a
// document key is the item's name, which is the file's path.
func navDecision(d *venue.UnitDecision) contextnav.Decision {
	at, _ := time.Parse(time.RFC3339Nano, d.DecidedAt)
	return contextnav.Decision{
		Document:             d.ItemName,
		Path:                 d.ItemName,
		Unit:                 d.Unit,
		Variant:              d.Variant,
		Status:               d.Status,
		ReviewState:          d.ReviewState,
		Actor:                d.DecidedBy,
		At:                   at,
		GoverningFingerprint: d.GoverningFingerprint,
	}
}

// ProjectVersions reads a block's previous answers from the workspace's
// content memory, keeping the answers recorded for this project. The memory is
// the workspace's, and two projects can hold blocks under the same structural
// key, so an answer another project recorded is not this block's history. An
// answer that records no project is kept: nothing says it belongs elsewhere.
type ProjectVersions struct {
	Reader    memory.VersionReader
	ProjectID string
}

// Versions implements memory.VersionReader.
func (p ProjectVersions) Versions(ctx context.Context, q memory.VersionQuery, excludeID string) ([]memory.Version, error) {
	vs, err := p.Reader.Versions(ctx, q, excludeID)
	if err != nil {
		return nil, err
	}
	out := vs[:0]
	for _, v := range vs {
		if v.Entry.ProjectID == "" || v.Entry.ProjectID == p.ProjectID {
			out = append(out, v)
		}
	}
	return out, nil
}

// overLimits counts the blocks over a limit per file from the project-wide
// check's tallies (platstore.ItemCheckTally.OverLimit), one row per item. A
// tally recorded before the count was kept says nothing, and its file is left
// out.
type overLimits struct {
	content     platstore.ContentStore
	tallies     platstore.ItemCheckTallyStore
	projectID   string
	stream      string
	collections map[string]string
}

func (o overLimits) FileOverLimits(ctx context.Context) ([]contextnav.FileOverLimit, error) {
	rows, err := o.tallies.ListItemCheckTallies(ctx, o.projectID, o.stream)
	if err != nil {
		return nil, fmt.Errorf("navigation: read the check tallies: %w", err)
	}
	counted := map[string]int{}
	for _, t := range rows {
		if t.OverLimit != nil {
			counted[t.ItemID] = *t.OverLimit
		}
	}
	if len(counted) == 0 {
		return nil, nil
	}
	items, err := o.content.ListItems(ctx, o.projectID, o.stream)
	if err != nil {
		return nil, fmt.Errorf("navigation: list items: %w", err)
	}
	out := []contextnav.FileOverLimit{}
	for _, it := range items {
		if it == nil {
			continue
		}
		if n, ok := counted[it.ID]; ok {
			out = append(out, contextnav.FileOverLimit{Collection: o.collections[it.CollectionID], Document: it.Name, Blocks: n})
		}
	}
	return out, nil
}
