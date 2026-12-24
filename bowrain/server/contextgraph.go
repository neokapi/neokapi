package server

import (
	"cmp"
	"context"
	"log/slog"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
)

// contextGraphGroup is the durable consumer-group name for the context-graph
// writer. Stable by design (see convergeOnPushGroup): the group's cursor is
// keyed by this name, so renaming it re-reads the stream from the beginning.
const contextGraphGroup = "context-graph"

// subscribeContextGraphOnPush keeps the workspace context graph in step with
// what a project has pushed.
//
// It is the server's half of the same contract `kapi up` keeps locally: the
// graph is a projection of the stores, rebuilt when the stores change, and the
// change server-side is a completed push. The writer rebuilds the pushed
// project stream's subgraph within its own scope, so a rebuild is idempotent
// and a redelivered event costs one extra pass over unchanged state.
//
// The handler always acknowledges. A failed rebuild leaves the previous
// projection in place and the next push rebuilds it, which is the same
// best-effort posture the local materializer takes on the up path: a derived
// index must never fail the work that produced its inputs.
func (s *Server) subscribeContextGraphOnPush() {
	if s.EventBus == nil || s.GraphStore == nil {
		return
	}
	sqlGraph, ok := s.GraphStore.(*platgraph.SQLGraphStore)
	if !ok {
		return
	}
	s.EventBus.SubscribeGroup(contextGraphGroup, func(ev platev.Event) error {
		if !platev.ChangesStreamContent(ev) {
			return nil
		}
		s.rebuildContextGraph(sqlGraph, ev)
		return nil
	})
	// The graph is a projection of the terms as much as of the content, so a
	// change to the terms rebuilds it too (contextgraph_terms.go).
	s.startTermsGraphRefresh(sqlGraph, termsGraphQuiet)
}

// rebuildContextGraph materializes one pushed project stream's subgraph. Every
// exit reason is logged: a silently skipped rebuild is indistinguishable from a
// graph nobody ever wrote.
func (s *Server) rebuildContextGraph(g *platgraph.SQLGraphStore, ev platev.Event) {
	if ev.ProjectID == "" || s.ContentStore == nil {
		slog.Warn("context graph: rebuild skipped",
			"reason", "missing project id or content store", "project", ev.ProjectID)
		return
	}
	// Event-bus callback: the rebuild outlives the request that published the
	// event, so no request context applies.
	ctx := context.Background()
	proj, err := s.ContentStore.GetProject(ctx, ev.ProjectID)
	if err != nil || proj == nil {
		slog.Warn("context graph: rebuild skipped",
			"reason", "project lookup failed", "project", ev.ProjectID, "error", err)
		return
	}
	stream := pushedStream(ev.Data["stream"], proj)
	// The workspace's vocabulary just changed, so this is when slug
	// fragmentation is visible. It proposes; it never resolves.
	s.raiseChannelAliasProposals(ctx, proj, stream)
	s.materializeContextGraph(ctx, g, proj, stream)
}

// materializeContextGraph rebuilds one project stream's subgraph against the
// workspace's terms as they stand now.
func (s *Server) materializeContextGraph(ctx context.Context, g *platgraph.SQLGraphStore, proj *platstore.Project, stream string) {
	in := platgraph.ProjectSubgraph{
		Content:     s.ContentStore,
		WorkspaceID: proj.WorkspaceID,
		ProjectID:   proj.ID,
		ProjectName: proj.Name,
		Stream:      stream,
	}
	// Without the workspace's terms the pass still writes membership,
	// coordinates and blessings. It then has no vocabulary to attach
	// occurrences to, which is the wrong graph rather than a smaller one.
	if proj.WorkspaceID != "" && s.wsStores != nil {
		if tb, terr := s.projectTermsByID(ctx, proj.WorkspaceID, proj.ID); terr == nil {
			in.Terms = tb
		} else {
			slog.Warn("context graph: no terminology for the workspace",
				"workspace", proj.WorkspaceID, "project", proj.ID, "error", terr)
		}
	}

	edges, err := platgraph.MaterializeProjectContextGraph(ctx, g, in)
	if err != nil {
		slog.Warn("context graph: rebuild failed",
			"project", proj.ID, "stream", in.Stream, "error", err)
		return
	}
	slog.Info("context graph: rebuilt",
		"project", proj.ID, "stream", in.Stream, "edges", edges)
}

// workspaceSlug is the address the workspace with the id has now. When it cannot
// be read, it is the one the event carries, which may be an earlier one.
func (s *Server) workspaceSlug(ctx context.Context, fromEvent, workspaceID string) string {
	return cmp.Or(s.workspaceSlugOf(ctx, workspaceID), fromEvent)
}

// pushedStream resolves the stream a push landed on: the one the event names,
// then the project's default, then "main". The stream is part of a node's
// identity, so a rebuild that guessed differently from the push would write a
// second subgraph beside the first rather than replacing it.
func pushedStream(fromEvent string, proj *platstore.Project) string {
	if fromEvent != "" {
		return fromEvent
	}
	if proj != nil && proj.DefaultStream != "" {
		return proj.DefaultStream
	}
	return "main"
}
