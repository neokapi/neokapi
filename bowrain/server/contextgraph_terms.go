package server

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/core/id"
)

// contextGraphTermsGroup is the durable consumer-group name for the
// context-graph rebuild a terms change starts. Stable by design, like
// contextGraphGroup.
const contextGraphTermsGroup = "context-graph-terms"

// termsGraphQuiet is how long the refresh waits after a terms change before it
// rebuilds. A push of terms, a change-set merge and a rebuild from the logs
// each publish one event per concept, so the wait folds a burst into one
// rebuild per workspace.
const termsGraphQuiet = 5 * time.Second

// termsGraphEvents are the events that change what a workspace's terms hold,
// and so which blocks use which concept.
var termsGraphEvents = map[platev.EventType]bool{
	knowledge.EventConceptCreated:           true,
	knowledge.EventConceptUpdated:           true,
	knowledge.EventConceptDeleted:           true,
	knowledge.EventConceptTermStatusChanged: true,
	knowledge.EventChangeSetMerged:          true,
}

// termsGraphRefresher rebuilds the context graph of every project in a
// workspace after the workspace's terms change.
//
// The uses_term edges are computed from the terms and the blocks together. A
// push rebuilds them, but the terms also change without a push: a member edits
// a concept, a change-set merges, or the rows are rebuilt from the projects'
// logs. Each of those leaves the edges as the last push computed them until
// this refresh rebuilds them, and a block page lists no term added since.
//
// Marks are held in memory. A restart loses the ones not yet acted on, and the
// next push or terms change rebuilds the graph, the same best-effort posture
// as the push rebuild.
type termsGraphRefresher struct {
	s     *Server
	g     *platgraph.SQLGraphStore
	quiet time.Duration

	mu sync.Mutex
	// workspaces maps each marked workspace's id to its slug, empty when the
	// mark did not carry one.
	workspaces map[string]string
	// concepts holds, for each marked workspace, the concepts its events
	// named. A nil set means an event named none, so the change may reach
	// any concept of the workspace.
	concepts map[string]map[string]bool
	// slugs are workspaces an event named by slug alone.
	slugs map[string]struct{}
	wake  chan struct{}

	sub    *platev.Subscription
	cancel context.CancelFunc
	done   chan struct{}
}

// startTermsGraphRefresh starts the refresh on this instance. A second call
// returns the refresh already running.
func (s *Server) startTermsGraphRefresh(g *platgraph.SQLGraphStore, quiet time.Duration) *termsGraphRefresher {
	if s.termsGraph != nil || g == nil || s.ContentStore == nil {
		return s.termsGraph
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &termsGraphRefresher{
		s: s, g: g, quiet: quiet,
		workspaces: map[string]string{}, concepts: map[string]map[string]bool{}, slugs: map[string]struct{}{},
		wake:   make(chan struct{}, 1),
		cancel: cancel, done: make(chan struct{}),
	}
	if s.EventBus != nil {
		r.sub = s.EventBus.SubscribeGroup(contextGraphTermsGroup, r.hear)
	}
	s.termsGraph = r
	go r.run(ctx)
	return r
}

// touchTermsGraph marks a workspace whose terms changed without an event, such
// as a rebuild of the rows from the logs.
func (s *Server) touchTermsGraph(workspaceID string) {
	if r := s.termsGraph; r != nil {
		r.touch(workspaceID, "", "")
	}
}

// Close stops the refresh. Marks not yet acted on are dropped.
func (r *termsGraphRefresher) Close() {
	if r == nil {
		return
	}
	if r.sub != nil && r.s.EventBus != nil {
		r.s.EventBus.Unsubscribe(r.sub)
	}
	r.cancel()
	<-r.done
}

// hear marks the workspace a terms event names. It always acknowledges.
func (r *termsGraphRefresher) hear(ev platev.Event) error {
	if termsGraphEvents[ev.Type] || changesTerms(ev) {
		concept := ""
		if strings.HasPrefix(string(ev.Type), "concept.") {
			concept = ev.Data["concept_id"]
		}
		r.touch(ev.WorkspaceID, ev.Data["workspace_slug"], concept)
	}
	return nil
}

// changesTerms reports whether a context change wrote terms operations: a push
// of context objects carrying them brings the terms rows to the logs and
// publishes no concept event.
func changesTerms(ev platev.Event) bool {
	if ev.Type != platev.EventContextRecorded {
		return false
	}
	c := platev.ParseContextChange(ev.Data)
	return c.ItemKind == platev.ContextItemTerm || len(c.Counts[platev.ContextItemTerm]) > 0
}

// touch marks a workspace whose terms changed. conceptID names the concept
// the change touched, or is empty when the change names none.
func (r *termsGraphRefresher) touch(workspaceID, slug, conceptID string) {
	if workspaceID == "" && slug == "" {
		return
	}
	r.mu.Lock()
	if workspaceID != "" {
		if slug != "" || r.workspaces[workspaceID] == "" {
			r.workspaces[workspaceID] = slug
		}
		named, marked := r.concepts[workspaceID]
		switch {
		case conceptID == "":
			r.concepts[workspaceID] = nil
		case !marked:
			r.concepts[workspaceID] = map[string]bool{conceptID: true}
		case named != nil:
			named[conceptID] = true
		}
	} else {
		r.slugs[slug] = struct{}{}
	}
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// run waits for a mark, lets the burst it belongs to settle, and rebuilds.
func (r *termsGraphRefresher) run(ctx context.Context) {
	defer close(r.done)
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(r.quiet):
		}
		_ = observe.Contain(ctx, "terms graph refresh", func() error {
			r.flush(ctx)
			return nil
		})
	}
}

// flush rebuilds the graph of every project in each marked workspace, then
// publishes the workspace's terms change (EventTermsChanged).
func (r *termsGraphRefresher) flush(ctx context.Context) {
	r.mu.Lock()
	workspaces, concepts, slugs := r.workspaces, r.concepts, r.slugs
	r.workspaces, r.concepts, r.slugs = map[string]string{}, map[string]map[string]bool{}, map[string]struct{}{}
	r.mu.Unlock()
	for slug := range slugs {
		if r.s.AuthStore == nil {
			break
		}
		ws, err := r.s.AuthStore.GetWorkspaceBySlug(ctx, slug)
		if err != nil || ws == nil {
			slog.Warn("context graph: terms change names no workspace", "workspace", slug, "error", err)
			continue
		}
		workspaces[ws.ID] = slug
		concepts[ws.ID] = nil
	}
	for _, wsID := range slices.Sorted(maps.Keys(workspaces)) {
		if ctx.Err() != nil {
			return
		}
		projects, err := r.s.ContentStore.ListWorkspaceProjects(ctx, wsID)
		if err != nil {
			slog.Warn("context graph: could not list the workspace's projects", "workspace", wsID, "error", err)
			continue
		}
		for _, proj := range projects {
			if ctx.Err() != nil {
				return
			}
			// The default stream: the one a push lands on unless it names
			// another, and the one navigation reads by default.
			r.s.materializeContextGraph(ctx, r.g, proj, pushedStream("", proj), workspaces[wsID])
		}
		r.s.publishTermsChanged(wsID, workspaces[wsID], concepts[wsID])
	}
}

// publishTermsChanged publishes that the workspace's terms changed and its
// projects' graphs were rebuilt against them. A nil concepts set names no
// concept.
func (s *Server) publishTermsChanged(workspaceID, slug string, concepts map[string]bool) {
	if s.EventBus == nil {
		return
	}
	data := map[string]string{}
	if slug != "" {
		data["workspace_slug"] = slug
	}
	if len(concepts) > 0 {
		data["concept_ids"] = strings.Join(slices.Sorted(maps.Keys(concepts)), ",")
	}
	s.EventBus.Publish(platev.Event{
		ID:          id.New(),
		Type:        platev.EventTermsChanged,
		Source:      "terms",
		WorkspaceID: workspaceID,
		Data:        data,
		Timestamp:   time.Now().UTC(),
	})
}
