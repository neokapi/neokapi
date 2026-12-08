package graph

import (
	"context"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/workspace"
)

// The server's sources for the lenses (contextnav.LensSummaryOf): the
// ledger's grouped tallies, the check tallies per item, and the project's
// context operations.

// decisionTallies counts the server's decisions through the ledger's grouped
// reads (platstore.DecisionTallier). On the server a document is the item's
// name, which is the file's path.
type decisionTallies struct {
	tallier   platstore.DecisionTallier
	projectID string
	stream    string
}

func (d decisionTallies) DecisionTallies(ctx context.Context, q contextnav.DecisionTallyQuery) ([]contextnav.DecisionTally, error) {
	rows, err := d.tallier.TallyDecisions(ctx, platstore.DecisionTallyQuery{
		ProjectID: d.projectID, Stream: d.stream, ByDay: q.By == contextnav.TallyByDay,
		Items: q.Documents, Since: q.Since,
	})
	if err != nil {
		return nil, fmt.Errorf("navigation: tally decisions: %w", err)
	}
	out := make([]contextnav.DecisionTally, 0, len(rows))
	for _, r := range rows {
		out = append(out, contextnav.DecisionTally{Actor: r.DecidedBy, Document: r.ItemName, Day: r.Day, Decisions: r.Decisions})
	}
	return out, nil
}

func (d decisionTallies) ReviewsWaiting(ctx context.Context, documents []string) ([]contextnav.ReviewWaiting, error) {
	counts, err := d.tallier.TallyReviewsWaiting(ctx, d.projectID, d.stream, documents)
	if err != nil {
		return nil, fmt.Errorf("navigation: count waiting reviews: %w", err)
	}
	out := make([]contextnav.ReviewWaiting, 0, len(counts))
	for who, n := range counts {
		out = append(out, contextnav.ReviewWaiting{Assignee: who, Reviews: n})
	}
	return out, nil
}

// fileChecks reads the project-wide check's tally of each item
// (platstore.ItemCheckTally), one row per item.
type fileChecks struct {
	content     platstore.ContentStore
	tallies     platstore.ItemCheckTallyStore
	projectID   string
	stream      string
	collections map[string]string
}

func (f fileChecks) FileChecks(ctx context.Context) ([]contextnav.FileCheck, error) {
	rows, err := f.tallies.ListItemCheckTallies(ctx, f.projectID, f.stream)
	if err != nil {
		return nil, fmt.Errorf("navigation: read the check tallies: %w", err)
	}
	if len(rows) == 0 {
		return []contextnav.FileCheck{}, nil
	}
	byItem := make(map[string]platstore.ItemCheckTally, len(rows))
	for _, t := range rows {
		byItem[t.ItemID] = t
	}
	items, err := f.content.ListItems(ctx, f.projectID, f.stream)
	if err != nil {
		return nil, fmt.Errorf("navigation: list items: %w", err)
	}
	out := []contextnav.FileCheck{}
	for _, it := range items {
		if it == nil {
			continue
		}
		t, ok := byItem[it.ID]
		if !ok {
			continue
		}
		fc := contextnav.FileCheck{Collection: f.collections[it.CollectionID], Document: it.Name, Findings: t.Findings}
		for _, r := range t.Rules {
			fc.Rules = append(fc.Rules, contextnav.CheckRule{Key: r.Key, Rule: r.Rule, Fails: r.Fails, Count: r.Count})
		}
		out = append(out, fc)
	}
	return out, nil
}

// LensRecords reads the project's context operations, folded, the newest
// first (contextnav.OperationLog).
func (h logHistory) LensRecords(ctx context.Context) ([]contextop.Record, error) {
	if h.p.Ledger == nil {
		return nil, nil
	}
	space := h.p.Project.AxisSpace()
	return h.p.Ledger.WithAxes(func(workspace.ProjectKey) axis.Space { return space }).Records(ctx, contextop.Filter{Project: h.p.Key})
}
