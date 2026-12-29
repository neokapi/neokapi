package server

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termspush"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// proposeWaiting proposes, as the request's author, the change-set that
// releases what of the project's context log waits for their review, as a
// push through the worker does (termspush.Params.Release). One change-set
// stays open per author and project: a later one supersedes it, and one
// with the same release leaves it as it is. The request holds no edits of the
// terms, so those of the open one stay in review beside the release. It returns
// nil when nothing waits, or when this server keeps no change-sets.
func (s *Server) proposeWaiting(c *echo.Context, projectID string, key workspace.ProjectKey, sender string) (*venue.PushTermsOutcome, error) {
	ctx := c.Request().Context()
	release, err := s.waitingRelease(ctx, admission.Project{ID: projectID, Key: key}, sender)
	if err != nil || release == nil {
		return nil, err
	}
	actor, onBehalf := authorIdentity(c), onBehalfOf(c)
	edits, err := s.openEdits(ctx, projectID, actor, onBehalf, release)
	if err != nil {
		return nil, err
	}
	return s.proposeChangeSet(ctx, projectID, actor, onBehalf, s.mailOrigin(c), release, edits)
}

// openEdits are the edits of the terms that the author actor, acting for
// onBehalf, has in review from a project beside release, and nil when there are
// none.
func (s *Server) openEdits(ctx context.Context, projectID, actor, onBehalf string, release *knowledge.LogReleasePayload) (*apiclient.TermsEdits, error) {
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	open, err := s.KnowledgeStore.ListOpenChangeSetsByOrigin(ctx, proj.WorkspaceID, knowledge.PushOrigin(projectID, actor, onBehalf))
	if err != nil {
		return nil, err
	}
	for _, cs := range slices.Backward(open) {
		if cs.CreatedBy != actor {
			continue
		}
		stored, err := s.KnowledgeStore.ListOps(ctx, proj.WorkspaceID, cs.ID)
		if err != nil {
			return nil, err
		}
		held, err := knowledge.StillProposed(changeSetOpValues(stored), release)
		if err != nil {
			return nil, err
		}
		if len(held) > 0 && knowledge.SoleAuthor(cs, stored) {
			return editsOf(cs, held), nil
		}
	}
	return nil, nil
}

// waitingRelease is termspush.WaitingRelease in a transaction of its own, and
// nil when this server keeps no change-sets.
func (s *Server) waitingRelease(ctx context.Context, project admission.Project, sender string) (release *knowledge.LogReleasePayload, err error) {
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok || s.KnowledgeStore == nil || s.wsStores == nil || project.Key == "" {
		return nil, nil
	}
	err = txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) (err error) {
		release, err = termspush.WaitingRelease(ctx, tx, project, sender)
		return err
	})
	return release, err
}

// proposeChangeSet opens a change-set of the author actor, who acts for
// onBehalf when it is a tool. The change-set holds release and edits, either of
// which may be nil, and replaces the open one of the same author and project.
// origin is what the links in the emails to its reviewers start with.
func (s *Server) proposeChangeSet(ctx context.Context, projectID, actor, onBehalf string, origin mailOrigin, release *knowledge.LogReleasePayload, edits *apiclient.TermsEdits) (*venue.PushTermsOutcome, error) {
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
	}, edits)
	if err != nil {
		return nil, err
	}
	s.publishKnowledgeEventsIn(ctx, slug, actor, res.Events)
	if res.Submitted != nil {
		ctx, held := context.WithoutCancel(ctx), res.Outcome.ConceptsProposed
		if release != nil {
			held++
		}
		s.summonChangeSetReviewersIn(ctx, slug, origin, res.Submitted, held, res.Governed)
		if res.Outcome.ConceptsProposed > 0 {
			s.recordChangeSetImpact(ctx, slug, proj.WorkspaceID, res.Submitted.ID)
		}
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

// settleMerged brings the open change-sets of a workspace that release what waits
// in a project's log up to a merge of the change-set merged (settleReleases). The
// merge can have released nothing itself: an edit made in Bowrain can say what a
// push of the same term waits for. The merge stands when this fails, so a failure
// is logged.
func (s *Server) settleMerged(ctx context.Context, wsID, by, merged string) {
	projects := map[string]bool{}
	for _, status := range openChangeSets {
		list, err := s.KnowledgeStore.ListChangeSets(ctx, wsID, status)
		if err != nil {
			slog.ErrorContext(ctx, "list the open change-sets after a merge", "change_set_id", merged, "error", err)
			return
		}
		for _, cs := range list {
			ops, err := s.KnowledgeStore.ListOps(ctx, wsID, cs.ID)
			if err != nil {
				slog.ErrorContext(ctx, "read an open change-set after a merge", "change_set_id", cs.ID, "error", err)
				continue
			}
			releases, _ := knowledge.LogReleases(changeSetOpValues(ops))
			for _, r := range releases {
				projects[r.ProjectID] = true
			}
		}
	}
	for _, projectID := range slices.Sorted(maps.Keys(projects)) {
		// Nothing waits in a deleted project.
		if err := s.settleReleases(ctx, wsID, by, projectID); err != nil && !errors.Is(err, platstore.ErrNoContextProject) {
			slog.ErrorContext(ctx, "bring the open change-sets to a merged one", "project_id", projectID, "change_set_id", merged, "error", err)
		}
	}
}

// settleOpenChangeSets brings the open change-sets that release what waits in a
// project's log up to the answers of a push (settleReleases). The push stands
// when this fails, so a failure is logged.
func (s *Server) settleOpenChangeSets(ctx context.Context, by, projectID string) {
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err == nil {
		err = s.settleReleases(ctx, proj.WorkspaceID, by, projectID)
	}
	if err != nil {
		slog.ErrorContext(ctx, "bring the open change-sets to a pushed answer", "project_id", projectID, "error", err)
	}
}

// openChangeSets are the statuses of a change-set that nobody has settled.
var openChangeSets = []knowledge.ChangeSetStatus{knowledge.ChangeSetDraft, knowledge.ChangeSetInReview, knowledge.ChangeSetApproved}

// settleReleases brings the open change-sets of a workspace that release
// operations of projectID up to what still waits for review, after someone
// approved some of them, merged another change-set or answered what they would
// settle.
//
// One with nothing left to merge is retired: none of its operations still
// waits, or all that it holds is in force already, as after a colleague's
// change-set with the same edit was merged. One that releases an operation that
// no longer waits is replaced, for its author, by one that releases what of
// theirs waits now and holds the same edits of the terms, so a merge stays
// possible. The edits that an answered operation carries leave with it
// (knowledge.StillProposed). One that also holds an edit of another member stays
// for its reviewer to reject, since its author would propose that edit as their
// own. Any other stays, with the approval it has. While it is in review it shows
// what its merge would change now (renewReleases).
func (s *Server) settleReleases(ctx context.Context, wsID, by, projectID string) error {
	if s.KnowledgeStore == nil {
		return nil
	}
	key, _, waiting, err := s.projectWaiting(ctx, projectID)
	if err != nil {
		return err
	}
	slug, err := s.projectWorkspaceSlug(ctx, projectID)
	if err != nil {
		return err
	}
	project := admission.Project{ID: projectID, Key: key}
	for _, status := range openChangeSets {
		list, err := s.KnowledgeStore.ListChangeSets(ctx, wsID, status)
		if err != nil {
			return err
		}
		for _, cs := range list {
			stored, err := s.KnowledgeStore.ListOps(ctx, wsID, cs.ID)
			if err != nil {
				return err
			}
			ops := changeSetOpValues(stored)
			releases := releasesOf(ops, projectID)
			if len(releases) == 0 {
				continue
			}
			left := releaseLeft(releases, waiting)
			stands := allWait(releases, left)
			var release *knowledge.LogReleasePayload
			if !stands {
				if len(left) > 0 {
					if release, err = s.waitingRelease(ctx, project, waiting[left[0]]); err != nil {
						return err
					}
				}
				if ops, err = knowledge.StillProposed(ops, release); err != nil {
					return err
				}
			}
			empty := len(left) == 0 && len(ops) == 0
			if !empty {
				if empty, err = s.changesNothing(ctx, slug, project, ops, left); err != nil {
					return err
				}
			}
			switch {
			case empty:
				err = s.retireChangeSet(ctx, wsID, by, projectID, cs)
			case !stands && knowledge.SoleAuthor(cs, stored):
				err = s.renewRelease(ctx, projectID, cs, release, editsOf(cs, ops))
			case stands && cs.Status == knowledge.ChangeSetInReview:
				_, _, err = s.renewReleases(ctx, slug, wsID, cs.ID, nobodyViews)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// changesNothing reports whether a merge of ops, whose operations left of
// project still wait, would change nothing: the rules in force say all of it
// (admission.Undecided), and the terms hold every other edit of ops already.
func (s *Server) changesNothing(ctx context.Context, slug string, project admission.Project, ops []knowledge.ChangeSetOp, left []string) (bool, error) {
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return false, nil
	}
	var changes []admission.Difference
	if err := txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) (err error) {
		_, changes, err = admission.Undecided(ctx, tx, project, left)
		return err
	}); err != nil || len(changes) > 0 {
		return false, err
	}
	engine, err := s.knowledgeEngineFor(ctx, slug)
	if err != nil {
		return false, err
	}
	return engine.InForce(ctx, ops, project.ID)
}

// retireChangeSet abandons cs, which has nothing left to merge.
func (s *Server) retireChangeSet(ctx context.Context, wsID, by, projectID string, cs *knowledge.ChangeSet) error {
	engine := knowledge.NewEngine(nil, nil, s.KnowledgeStore)
	events, err := engine.AbandonChangeSet(ctx, wsID, s.KnowledgeStore, *cs)
	if err != nil {
		return err
	}
	slug, _ := s.projectWorkspaceSlug(ctx, projectID)
	closed := changesetEvent(knowledge.EventChangeSetAbandoned, wsID, cs.ID, by)
	closed.NothingLeft = true
	s.publishKnowledgeEventsIn(ctx, slug, by, append(events, closed))
	s.closeChangeSetReviewTasks(ctx, wsID, cs.ID, by)
	return nil
}

// renewRelease proposes, for the author of cs, a change-set with release and
// edits. The push origin they share supersedes cs. An approved one returns to
// review first, because its content is no longer what was approved.
func (s *Server) renewRelease(ctx context.Context, projectID string, cs *knowledge.ChangeSet, release *knowledge.LogReleasePayload, edits *apiclient.TermsEdits) error {
	origProject, author, onBehalf, ok := knowledge.PushOriginOf(cs.Origin)
	if !ok || origProject != projectID {
		return nil
	}
	if cs.Status == knowledge.ChangeSetApproved {
		if err := s.KnowledgeStore.SetChangeSetStatus(ctx, cs.WorkspaceID, cs.ID, knowledge.ChangeSetInReview); err != nil {
			return err
		}
	}
	_, err := s.proposeChangeSet(ctx, projectID, author, onBehalf, s.ownOrigin(), release, edits)
	return err
}

// editsOf are the edits ops of cs as a push proposes them, and nil when there
// are none.
func editsOf(cs *knowledge.ChangeSet, ops []knowledge.ChangeSetOp) *apiclient.TermsEdits {
	if len(ops) == 0 {
		return nil
	}
	held := make([]apiclient.ChangeSetOpInput, len(ops))
	for i, op := range ops {
		held[i] = apiclient.ChangeSetOpInput{Op: string(op.Op), Payload: op.Payload, BaseRev: op.BaseRev}
	}
	return &apiclient.TermsEdits{Proposal: &apiclient.TermsProposal{Name: cs.Name, Description: cs.Description, Ops: held}}
}

// releasesOf are the releases among ops of what waits in projectID, and none
// when ops release another project's operations too.
func releasesOf(ops []knowledge.ChangeSetOp, projectID string) []knowledge.LogReleasePayload {
	releases, err := knowledge.LogReleases(ops)
	if err != nil || slices.ContainsFunc(releases, func(r knowledge.LogReleasePayload) bool { return r.ProjectID != projectID }) {
		return nil
	}
	return releases
}

// releaseLeft names the operations that releases put in force and that still
// wait.
func releaseLeft(releases []knowledge.LogReleasePayload, waiting map[string]string) []string {
	var left []string
	for _, r := range releases {
		for _, id := range r.Ops {
			if _, waits := waiting[id]; waits && !slices.Contains(left, id) {
				left = append(left, id)
			}
		}
	}
	return left
}

// nobodyViews is the view of a renewal that no reader is waiting for.
func nobodyViews(string) bool { return false }

// allWait reports whether all that releases put in force still waits. left are
// the operations of theirs that do (releaseLeft).
func allWait(releases []knowledge.LogReleasePayload, left []string) bool {
	return !slices.ContainsFunc(releases, func(r knowledge.LogReleasePayload) bool {
		return slices.ContainsFunc(r.Ops, func(id string) bool { return !slices.Contains(left, id) })
	})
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
