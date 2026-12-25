package server

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termspush"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
)

// proposeWaiting proposes, as the request's author, the change-set that
// releases what of the project's context log waits for their review, as a
// push through the worker does (termspush.Params.Release). One change-set
// stays open per author and project: a later one supersedes it, and one
// with the same release leaves it as it is. It returns nil when nothing
// waits, or when this server keeps no change-sets.
func (s *Server) proposeWaiting(c *echo.Context, projectID string, key workspace.ProjectKey, sender string) (*venue.PushTermsOutcome, error) {
	return s.proposeRelease(c.Request().Context(), projectID, key, sender, authorIdentity(c), onBehalfOf(c), s.mailOrigin(c))
}

// proposeRelease is proposeWaiting for the author actor, acting for
// onBehalf when the author is a tool, with origin as what the
// links in the emails to its reviewers start with.
func (s *Server) proposeRelease(ctx context.Context, projectID string, key workspace.ProjectKey, sender, actor, onBehalf string, origin mailOrigin) (*venue.PushTermsOutcome, error) {
	if s.KnowledgeStore == nil || s.wsStores == nil || key == "" {
		return nil, nil
	}
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return nil, nil
	}
	project := admission.Project{ID: projectID, Key: key}
	var release *knowledge.LogReleasePayload
	if err := txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) (err error) {
		release, err = termspush.WaitingRelease(ctx, tx, project, sender)
		return err
	}); err != nil || release == nil {
		return nil, err
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	slug, err := s.projectWorkspaceSlug(ctx, projectID)
	if err != nil {
		return nil, err
	}
	tb, err := s.wsStores.getTerms(ctx, slug)
	if err != nil {
		return nil, err
	}
	res, err := termspush.Apply(ctx, termspush.Stores{Terms: tb, Knowledge: s.KnowledgeStore}, termspush.Params{
		WorkspaceID: proj.WorkspaceID, ProjectID: projectID,
		Actor: actor, OnBehalfOf: onBehalf,
		Release: func(context.Context) (*knowledge.LogReleasePayload, error) { return release, nil },
	}, nil)
	if err != nil {
		return nil, err
	}
	s.publishKnowledgeEventsIn(ctx, slug, actor, res.Events)
	if res.Submitted != nil {
		s.summonChangeSetReviewersIn(context.WithoutCancel(ctx), slug, origin, res.Submitted, 1, true)
	}
	return res.Outcome, nil
}

// settleAnswered withdraws the operations ops of a project from review, after
// p gave an answer that settles what those operations would settle, and
// brings the open change-sets up to what still waits. A change-set left as it
// was would hold a change that its merge refuses as out of date.
//
// Every withdrawal follows one rule, all of ops or none: p may approve each of
// them, or sent it (admission.Withdraw). Admission applied it to the answer
// too: an answer by a member who may not withdraw ops stands as a suggestion
// and settles nothing, and its caller names whose change still waits. p holds
// what the member may do on each project of the workspace (memberEverywhere).
// The answer stands when this fails, so a failure is logged.
func (s *Server) settleAnswered(ctx context.Context, wsID string, project admission.Project, p principal.Principal, ops []string) {
	if len(ops) == 0 {
		return
	}
	err := func() error {
		txs, ok := platstore.ContextTxs(s.ContentStore)
		if !ok {
			return errNoContextTx
		}
		ids := slices.Compact(slices.Sorted(slices.Values(ops)))
		if err := txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
			return admission.Withdraw(ctx, tx, p, project, ids)
		}); err != nil {
			return err
		}
		return s.settleReleases(ctx, wsID, p.UserID, project.ID)
	}()
	if err != nil {
		slog.ErrorContext(ctx, "bring the open change-sets to an answered suggestion", "project_id", project.ID, "error", err)
	}
}

// settleReleases brings the open change-sets of a workspace that only
// release operations of projectID up to what still waits for review, after
// someone approved some of them or answered what they would settle. A
// change-set none of whose operations still waits is retired: it has nothing
// left to merge. One that still releases some is replaced, for its author, by
// one that releases what of theirs waits now, so a merge stays possible. A
// change-set that also holds terms operations stays as it is for its
// reviewer.
func (s *Server) settleReleases(ctx context.Context, wsID, by, projectID string) error {
	if s.KnowledgeStore == nil {
		return nil
	}
	_, _, waiting, err := s.projectWaiting(ctx, projectID)
	if err != nil {
		return err
	}
	for _, status := range []knowledge.ChangeSetStatus{knowledge.ChangeSetDraft, knowledge.ChangeSetInReview, knowledge.ChangeSetApproved} {
		list, err := s.KnowledgeStore.ListChangeSets(ctx, wsID, status)
		if err != nil {
			return err
		}
		for _, cs := range list {
			ops, err := s.KnowledgeStore.ListOps(ctx, wsID, cs.ID)
			if err != nil {
				return err
			}
			left, only := releaseLeft(changeSetOpValues(ops), projectID, waiting)
			switch {
			case !only:
				continue
			case left == "":
				if err := s.retireChangeSet(ctx, wsID, by, projectID, cs); err != nil {
					return err
				}
			default:
				if err := s.renewRelease(ctx, wsID, projectID, cs, left); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// retireChangeSet abandons cs, which has nothing left to merge.
func (s *Server) retireChangeSet(ctx context.Context, wsID, by, projectID string, cs *knowledge.ChangeSet) error {
	engine := knowledge.NewEngine(nil, nil, s.KnowledgeStore)
	events, err := engine.AbandonChangeSet(ctx, wsID, s.KnowledgeStore, *cs)
	if err != nil {
		return err
	}
	slug, _ := s.projectWorkspaceSlug(ctx, projectID)
	s.publishKnowledgeEventsIn(ctx, slug, by, append(events, changesetEvent(knowledge.EventChangeSetAbandoned, wsID, cs.ID, by)))
	s.closeChangeSetReviewTasks(ctx, wsID, cs.ID, by)
	return nil
}

// renewRelease proposes, for the author of cs, the release of what of the
// pusher sender's operations waits now. The push origin they share
// supersedes cs.
func (s *Server) renewRelease(ctx context.Context, wsID, projectID string, cs *knowledge.ChangeSet, sender string) error {
	origProject, author, onBehalf, ok := knowledge.PushOriginOf(cs.Origin)
	if !ok || origProject != projectID {
		return nil
	}
	key, err := s.releaseKey(ctx, wsID, projectID)
	if err != nil {
		return err
	}
	_, err = s.proposeRelease(ctx, projectID, key, sender, author, onBehalf, s.ownOrigin())
	return err
}

// releaseLeft reports whether ops are releases of projectID only, and
// names the pusher of an operation of theirs that still waits, empty when
// none does.
func releaseLeft(ops []knowledge.ChangeSetOp, projectID string, waiting map[string]string) (sender string, only bool) {
	if len(ops) == 0 {
		return "", false
	}
	releases, err := knowledge.LogReleases(ops)
	if err != nil || len(releases) != len(ops) {
		return "", false
	}
	for _, r := range releases {
		if r.ProjectID != projectID {
			return "", false
		}
		for _, id := range r.Ops {
			if by, ok := waiting[id]; ok && sender == "" {
				sender = by
			}
		}
	}
	return sender, true
}

// releaseAuthors are the authors of cs that its own rows do not name: the
// member who sent each operation it releases that still waits, and the
// member a tool that opened it acted for. Separation of duties counts them
// as authors alongside the change-set's creator and the authors of its ops.
func (s *Server) releaseAuthors(ctx context.Context, cs knowledge.ChangeSet, ops []knowledge.ChangeSetOp) ([]string, error) {
	var out []string
	if _, _, onBehalf, ok := knowledge.PushOriginOf(cs.Origin); ok && onBehalf != "" {
		out = append(out, onBehalf)
	}
	releases, err := knowledge.LogReleases(ops)
	if err != nil {
		return nil, err
	}
	for _, r := range releases {
		_, _, waiting, err := s.projectWaiting(ctx, r.ProjectID)
		if errors.Is(err, platstore.ErrNoContextProject) {
			// Nothing waits in a deleted project.
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, id := range r.Ops {
			if sender := waiting[id]; sender != "" && !slices.Contains(out, sender) {
				out = append(out, sender)
			}
		}
	}
	return out, nil
}
