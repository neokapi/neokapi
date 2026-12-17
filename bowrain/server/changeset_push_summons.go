package server

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/knowledge"
)

// pushChangeSetGroup is the durable consumer-group name for the summons of
// change-sets a push proposed. Stable by design (see contextGraphGroup).
const pushChangeSetGroup = "push-changeset-summons"

// pushWorkerSource is the event source of a push's change-sets, whether the
// push worker or the context objects route proposed them.
const pushWorkerSource = "sync-worker"

// subscribePushChangeSets summons the reviewers of a change-set a push
// proposed, and closes the review tasks of the ones it superseded.
//
// A push proposes its governed terminology edits in the worker, inside the
// transaction that stores its content, so the change-set is submitted after
// the request that carried it was answered. The worker publishes
// changeset.submitted and changeset.superseded once the push commits; this is
// where the summons a submit through the REST route makes in the request
// (HandleSubmitChangeSet) is made for them.
func (s *Server) subscribePushChangeSets() {
	if s.EventBus == nil || s.KnowledgeStore == nil {
		return
	}
	s.EventBus.SubscribeGroup(pushChangeSetGroup, s.handlePushedChangeSet)
}

// handlePushedChangeSet acts on one event the push worker published about a
// change-set. Events from any other source are the REST routes', which summon
// in the request. A merge from any source records in the project's log which
// of its decisions the merge carried out (establishMerged).
//
// A summons opens a task, writes notifications and sends mail, none of which
// a second delivery may repeat, so it runs once per event id. The error is the
// claim's: no summons was made, and the event is delivered again. Closing a
// superseded change-set's tasks is safe to repeat, since a closed task is not
// listed again.
func (s *Server) handlePushedChangeSet(ev platev.Event) error {
	if ev.Type == knowledge.EventChangeSetMerged {
		return s.establishMerged(context.Background(), ev)
	}
	if ev.Source != pushWorkerSource {
		return nil
	}
	switch ev.Type {
	case knowledge.EventChangeSetSubmitted:
		return s.actOnce(pushChangeSetGroup, ev, func() error {
			return s.summonPushedChangeSet(ev)
		})
	case knowledge.EventChangeSetSuperseded:
		if id := ev.Data["changeset_id"]; id != "" {
			s.closeChangeSetReviewTasks(context.Background(), ev.WorkspaceID, id, ev.Actor)
		}
	}
	return nil
}

// summonPushedChangeSet opens the review task for a change-set a push
// submitted, notifies its reviewers, and records its blast radius. It answers
// why no summons was made when the change-set could not be read, so the claim
// records the failure.
func (s *Server) summonPushedChangeSet(ev platev.Event) error {
	ctx := context.Background()
	wsSlug, csID := ev.Data["workspace_slug"], ev.Data["changeset_id"]
	if ev.WorkspaceID == "" || csID == "" {
		return nil
	}
	cs, err := s.KnowledgeStore.GetChangeSet(ctx, ev.WorkspaceID, csID)
	if err == nil && cs == nil {
		err = fmt.Errorf("change-set %s not found", csID)
	}
	if err != nil {
		slog.Warn("push change-set summons skipped: change-set unreadable",
			"workspace_id", ev.WorkspaceID, "change_set_id", csID, "error", err)
		return event.ClassError("read_changeset", fmt.Errorf("read change-set %s: %w", csID, err))
	}
	ops, err := s.KnowledgeStore.ListOps(ctx, ev.WorkspaceID, csID)
	if err != nil {
		slog.Warn("push change-set summons skipped: operations unreadable",
			"workspace_id", ev.WorkspaceID, "change_set_id", csID, "error", err)
		return event.ClassError("read_changeset", fmt.Errorf("read operations of change-set %s: %w", csID, err))
	}
	governed, _ := knowledge.ChangeSetIsGoverned(changeSetOpValues(ops))
	s.summonChangeSetReviewersIn(ctx, wsSlug, strings.TrimSuffix(s.Config.AppPublicURL, "/"), cs, len(ops), governed)
	s.recordChangeSetImpact(ctx, wsSlug, ev.WorkspaceID, csID)
	return nil
}
