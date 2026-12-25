package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A change to the terms marks the items it reaches for a recheck (#4398 stage
// 4). The terms refresh rebuilds the context graph of the workspace's projects
// and then publishes terms.changed (contextgraph_terms.go); the items whose
// blocks use a changed concept (graph.ConceptReach) are marked with a check
// mark in every language. The reconciler rechecks them with no AI: a target
// that passes the checks at its point leaves the row to be deleted, and one
// that fails turns it into a draft mark of the item and language
// (convergence_checks.go), which the item's draft job answers.

// contextReachLimit is the most items one terms change marks item by item.
// A change that reaches more marks every item of each stream it reached.
const contextReachLimit = 10000

// markTermsReach marks the items a terms change reaches, once per event.
func (s *Server) markTermsReach(ev platev.Event) error {
	if s.convergence == nil || s.ContentStore == nil || s.ConvergenceRunStore == nil || ev.WorkspaceID == "" {
		return nil
	}
	g, ok := s.GraphStore.(*platgraph.SQLGraphStore)
	if !ok {
		slog.Warn("convergence: terms change marks nothing", "reason", "no context graph store", "workspace", ev.WorkspaceID)
		return nil
	}
	var concepts []string
	for c := range strings.SplitSeq(ev.Data["concept_ids"], ",") {
		if c = strings.TrimSpace(c); c != "" {
			concepts = append(concepts, c)
		}
	}
	// Event-bus callback: the marks outlive the request that changed the
	// terms.
	ctx := context.Background()
	items, more, err := g.ConceptReach(ctx, ev.WorkspaceID, concepts, contextReachLimit)
	if err != nil {
		slog.Warn("convergence: reading a terms change's reach failed", "workspace", ev.WorkspaceID, "error", err)
		return nil
	}
	var decisions []bstore.Decision
	if raw := ev.Data["decisions"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &decisions); err != nil {
			slog.Warn("convergence: a terms change names its decisions in no way known", "workspace", ev.WorkspaceID, "error", err)
		}
	}
	return s.actOnce(convergeOnPushGroup, ev, func() error {
		s.convergence.markReach(ctx, items, more, decisions)
		return nil
	})
}

// markReach marks each reached item of a project that converges on push with
// a check mark in every language. When the reach was cut at its limit, each
// stream it reached is marked whole. decisions are the ones that ask for it.
func (o *convergenceOrchestrator) markReach(ctx context.Context, items []platgraph.ReachedItem, cut bool, decisions []bstore.Decision) {
	asked := decisionIDs(decisions)
	marks := map[streamKey][]bstore.WorkMark{}
	var order []streamKey
	onPush := map[string]bool{}
	for _, it := range items {
		converges, seen := onPush[it.ProjectID]
		if !seen {
			proj, err := o.server.ContentStore.GetProject(ctx, it.ProjectID)
			converges = err == nil && proj != nil &&
				platstore.NormalizeConvergePolicy(proj.ConvergePolicy) == platstore.ConvergePolicyOnPush
			onPush[it.ProjectID] = converges
		}
		if !converges {
			continue
		}
		key := streamKey{it.ProjectID, runStream(it.Stream)}
		if _, ok := marks[key]; !ok {
			order = append(order, key)
		}
		if cut {
			marks[key] = []bstore.WorkMark{{Kind: bstore.WorkCheck, Decisions: asked}}
			continue
		}
		marks[key] = append(marks[key], bstore.WorkMark{Item: it.Item, Kind: bstore.WorkCheck, Decisions: asked})
	}
	for _, key := range order {
		o.askForDecisions(ctx, key.projectID, key.stream, decisions)
		o.markWork(ctx, key.projectID, key.stream, marks[key]...)
		slog.InfoContext(ctx, "convergence: a terms change marked items for a recheck",
			"project", key.projectID, "stream", key.stream, "items", len(marks[key]), "whole_stream", cut)
	}
	if len(order) > 0 {
		o.nudge()
	}
}
