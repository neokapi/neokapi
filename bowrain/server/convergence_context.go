package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"strings"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
)

// A change to the terms marks the items it reaches for a recheck (#4398 stage
// 4). The terms refresh rebuilds the context graph of the workspace's projects
// and then publishes terms.changed (contextgraph_terms.go). The graph answers with
// the texts that use a changed concept (graph.ConceptUses), and every document that
// holds one of them is marked with a check mark in every language. The reconciler
// rechecks them with no AI: a target that passes the checks at its point leaves the
// row to be deleted, and one that fails turns it into a draft mark of the item and
// language (convergence_checks.go), which the item's draft job answers.

const (
	// contextReachLimit is the most items one terms change marks item by item in
	// a stream, and contextReachTexts the most texts it asks the items of. A
	// change that reaches more marks every item of the stream.
	contextReachLimit = 10000
	contextReachTexts = 50000
)

// reachedItems are the items of a stream a change reaches. all says that they are
// too many to name, and stand for every one.
type reachedItems struct {
	streamKey
	items []string
	all   bool
}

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
	var decisions []bstore.Decision
	if raw := ev.Data["decisions"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &decisions); err != nil {
			slog.Warn("convergence: a terms change names its decisions in no way known", "workspace", ev.WorkspaceID, "error", err)
		}
	}
	// A decision too long for one wait of the refresh arrives in parts. The later
	// part is checked with the ones before, so that the numbers are of all of it.
	if len(concepts) > 0 && len(decisions) > 0 {
		earlier, err := s.ConvergenceRunStore.ConceptsAsked(ctx, strings.Split(decisionIDs(decisions), ","))
		if err != nil {
			slog.Warn("convergence: reading the earlier terms of a decision failed", "workspace", ev.WorkspaceID, "error", err)
		}
		concepts = append(concepts, earlier...)
	}
	reached, err := s.termsReach(ctx, g, ev.WorkspaceID, concepts)
	if err != nil {
		slog.Warn("convergence: reading a terms change's reach failed", "workspace", ev.WorkspaceID, "error", err)
		return nil
	}
	return s.actOnce(convergeOnPushGroup, ev, func() error {
		s.convergence.markReach(ctx, reached, decisions)
		s.convergence.markFailingSources(ctx, ev.WorkspaceID)
		return nil
	})
}

// markFailingSources marks each item of the workspace's projects that holds a
// source text which failed its checks when a run last settled it. The next run
// of its stream settles it again, so a word that is allowed from now on holds
// no translation. The graph cannot name these items: a text has no edge to a
// term that was removed. An on-push project's reconciler takes the stream at
// once, and a manual project's next run reads the marks.
func (o *convergenceOrchestrator) markFailingSources(ctx context.Context, workspaceID string) {
	projects, err := o.server.ContentStore.ListWorkspaceProjects(ctx, workspaceID)
	if err != nil {
		slog.WarnContext(ctx, "convergence: listing a workspace's projects to settle their failing sources failed",
			"workspace", workspaceID, "error", err)
		return
	}
	var ids []string
	for _, proj := range projects {
		if translateAfterFor(proj) != model.TranslateAfterNone {
			ids = append(ids, proj.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	items, err := o.server.ConvergenceRunStore.ItemsWithFailingSource(ctx, ids, contextReachLimit)
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading the failing sources of a workspace failed", "workspace", workspaceID, "error", err)
		return
	}
	marks := map[streamKey][]bstore.WorkMark{}
	for _, it := range items {
		key := streamKey{it.ProjectID, runStream(it.Stream)}
		marks[key] = append(marks[key], bstore.WorkMark{Item: it.Item, Kind: bstore.WorkCheck})
	}
	for key, of := range marks {
		o.markWork(ctx, key.projectID, key.stream, of...)
	}
	if len(marks) > 0 {
		o.nudge()
	}
}

// termsReach returns the items that a change to concepts reaches in the streams of
// the workspace's projects that converge on push.
func (s *Server) termsReach(ctx context.Context, g *platgraph.SQLGraphStore, workspaceID string, concepts []string) ([]reachedItems, error) {
	streams, err := g.ConceptReach(ctx, workspaceID, concepts)
	if err != nil {
		return nil, err
	}
	var out []reachedItems
	onPush := map[string]bool{}
	for _, st := range streams {
		converges, seen := onPush[st.ProjectID]
		if !seen {
			proj, err := s.ContentStore.GetProject(ctx, st.ProjectID)
			converges = err == nil && proj != nil &&
				platstore.NormalizeConvergePolicy(proj.ConvergePolicy) == platstore.ConvergePolicyOnPush
			onPush[st.ProjectID] = converges
		}
		if !converges {
			continue
		}
		r := reachedItems{streamKey: streamKey{st.ProjectID, runStream(st.Stream)}, all: st.Texts > contextReachTexts}
		if !r.all {
			uses, err := g.ConceptUses(ctx, workspaceID, st.ProjectID, st.Stream, concepts)
			if err != nil {
				return nil, err
			}
			r.items, err = s.ConvergenceRunStore.ItemsWithTexts(ctx, r.projectID, r.stream, slices.Collect(maps.Keys(uses)), contextReachLimit+1)
			if err != nil {
				return nil, err
			}
			r.all = len(r.items) > contextReachLimit
		}
		if r.all || len(r.items) > 0 {
			out = append(out, r)
		}
	}
	return out, nil
}

// markReach marks each reached item with a check mark in every language.
// decisions are the ones that ask for it.
func (o *convergenceOrchestrator) markReach(ctx context.Context, reached []reachedItems, decisions []bstore.Decision) {
	asked := decisionIDs(decisions)
	for _, r := range reached {
		marks := []bstore.WorkMark{{Kind: bstore.WorkCheck, Decisions: asked}}
		if !r.all {
			marks = marks[:0]
			for _, item := range r.items {
				marks = append(marks, bstore.WorkMark{Item: item, Kind: bstore.WorkCheck, Decisions: asked})
			}
		}
		o.askForDecisions(ctx, r.projectID, r.stream, decisions)
		o.markWork(ctx, r.projectID, r.stream, marks...)
		slog.InfoContext(ctx, "convergence: a terms change marked items for a recheck",
			"project", r.projectID, "stream", r.stream, "items", len(marks), "whole_stream", r.all)
	}
	if len(reached) > 0 {
		o.nudge()
	}
}
