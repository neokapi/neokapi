package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/bowrain/termspush"
	"github.com/neokapi/neokapi/core/workspace"
)

// waitingApprovals is what each group of waiting operations of a project
// changes of the governed rules in force, as a reviewer is shown it before
// approving the group.
func (s *Server) waitingApprovals(ctx context.Context, projectID string, key workspace.ProjectKey, groups [][]string) ([]*contextReview, error) {
	diffs, err := s.waitingChanges(ctx, projectID, key, groups)
	if err != nil {
		return nil, err
	}
	out := make([]*contextReview, len(groups))
	for g, d := range diffs {
		r := &contextReview{Waiting: groups[g], Changes: make([]reviewChange, 0, len(d)), Digest: admission.ChangeDigest(d)}
		for _, x := range d {
			r.Changes = append(r.Changes, reviewChange{
				Kind: string(x.Key.Kind), ID: x.Key.ID, Locale: x.Key.Locale, Text: x.Text(), Before: x.Before, After: x.After,
			})
		}
		out[g] = r
	}
	return out, nil
}

// waitingChanges is admission.ChangesEach in a transaction of its own.
func (s *Server) waitingChanges(ctx context.Context, projectID string, key workspace.ProjectKey, groups [][]string) (out [][]admission.Difference, err error) {
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return nil, errNoContextTx
	}
	err = txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) (err error) {
		out, err = admission.ChangesEach(ctx, tx, admission.Project{ID: projectID, Key: key}, groups)
		return err
	})
	return out, err
}

// mayApprove answers for each group of waiting operations of a project what d's
// reader may do about it (admission.MayApprove), on tx or, without one, in a
// transaction of its own.
func (s *Server) mayApprove(ctx context.Context, tx platstore.ContextTx, projectID string, key workspace.ProjectKey, d *termDecider, groups ...[]string) (out []admission.Approval, err error) {
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok || len(groups) == 0 || d == nil {
		return make([]admission.Approval, len(groups)), nil
	}
	p, err := d.everywhere(ctx, projectID)
	if err != nil {
		return nil, err
	}
	read := func(ctx context.Context, tx platstore.ContextTx) (err error) {
		out, err = admission.MayApprove(ctx, tx, p, admission.Project{ID: projectID, Key: key}, groups)
		return err
	}
	if tx != nil {
		err = read(ctx, tx)
	} else {
		err = txs.InContextTx(ctx, read)
	}
	return out, err
}

// errShownStale refuses an approval: the change that waits differs from
// what the reviewer was shown.
var errShownStale = errors.New("the change differs from what was shown for review")

// approvalRefused refuses an approval for a reason the caller answers as is.
type approvalRefused struct {
	status int
	body   ErrorResponse
}

func (r *approvalRefused) Error() string { return r.body.Error }

// approveShown approves the operations that wait to settle card as rv, when
// the reviewer was shown exactly what they change now: the same waiting
// operations and the same digest of their difference. It refuses with
// *approvalRefused, or with errShownStale when the change moved.
func (s *Server) approveShown(c *echo.Context, src deckSource, rv deckReviewer, card contextDeckCard, shown *reviewShown) error {
	if !card.decides || !slices.Contains(card.Actions, deckActionKeep) {
		return &approvalRefused{http.StatusForbidden, ErrorResponse{
			Error: "this change may not be approved by its reader", Code: cmp.Or(card.KeepRefused, deckCodeNotOffered),
		}}
	}
	if shown == nil || shown.Digest == "" {
		return &approvalRefused{http.StatusPreconditionRequired, ErrorResponse{
			Error: "this app did not send what it showed of the change; update the app and refresh", Code: deckCodeUpdateApp,
		}}
	}
	if !sameSet(shown.Waiting, card.waiting) {
		return errShownStale
	}
	ctx := c.Request().Context()
	p, err := rv.terms.everywhere(ctx, src.project.ID)
	if err != nil {
		return err
	}
	released, err := s.releaseWaiting(ctx, src.project.ID, src.key, p, card.waiting, shown.Digest)
	if len(released.Ops) > 0 {
		// What is in force is told even when a later step failed.
		s.emitApprovedContext(c, src.project.ID, card.Item.ID, card.Basis, released)
	}
	if err != nil {
		if _, ok := errors.AsType[*admission.Overtaken](err); ok {
			return errShownStale
		}
		if errors.Is(err, admission.ErrMayNotApprove) {
			return &approvalRefused{http.StatusForbidden, ErrorResponse{Error: err.Error(), Code: keepRefusedNoPermission}}
		}
		return err
	}
	s.recordSelfReview(c, src, rv, card)
	return nil
}

// sameSet reports whether a and b hold the same strings, in any order.
func sameSet(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// releaseWaiting puts in force the operations ids of a project that wait for
// review, as the member p approved them after being shown what they change
// (shown, a digest). It returns *admission.Overtaken, and changes nothing,
// when they change anything else by now. The workspace's terms and voice
// profiles are then brought to the logs, as after a push.
//
// It returns what the approval put in force, beside an error too when a step
// after the approval failed: the approval stands.
func (s *Server) releaseWaiting(ctx context.Context, projectID string, key workspace.ProjectKey, p principal.Principal, ids []string, shown string) (admission.Released, error) {
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return admission.Released{}, errNoContextTx
	}
	project := admission.Project{ID: projectID, Key: key}
	var released admission.Released
	if err := txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) (err error) {
		released, err = admission.Release(ctx, tx, project, p, ids, shown)
		return err
	}); err != nil {
		return admission.Released{}, err
	}
	if err := s.materializeProjectTerms(ctx, projectID); err != nil {
		return released, err
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil || proj == nil {
		return released, err
	}
	if err := s.materializeVoice(ctx, proj.WorkspaceID); err != nil {
		return released, err
	}
	return released, s.settleReleases(ctx, proj.WorkspaceID, p.UserID, projectID)
}

// releaseKey is the context key of a project of workspace wsID whose waiting
// operations a change-set releases.
func (s *Server) releaseKey(ctx context.Context, wsID, projectID string) (workspace.ProjectKey, error) {
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return "", noSuchProject(err)
	}
	if proj == nil || proj.WorkspaceID != wsID {
		return "", fmt.Errorf("change-set releases operations of project %s, which is not in this workspace", projectID)
	}
	cos, ok := s.contextObjects()
	if !ok {
		return "", errNoContextTx
	}
	raw, err := cos.ContextKey(ctx, projectID)
	return workspace.ProjectKey(raw), err
}

// errMergeSuggests refuses a merge that would leave an edit of the change-set
// standing as a suggestion. The change-set stays as it was.
var errMergeSuggests = errors.New("this change edits terms that another member decides, so nothing was merged; it stays open until a member who manages all of its terms merges it")

// codeMergeSuggests is the code of errMergeSuggests.
const codeMergeSuggests = "terms_decided_by_others"

// mergeInOne merges cs, putting in force the waiting operations its
// releases hold, in one transaction: either all of it takes effect or none
// of it does. The caller has checked the merge gate (knowledge.MergeGate).
//
// The transaction takes the workspace's context lock and then its terms
// lock (sqlterms.PostgresStore.Locked); the releases, the fold of the logs
// into the terms rows, and the engine's terms and knowledge writes all run
// on it, so none of them waits on a lock another connection of this merge
// holds. A release that an approval of exactly its operations already
// settled is skipped (admission.MergeRelease). On a failure nothing is
// applied, so the result names no applied operation.
//
// A merge whose edits admission would leave standing as suggestions, because
// p, who merges, does not decide one of the terms where it applies, is
// errMergeSuggests. So is one that would release a change p may not approve.
// approval is what the change-set rests on, and nil for one that needs none
// (approvalStands).
//
// It also returns what each of releases put in force, in their order: zero
// for one that was settled already, and nothing on a failure.
func (s *Server) mergeInOne(ctx context.Context, wsSlug, wsID string, p principal.Principal, approval *mergeApproval, cs knowledge.ChangeSet, releases []knowledge.LogReleasePayload) (*knowledge.MergeResult, []admission.Released, error) {
	tb, rec, recorded, err := s.workspaceTermsLog(ctx, wsSlug)
	if err != nil {
		return nil, nil, err
	}
	ctx, outcome := termslog.WithOutcome(ctx)
	if approval != nil && approval.alone != "" {
		ctx = termslog.WithAlone(ctx)
	}
	takesEffect := func() error {
		if outcome.Suggested() {
			return errMergeSuggests
		}
		return nil
	}
	if !recorded || rec.Pool != nil {
		if len(releases) > 0 {
			return nil, nil, errNoContextTx
		}
		engine, err := s.knowledgeEngineFor(ctx, wsSlug)
		if err != nil {
			return nil, nil, err
		}
		live, err := s.wsStores.getTerms(ctx, wsSlug)
		if err != nil {
			return nil, nil, err
		}
		if err := s.approvalStands(ctx, nil, live, s.KnowledgeStore, wsID, approval, cs); err != nil {
			return nil, nil, err
		}
		res, err := engine.WithApplied(takesEffect).MergeChangeSet(ctx, wsID, s.KnowledgeStore, cs)
		return res, nil, err
	}
	keys := make([]workspace.ProjectKey, len(releases))
	for i, r := range releases {
		if keys[i], err = s.releaseKey(ctx, wsID, r.ProjectID); err != nil {
			return nil, nil, err
		}
	}
	var res *knowledge.MergeResult
	released := make([]admission.Released, len(releases))
	err = tb.Locked(ctx, func(bound *sqlterms.PostgresStore) error {
		tx := bound.Runner()
		ctxTx := bstore.ContextTxOn(tx)
		ks := bindKnowledge(s.KnowledgeStore, tx)
		if err := s.approvalStands(ctx, ctxTx, bound, ks, wsID, approval, cs); err != nil {
			return err
		}
		for i, r := range releases {
			project := admission.Project{ID: r.ProjectID, Key: keys[i]}
			if !r.Terms {
				// It is from before an approval wrote the terms of a rule, so
				// its digest leaves them out.
				now, shown, err := termspush.ReleaseNow(ctx, ctxTx, project, r)
				if err != nil && !admission.IsNotWaiting(err) {
					return err
				}
				if shown {
					r = now
				}
			}
			var err error
			if released[i], err = admission.MergeRelease(ctx, ctxTx, project, p, r.Ops, r.Digest); err != nil {
				if errors.Is(err, admission.ErrMayNotApprove) {
					return errMergeSuggests
				}
				return err
			}
		}
		engine := knowledge.NewEngine(s.ContentStore, bound, ks).WithApplied(takesEffect)
		if len(releases) > 0 {
			// The releases are in the logs, and the rows still hold the terms
			// from before them.
			var open, settled []knowledge.LogReleasePayload
			for i, r := range releases {
				if len(released[i].Ops) > 0 {
					open = append(open, r)
				} else {
					settled = append(settled, r)
				}
			}
			var err error
			if engine, res, err = engine.BeforeRelease(ctx, wsID, ks, cs, open, settled); err != nil {
				return err
			}
			if err := rec.Materialize(ctx, tx, bound); err != nil {
				return err
			}
		}
		var merr error
		res, merr = engine.MergeChangeSet(ctx, wsID, ks, cs)
		return merr
	})
	if err != nil {
		if res != nil {
			res.AppliedOps = nil
		}
		return res, nil, err
	}
	s.touchTermsGraph(rec.WorkspaceID)
	if len(releases) > 0 {
		// The voice rows are a projection of the logs the merge committed;
		// the next write that touches them brings them up to date.
		if err := s.materializeVoice(ctx, wsID); err != nil {
			slog.ErrorContext(ctx, "bring the voice rows to a merged change-set", "workspace_id", wsID, "change_set_id", cs.ID, "error", err)
		}
	}
	return res, released, nil
}

// renewReleases brings the releases of a change-set to what they change now, and
// has an approved one wait for an approval again: a merge writes what its
// approver was shown. It returns the words that changed since, of the projects
// that inView reports true for, and whether it renewed anything. It does not
// where nothing is left to decide.
func (s *Server) renewReleases(ctx context.Context, wsSlug, wsID, changeSetID string, inView func(projectID string) bool) (words []string, renewed bool, err error) {
	ops, err := s.KnowledgeStore.ListOps(ctx, wsID, changeSetID)
	if err != nil {
		return nil, false, err
	}
	logs, err := s.releasedLogs(ctx, wsID, changeSetOpValues(ops))
	if err != nil {
		return nil, false, err
	}
	// Who may see a project is read after the lock is given back.
	edited := map[string][]string{}
	err = s.inTermsTx(ctx, wsSlug, func(ctx context.Context, tx platstore.ContextTx, _ knowledge.ConceptStore, ks knowledge.Store) error {
		pg, ok := ks.(*knowledge.PostgresKnowledgeStore)
		if !ok || tx == nil {
			return nil
		}
		held, err := ks.ListOps(ctx, wsID, changeSetID)
		if err != nil {
			return err
		}
		if !knowledge.SameOps(ops, held) {
			return errChangeSetEdited
		}
		for _, op := range held {
			releases, err := knowledge.LogReleases([]knowledge.ChangeSetOp{*op})
			if err != nil {
				return err
			}
			for _, r := range releases {
				now, shown, err := termspush.ReleaseNow(ctx, tx, admission.Project{ID: r.ProjectID, Key: logs[r.ProjectID].key}, r)
				if admission.IsNotWaiting(err) {
					continue
				}
				if err != nil {
					return err
				}
				if shown || len(now.Changes) == 0 {
					continue
				}
				if err := pg.RenewRelease(ctx, wsID, changeSetID, op.Seq, now); err != nil {
					return err
				}
				renewed = true
				fresh, gone := termspush.ChangedSince(r, now)
				for _, c := range slices.Concat(fresh, gone) {
					if c.Kind == string(admission.RuleTerm) {
						edited[r.ProjectID] = append(edited[r.ProjectID], c.Text)
					}
				}
			}
		}
		if !renewed {
			return nil
		}
		cs, err := ks.GetChangeSet(ctx, wsID, changeSetID)
		if err != nil || cs == nil || cs.Status != knowledge.ChangeSetApproved {
			return err
		}
		return ks.SetChangeSetStatus(ctx, wsID, changeSetID, knowledge.ChangeSetInReview)
	})
	if err != nil {
		return nil, false, err
	}
	for projectID, of := range edited {
		if inView(projectID) {
			words = append(words, of...)
		}
	}
	slices.Sort(words)
	return slices.Compact(words), renewed, nil
}

// maxWordsNamed is the most words that the sentence of a refused merge names.
const maxWordsNamed = 3

// renewedSentence says why a merge was refused after renewReleases.
func renewedSentence(words []string) string {
	const rest = " since this change was approved, so nothing was merged; the change now shows what it does today and waits for approval again"
	if len(words) == 0 {
		return "its terms were edited" + rest
	}
	quoted := make([]string, 0, maxWordsNamed)
	for _, w := range words[:min(len(words), maxWordsNamed)] {
		quoted = append(quoted, strconv.Quote(w))
	}
	said := strings.Join(quoted, ", ")
	if more := len(words) - len(quoted); more > 0 {
		said += fmt.Sprintf(" and %d more", more)
	}
	if len(words) == 1 {
		return said + " was edited" + rest
	}
	return said + " were edited" + rest
}

// bindKnowledge is ks with its statements on tx, when it is a store that
// can run on a caller's transaction.
func bindKnowledge(ks knowledge.Store, tx storage.Runner) knowledge.Store {
	if pg, ok := ks.(*knowledge.PostgresKnowledgeStore); ok {
		return pg.Bind(tx)
	}
	return ks
}

// withdrawReleases stops what the change-set's releases hold from waiting,
// as p, when p abandons the change-set or rejects it: the operations stay
// suggestions nobody decided.
//
// An operation another undecided change-set of the workspace also releases
// stays waiting for that one. decided names the change-set being decided.
func (s *Server) withdrawReleases(ctx context.Context, wsID string, p principal.Principal, decided string, releases []knowledge.LogReleasePayload) error {
	if len(releases) == 0 {
		return nil
	}
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return errNoContextTx
	}
	held, err := s.releasedElsewhere(ctx, wsID, decided)
	if err != nil {
		return err
	}
	for _, r := range releases {
		ids := slices.DeleteFunc(slices.Clone(r.Ops), func(id string) bool { return held[id] })
		if len(ids) == 0 {
			continue
		}
		key, err := s.releaseKey(ctx, wsID, r.ProjectID)
		if errors.Is(err, errNoProject) {
			// The operations went with the project.
			continue
		}
		if err != nil {
			return err
		}
		project := admission.Project{ID: r.ProjectID, Key: key}
		if err := txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
			return admission.Withdraw(ctx, tx, p, project, ids)
		}); err != nil {
			return err
		}
	}
	return nil
}

// releasedElsewhere names the log operations the undecided change-sets of
// a workspace other than except release.
func (s *Server) releasedElsewhere(ctx context.Context, wsID, except string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, status := range []knowledge.ChangeSetStatus{knowledge.ChangeSetDraft, knowledge.ChangeSetInReview, knowledge.ChangeSetApproved} {
		list, err := s.KnowledgeStore.ListChangeSets(ctx, wsID, status)
		if err != nil {
			return nil, err
		}
		for _, cs := range list {
			if cs.ID == except {
				continue
			}
			ops, err := s.KnowledgeStore.ListOps(ctx, wsID, cs.ID)
			if err != nil {
				return nil, err
			}
			releases, err := knowledge.LogReleases(changeSetOpValues(ops))
			if err != nil {
				return nil, err
			}
			for _, r := range releases {
				for _, id := range r.Ops {
					out[id] = true
				}
			}
		}
	}
	return out, nil
}

// contextReview is what a change that waits for review does, as a client
// shows it to a reviewer: who proposed it, by name, the waiting operations,
// each rule they change, and a digest of those changes. A keep sends back
// Waiting and Digest (reviewShown), and the approval holds only while both
// still match.
type contextReview struct {
	ProposedBy []string `json:"proposed_by,omitempty"`

	Waiting []string       `json:"waiting"`
	Changes []reviewChange `json:"changes"`
	Digest  string         `json:"digest"`
}

// reviewChange is one rule a waiting change changes: its value before and
// after, either empty when the rule is added or removed.
type reviewChange struct {
	Kind   string `json:"kind"`
	ID     string `json:"id,omitempty"`
	Locale string `json:"locale,omitempty"`
	Text   string `json:"text,omitempty"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// reviewShown is what a client showed of a waiting change when the reviewer
// approved it.
type reviewShown struct {
	Waiting []string `json:"waiting"`
	Digest  string   `json:"digest"`
}

// isOvertaken reports whether err refuses a release whose change moved.
func isOvertaken(err error) bool {
	_, ok := errors.AsType[*admission.Overtaken](err)
	return ok
}
