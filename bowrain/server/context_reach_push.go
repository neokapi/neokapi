package server

import (
	"context"
	"log/slog"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// reachOnPushGroup is the event-bus group that recounts a project's context
// reach after a push, a context write or a term scan.
const reachOnPushGroup = "context-reach-on-push"

// contextReachRecountBudget bounds the cards one recount counts. Each
// aggregate counts up to contextSessionReachBudget of them.
const contextReachRecountBudget = 1000

// contextReachRecountTimeout bounds one recount, which runs after the push
// that started it has answered.
const contextReachRecountTimeout = 2 * time.Minute

// subscribeReachOnPush recounts a project's context reach after each write
// that can move it: a push of content (the blocks a card's words reach), a
// write to the context ledger (the words themselves) and a term scan (the
// candidates). The handler always acknowledges: a recount that fails is
// logged, and a session start counts what it needs.
func (s *Server) subscribeReachOnPush() {
	if s.EventBus == nil || s.ContentStore == nil {
		return
	}
	if _, ok := platstore.ContextReaches(s.ContentStore); !ok {
		return
	}
	s.EventBus.SubscribeGroup(reachOnPushGroup, func(ev platev.Event) error {
		if !platev.ChangesStreamContent(ev) && ev.Type != platev.EventContextRecorded &&
			ev.Type != platev.EventContextScanCompleted {
			return nil
		}
		if ev.ProjectID == "" {
			return nil
		}
		// Event-bus callback: the recount outlives the push that published
		// the event, so no request context applies.
		ctx, cancel := context.WithTimeout(context.Background(), contextReachRecountTimeout)
		defer cancel()
		if err := s.recountContextReach(ctx, ev.ProjectID, ev.Data["stream"], ev.Data["workspace_slug"]); err != nil {
			slog.WarnContext(ctx, "context reach: recount after push failed", "project", ev.ProjectID, "error", err)
		}
		return nil
	})
}

// recountContextReach counts, after a write to stream, the blocks each of the
// project's context items reaches, and records it (ContextReachStore). A card
// that carries a reach of its own (a candidate term, counted by its scan) is
// left alone. A push to a stream the review deck does not read changes
// nothing it ranks by.
func (s *Server) recountContextReach(ctx context.Context, projectID, stream, wsSlug string) error {
	rs, ok := platstore.ContextReaches(s.ContentStore)
	if !ok {
		return nil
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil || proj == nil {
		return err
	}
	if pushedStream(stream, proj) != reviewInboxStream {
		return nil
	}
	src, err := s.contextDeckSource(ctx, proj.WorkspaceID, s.workspaceSlug(ctx, wsSlug, proj.WorkspaceID), proj, "")
	if err != nil {
		return err
	}
	cards, err := s.contextItems(ctx, src, deckReviewer{perms: platauth.PermAll})
	if err != nil {
		return err
	}
	var items []platstore.ContextReach
	var words [][]string
	for _, card := range cards {
		if len(items) == contextReachRecountBudget {
			break
		}
		if card.Reach != nil || !platstore.StorableItem(card.Item) {
			continue
		}
		w := reachWords(card, proj.DefaultSourceLanguage)
		if len(w) == 0 {
			continue
		}
		items = append(items, platstore.ContextReach{Item: card.Item, WordsDigest: platstore.ReachWordsDigest(w)})
		words = append(words, w)
	}
	now := sessionNow().UTC()
	for lo := 0; lo < len(items); lo += contextSessionReachBudget {
		hi := min(lo+contextSessionReachBudget, len(items))
		counts, err := s.ContentStore.CountBlocksEach(ctx, platstore.BlockQuery{ProjectID: projectID, Stream: reviewInboxStream}, words[lo:hi])
		if err != nil {
			return err
		}
		for k := range counts {
			items[lo+k].Blocks, items[lo+k].CountedAt = counts[k], now
		}
	}
	return rs.PutContextReach(ctx, projectID, reviewInboxStream, items)
}

// recountWorkspaceReach recounts the context reach of every project of a
// workspace, after a write to the workspace's terms (an import) that no
// project event announces. A recount that fails is logged; a session start
// counts what it needs.
func (s *Server) recountWorkspaceReach(ctx context.Context, wsID, wsSlug string) {
	if wsID == "" || s.ContentStore == nil {
		return
	}
	if _, ok := platstore.ContextReaches(s.ContentStore); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, contextReachRecountTimeout)
	defer cancel()
	projects, err := s.ContentStore.ListWorkspaceProjects(ctx, wsID)
	if err != nil {
		slog.WarnContext(ctx, "context reach: could not list the workspace's projects", "workspace", wsID, "error", err)
		return
	}
	for _, p := range projects {
		if err := s.recountContextReach(ctx, p.ID, "", wsSlug); err != nil {
			slog.WarnContext(ctx, "context reach: recount after a terms import failed", "project", p.ID, "error", err)
		}
	}
}
