package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// This file holds who may decide a change-set. An approval says that the
// approver would make every change of it themselves, so it asks what a merge
// asks of the member who merges: that they manage each of its terms, in every
// project the term applies in and in its region. The approval, the merge, the
// queue, the summons and the change's page all ask here (Server.mayMake). A
// rejection takes the change from its reviewers, so it asks the same.
//
// The owner of the workspace approves their own change alone only while no other
// reviewer may approve any edit of it (admission.OthersMay). When another may approve some
// of its edits, the owner is asked to split it.

// errChangeSetEdited refuses a verdict on a change-set that was sent back,
// edited and sent again while the reviewer read it, or whose release was renewed
// meanwhile (renewReleases).
var errChangeSetEdited = errors.New("this change was edited while you read it; open it again")

// errApprovalLapsed refuses the merge of a change-set whose approver may no
// longer approve it.
var errApprovalLapsed = errors.New("the member who approved this change may no longer approve it, so it waits for approval again")

// errChangeSetUnread refuses a verdict on a change-set with an edit that cannot
// be read, or whose type is unknown here (knowledge.Edit.Unread).
var errChangeSetUnread = errors.New("this change has an edit that this server cannot read, so nobody can decide it; its author can withdraw it")

// Codes of the refusals above, and of the two that say who approves.
const (
	codeChangeSetEdited = "change_edited"
	codeChangeSetUnread = "change_unread"
	codeApprovalLapsed  = "approval_lapsed"
	codeApprovesOther   = "approves_other_member"
	codeSplitChange     = "split_change"
)

// changeEdits are the edits of one or more change-sets, with the projects whose
// waiting changes they release.
type changeEdits struct {
	sets [][]knowledge.Edit
	logs releasedLogs
}

// releasedLogs are the context keys of the projects whose waiting changes
// change-sets release, by the project's id. A project that was deleted took its
// log along, and is listed as gone.
type releasedLogs map[string]releasedLog

type releasedLog struct {
	key  workspace.ProjectKey
	gone bool
}

// releasedLogs reads the logs that the operations of change-sets release from.
// A question that is asked under a lock has them read before: whoever waits for
// the lock holds a connection, so a read from the pool under it could wait for
// them.
func (s *Server) releasedLogs(ctx context.Context, wsID string, sets ...[]knowledge.ChangeSetOp) (releasedLogs, error) {
	out := releasedLogs{}
	for _, ops := range sets {
		releases, err := knowledge.LogReleases(ops)
		if err != nil {
			return nil, err
		}
		for _, r := range releases {
			if _, read := out[r.ProjectID]; read {
				continue
			}
			key, err := s.releaseKey(ctx, wsID, r.ProjectID)
			if err != nil && !errors.Is(err, errNoProject) {
				return nil, err
			}
			out[r.ProjectID] = releasedLog{key: key, gone: err != nil}
		}
	}
	return out, nil
}

// mayMake answers for each edit of each change-set whether d's reader may make
// it themselves: a waiting change that it releases, or an edit of concepts, as
// they stand and as the edit leaves them. A concept whose place cannot be found
// counts as the whole workspace, and nobody may make an edit that cannot be
// read. tx reads the logs in the caller's transaction; without it they are read
// in one of their own. Beside the logs it reads what d has not read yet
// (termDecider.readAll).
func (s *Server) mayMake(ctx context.Context, tx platstore.ContextTx, d *termDecider, edits changeEdits) ([][]admission.Approval, error) {
	sets := edits.sets
	out := make([][]admission.Approval, len(sets))
	type waiting struct {
		answers []*admission.Approval
		ops     [][]string
	}
	released := map[string]*waiting{}
	for i, set := range sets {
		out[i] = make([]admission.Approval, len(set))
		for j, edit := range set {
			answer := &out[i][j]
			if edit.Unread {
				continue
			}
			answer.May = true
			if edit.Waiting != "" {
				w := released[edit.Project]
				if w == nil {
					w = &waiting{}
					released[edit.Project] = w
				}
				w.answers, w.ops = append(w.answers, answer), append(w.ops, []string{edit.Waiting})
				answer.Projects = []string{edit.Project}
				continue
			}
			concepts := edit.Concepts
			if edit.Unknown {
				concepts = append(slices.Clone(concepts), termtypes.Concept{})
			}
			for _, cp := range concepts {
				may, projects, err := d.decides(ctx, cp)
				if err != nil {
					return nil, err
				}
				answer.May = answer.May && may
				answer.Projects = append(answer.Projects, projects...)
			}
		}
	}
	for projectID, w := range released {
		log, read := edits.logs[projectID]
		if !read {
			return nil, fmt.Errorf("the log of project %s was not read for the change-set that releases from it", projectID)
		}
		if log.gone {
			continue // there is nothing to decide
		}
		may, err := s.mayApprove(ctx, tx, projectID, log.key, d, w.ops...)
		if err != nil {
			return nil, err
		}
		for i, answer := range w.answers {
			answer.May = may[i].May
			answer.Projects = append(answer.Projects, may[i].Projects...)
		}
	}
	return out, nil
}

// wholeOf is the answer for a change-set from the answers for its edits.
func wholeOf(edits []admission.Approval) admission.Approval {
	out := admission.Approval{May: true}
	for _, edit := range edits {
		out.May = out.May && edit.May
		out.Projects = append(out.Projects, edit.Projects...)
	}
	slices.Sort(out.Projects)
	out.Projects = slices.Compact(out.Projects)
	return out
}

// editsNow reads what the operations of each change-set edit, on the terms as
// they stand, for a question that no write follows.
func (s *Server) editsNow(ctx context.Context, wsID string, sets ...[]knowledge.ChangeSetOp) (out changeEdits, err error) {
	var tb knowledge.ConceptStore
	if s.wsStores != nil {
		held, err := s.wsStores.termsOf(ctx, wsID)
		if err != nil {
			return out, err
		}
		tb = held
	}
	if out.logs, err = s.releasedLogs(ctx, wsID, sets...); err != nil {
		return out, err
	}
	out.sets, err = knowledge.NewEngine(nil, tb, nil).EditsOf(ctx, sets...)
	return out, err
}

// mayMakeIn is mayMake for the whole of one change-set, on the terms tb and the
// logs tx. A change-set with an edit that cannot be read is errChangeSetUnread.
func (s *Server) mayMakeIn(ctx context.Context, tx platstore.ContextTx, tb knowledge.ConceptStore, logs releasedLogs, d *termDecider, ops []*knowledge.ChangeSetOp) (admission.Approval, error) {
	sets, err := knowledge.NewEngine(nil, tb, nil).EditsOf(ctx, changeSetOpValues(ops))
	if err != nil {
		return admission.Approval{}, err
	}
	if slices.ContainsFunc(sets[0], func(edit knowledge.Edit) bool { return edit.Unread }) {
		return admission.Approval{}, errChangeSetUnread
	}
	may, err := s.mayMake(ctx, tx, d, changeEdits{sets: sets, logs: logs})
	if err != nil {
		return admission.Approval{}, err
	}
	return wholeOf(may[0]), nil
}

// whoApproves lists those of members who may approve a change-set with the
// operations. When that cannot be read for one, they stay listed.
func (s *Server) whoApproves(ctx context.Context, wsID string, ops []knowledge.ChangeSetOp, members []string) []string {
	if s.AuthStore == nil || len(members) == 0 {
		return members
	}
	edits, err := s.editsNow(ctx, wsID, ops)
	if err != nil {
		slog.WarnContext(ctx, "cannot read what a change-set edits, so every reviewer is told of it", "workspace_id", wsID, "error", err)
		return members
	}
	return slices.DeleteFunc(slices.Clone(members), func(member string) bool {
		may, err := s.mayMake(ctx, nil, s.memberDecider(ctx, wsID, member), edits)
		if err != nil {
			slog.WarnContext(ctx, "cannot read whether a reviewer may approve a change-set, so they are told of it",
				"workspace_id", wsID, "user_id", member, "error", err)
			return false
		}
		return !wholeOf(may[0]).May
	})
}

// changeApprovals answers for the open changes in review whether the member
// userID, who decides as d, may approve each, and for one they wrote whether
// they approve it alone. mine are the changes they wrote, by id.
func (s *Server) changeApprovals(ctx context.Context, d *termDecider, wsID, userID string, open heldChanges, mine map[string]bool) (may, alone map[string]bool, err error) {
	may, alone = map[string]bool{}, map[string]bool{}
	var theirs, own []string
	for _, ch := range open.list {
		switch {
		case ch.Status != knowledge.ChangeSetInReview:
		case mine[ch.ID]:
			own = append(own, ch.ID)
		default:
			theirs = append(theirs, ch.ID)
		}
	}
	if len(theirs)+len(own) == 0 {
		return may, alone, nil
	}
	ids := slices.Concat(theirs, own)
	stored, err := s.KnowledgeStore.OpsOf(ctx, wsID, ids)
	if err != nil {
		return nil, nil, err
	}
	ops := make([][]knowledge.ChangeSetOp, len(ids))
	for i, id := range ids {
		ops[i] = changeSetOpValues(stored[id])
	}
	edits, err := s.editsNow(ctx, wsID, ops...)
	if err != nil {
		return nil, nil, err
	}
	can, err := s.mayMake(ctx, nil, d, changeEdits{sets: edits.sets[:len(theirs)], logs: edits.logs})
	if err != nil {
		return nil, nil, err
	}
	for i, id := range theirs {
		may[id] = wholeOf(can[i]).May
	}
	if len(own) > 0 {
		others, owns := s.othersApprove(ctx, nil, wsID, userID, len(own), func() (changeEdits, error) {
			return changeEdits{sets: edits.sets[len(theirs):], logs: edits.logs}, nil
		})
		for i, id := range own {
			alone[id] = owns && others[i].Nothing()
		}
	}
	return may, alone, nil
}

// approvesAlone reports for each group of waiting operations of a project
// whether rv approves it although they sent it, or no record says who did: they
// own the workspace, and no other reviewer may approve any of it. senders are
// who sent each group.
func (s *Server) approvesAlone(ctx context.Context, src deckSource, rv deckReviewer, groups, senders [][]string) []bool {
	alone := make([]bool, len(groups))
	var at []int
	own := changeEdits{logs: releasedLogs{src.project.ID: {key: src.key}}}
	for i, sent := range senders {
		if alone[i] = rv.solo; !rv.solo && (len(sent) == 0 || slices.Contains(sent, rv.userID)) {
			edits := make([]knowledge.Edit, len(groups[i]))
			for j, op := range groups[i] {
				edits[j] = knowledge.Edit{Project: src.project.ID, Waiting: op}
			}
			at, own.sets = append(at, i), append(own.sets, edits)
		}
	}
	if len(at) > 0 {
		others, owns := s.othersApprove(ctx, nil, src.wsID, rv.userID, len(at), func() (changeEdits, error) { return own, nil })
		for j, i := range at {
			alone[i] = owns && others[j].Nothing()
		}
	}
	return alone
}

// reviewChangeSet records review, an approval or a rejection, and moves its
// change-set out of review, when d's reader may make each of its changes
// (mayMake). ops are the operations the reviewer's standing was judged by. The
// question and the answer to it are one transaction, under the lock every write
// of the workspace's terms takes.
func (s *Server) reviewChangeSet(ctx context.Context, wsSlug string, d *termDecider, ops []*knowledge.ChangeSetOp, review *knowledge.ChangeSetReview) error {
	// What does not change under the lock is read before it is taken.
	logs, err := s.releasedLogs(ctx, review.WorkspaceID, changeSetOpValues(ops))
	if err != nil {
		return err
	}
	if err := d.readAll(ctx, logs); err != nil {
		return err
	}
	return s.inTermsTx(ctx, wsSlug, func(ctx context.Context, tx platstore.ContextTx, tb knowledge.ConceptStore, ks knowledge.Store) error {
		return knowledge.NewEngine(nil, tb, ks).ReviewChangeSet(ctx, ks, review, func(ctx context.Context, now []*knowledge.ChangeSetOp) error {
			if !knowledge.SameOps(ops, now) {
				return errChangeSetEdited
			}
			may, err := s.mayMakeIn(ctx, tx, tb, logs, d, now)
			if err == nil && !may.May {
				err = &approvesOther{projects: may.Projects}
			}
			return err
		})
	})
}

// inTermsTx runs fn on the stores of the workspace's terms, its logs and its
// change-sets, bound to one transaction under the workspace's lock. Where no
// log records the terms, or the logs are on another database, fn runs on the
// stores as they are and without tx.
func (s *Server) inTermsTx(ctx context.Context, wsSlug string, fn func(ctx context.Context, tx platstore.ContextTx, tb knowledge.ConceptStore, ks knowledge.Store) error) error {
	tb, rec, recorded, err := s.workspaceTermsLog(ctx, wsSlug)
	if err != nil {
		return err
	}
	if !recorded || rec.Pool != nil {
		var live knowledge.ConceptStore
		if s.wsStores != nil {
			if live, err = s.wsStores.getTerms(ctx, wsSlug); err != nil {
				return err
			}
		}
		return fn(ctx, nil, live, s.KnowledgeStore)
	}
	return tb.Locked(ctx, func(bound *sqlterms.PostgresStore) error {
		tx := bound.Runner()
		return fn(ctx, bstore.ContextTxOn(tx), bound, bindKnowledge(s.KnowledgeStore, tx))
	})
}

// mergeApproval is the approval that a governed change-set rests on, as it was read
// before the merge took its lock.
type mergeApproval struct {
	// by is the decider of the member who approved, with what they hold now.
	by *termDecider
	// ops are the operations of the change-set, and logs what they release from.
	ops  []*knowledge.ChangeSetOp
	logs releasedLogs
	// alone is the owner of the workspace when they approved their own change,
	// because no other member could, and empty for every other approval.
	alone string
}

// approvalStands refuses the merge of a governed change-set whose approver may
// no longer approve it, as errApprovalLapsed: they left the workspace or review
// no longer, or they decide no longer each of its terms, because their rights
// changed or a term moved to another region or project. So it does when the
// owner approved their own change and another member may approve it by now. One
// that was sent back and edited since the approval was read is
// errChangeSetEdited.
func (s *Server) approvalStands(ctx context.Context, tx platstore.ContextTx, tb knowledge.ConceptStore, ks knowledge.Store, wsID string, approval *mergeApproval, cs knowledge.ChangeSet) error {
	if approval == nil {
		return nil
	}
	reviews, err := approval.by.reviews()
	if err != nil {
		return err
	}
	if !reviews {
		return errApprovalLapsed
	}
	ops, err := ks.ListOps(ctx, wsID, cs.ID)
	if err != nil {
		return err
	}
	if !knowledge.SameOps(approval.ops, ops) {
		return errChangeSetEdited
	}
	may, err := s.mayMakeIn(ctx, tx, tb, approval.logs, approval.by, ops)
	if err == nil && !may.May {
		err = errApprovalLapsed
	}
	if err != nil || approval.alone == "" {
		return err
	}
	others, owns := s.othersApprove(ctx, tx, wsID, approval.alone, 1, func() (changeEdits, error) {
		sets, err := knowledge.NewEngine(nil, tb, nil).EditsOf(ctx, changeSetOpValues(ops))
		return changeEdits{sets: sets, logs: approval.logs}, err
	})
	if !owns || !others[0].Nothing() {
		return errApprovalLapsed
	}
	return nil
}

// approvalOn reads the approval that a governed change-set of the operations ops
// rests on, and nil for a change-set that needs none.
func (s *Server) approvalOn(ctx context.Context, wsID string, cs knowledge.ChangeSet, ops []*knowledge.ChangeSetOp, governed bool) (*mergeApproval, error) {
	if !governed || s.AuthStore == nil {
		return nil, nil
	}
	reviews, err := s.KnowledgeStore.ListReviews(ctx, wsID, cs.ID)
	if err != nil {
		return nil, err
	}
	approval := knowledge.StandingApproval(reviews)
	if approval == nil {
		return nil, fmt.Errorf("change-set %s is approved and names no approver", cs.ID)
	}
	out := &mergeApproval{by: s.memberDecider(ctx, wsID, approval.Reviewer), ops: ops}
	if approval.Basis == knowledge.BasisSoloOwner {
		out.alone = approval.Reviewer
	}
	if out.logs, err = s.releasedLogs(ctx, wsID, changeSetOpValues(ops)); err != nil {
		return nil, err
	}
	return out, out.by.readAll(ctx, out.logs)
}

// mayWithdraw reports whether the request's caller may take a change-set from
// those who review it: they may approve all of it, or they wrote all of it.
func (s *Server) mayWithdraw(c *echo.Context, wsID string, cs *knowledge.ChangeSet, ops []knowledge.ChangeSetOp) (bool, error) {
	ctx := c.Request().Context()
	userID, _ := c.Get("user_id").(string)
	if wrote, err := s.wroteAll(ctx, *cs, ops, userID); err != nil || wrote {
		return wrote, err
	}
	d := s.termDeciderOf(c, wsID)
	if reviews, err := d.reviews(); err != nil || !reviews {
		return false, err
	}
	edits, err := s.editsNow(ctx, wsID, ops)
	if err != nil {
		return false, err
	}
	may, err := s.mayMake(ctx, nil, d, edits)
	if err != nil {
		return false, err
	}
	return wholeOf(may[0]).May, nil
}

// wroteAll reports whether the member userID wrote a change-set and each of its
// operations, or a tool that acted for them did, and sent each change it
// releases that still waits.
func (s *Server) wroteAll(ctx context.Context, cs knowledge.ChangeSet, ops []knowledge.ChangeSetOp, userID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	writer := userID
	if _, _, onBehalf, ok := knowledge.PushOriginOf(cs.Origin); ok && onBehalf == userID {
		writer = cs.CreatedBy
	}
	if cs.CreatedBy != writer || slices.ContainsFunc(ops, func(op knowledge.ChangeSetOp) bool {
		return op.CreatedBy != "" && op.CreatedBy != writer && op.CreatedBy != userID
	}) {
		return false, nil
	}
	releases, err := knowledge.LogReleases(ops)
	if err != nil {
		return false, err
	}
	for _, r := range releases {
		_, _, waiting, err := s.projectWaiting(ctx, r.ProjectID)
		if errors.Is(err, platstore.ErrNoContextProject) {
			continue // nothing waits in a deleted project
		}
		if err != nil {
			return false, err
		}
		for _, id := range r.Ops {
			if sender, waits := waiting[id]; waits && sender != userID {
				return false, nil
			}
		}
	}
	return true, nil
}

// returnForApproval has an approved change-set wait for an approval again, and
// tells the members who may give it.
func (s *Server) returnForApproval(c *echo.Context, wsID string, cs *knowledge.ChangeSet, ops []knowledge.ChangeSetOp) error {
	if err := s.KnowledgeStore.SetChangeSetStatus(c.Request().Context(), wsID, cs.ID, knowledge.ChangeSetInReview); err != nil {
		return err
	}
	s.tellReturned(c, wsID, cs, ops)
	return nil
}

func (s *Server) tellReturned(c *echo.Context, wsID string, cs *knowledge.ChangeSet, ops []knowledge.ChangeSetOp) {
	actor, _ := c.Get("user_id").(string)
	s.publishKnowledgeEvents(c, []knowledge.MergeEvent{changesetEvent(knowledge.EventChangeSetReturned, wsID, cs.ID, actor)})
	s.summonChangeSetReviewers(c, cs, len(ops), true)
}

// othersApprove answers for each of n change-sets what the reviewers besides
// actor may approve, for an actor who owns the workspace. owns is false for
// anybody else. edits reads what the change-sets edit, once somebody is asked.
// tx is the caller's transaction, and nil outside one. It fails closed, as
// admission.AskOthers does.
func (s *Server) othersApprove(ctx context.Context, tx platstore.ContextTx, wsID, actor string, n int, edits func() (changeEdits, error)) (out []admission.OthersMay, owns bool) {
	var sets *changeEdits
	return admission.AskOthers(ctx, s.otherReviewers(), tx, wsID, actor, n, func(ctx context.Context, member principal.Member) ([][]bool, error) {
		if sets == nil {
			read, err := edits()
			if err != nil {
				return nil, err
			}
			sets = &read
		}
		d := s.deciderAt(wsID, member.At)
		if tx != nil {
			d.projects = func(ctx context.Context) ([]string, error) { return s.termsLandInOn(ctx, tx, wsID) }
		}
		// One who reviews in a project only answers what waits there. A change
		// of terms goes to the reviewers of the workspace.
		reviews, err := d.reviews()
		if err != nil {
			return nil, err
		}
		may, err := s.mayMake(ctx, tx, d, *sets)
		if err != nil {
			return nil, err
		}
		answers := make([][]bool, len(may))
		for i, set := range may {
			answers[i] = make([]bool, len(set))
			for j, edit := range set {
				answers[i][j] = edit.May && (reviews || sets.sets[i][j].Waiting != "")
			}
		}
		return answers, nil
	})
}

// soloReview answers for a change-set that actor wrote and the workspace of
// which they own: alone reports that no other reviewer may approve any of its
// edits, so actor approves it themselves (soloReviewOverride). split lists the
// edits that another member may approve while nobody may approve the whole:
// they are sent separately then.
func (s *Server) soloReview(ctx context.Context, wsID, actor string, ops []knowledge.ChangeSetOp) (alone bool, split []knowledge.Edit) {
	var edits changeEdits
	others, owns := s.othersApprove(ctx, nil, wsID, actor, 1, func() (_ changeEdits, err error) {
		edits, err = s.editsNow(ctx, wsID, ops)
		return edits, err
	})
	if !owns {
		return false, nil
	}
	if o := others[0]; !o.Whole {
		for i, may := range o.Edits {
			if may {
				split = append(split, edits.sets[0][i])
			}
		}
	}
	return others[0].Nothing(), split
}

// changeSplit names the terms of a change-set whose edits another member may
// approve, for its author, who splits it.
type changeSplit struct {
	Terms []string `json:"terms"`
	// MoreTerms counts the edits of terms that Terms does not name.
	MoreTerms int `json:"more_terms,omitempty"`
}

// splitTermsNamed is how many terms a changeSplit names.
const splitTermsNamed = 5

// splitOf names the terms that edits change, of those the reader may see, and
// nil for no edits.
func (s *Server) splitOf(ctx context.Context, wsID string, edits []knowledge.Edit, inView func(projectID string) bool) (*changeSplit, error) {
	if len(edits) == 0 {
		return nil, nil
	}
	out := &changeSplit{Terms: []string{}}
	waiting := map[string][][]string{}
	named, more := map[string]bool{}, map[string]bool{}
	add := func(id, name string) {
		switch {
		case named[name]:
		case name == "" || len(out.Terms) == splitTermsNamed:
			more[cmp.Or(name, id)] = true
		default:
			named[name] = true
			out.Terms = append(out.Terms, name)
		}
	}
	for _, edit := range edits {
		if edit.Waiting != "" {
			waiting[edit.Project] = append(waiting[edit.Project], []string{edit.Waiting})
			continue
		}
		id, name := "", ""
		for _, cp := range edit.Concepts {
			id = cmp.Or(id, cp.ID)
			if name == "" && len(cp.Terms) > 0 && termscope.VisibleTo(cp, inView) {
				name = cp.Terms[0].Text
			}
		}
		add(id, name)
	}
	for projectID, ops := range waiting {
		key, err := s.releaseKey(ctx, wsID, projectID)
		if err != nil {
			return nil, err
		}
		changes, err := s.waitingChanges(ctx, projectID, key, ops)
		if err != nil && !admission.IsNotWaiting(err) {
			return nil, err
		}
		for i, op := range ops {
			name := ""
			if err == nil && len(changes[i]) > 0 && inView(projectID) {
				name = changes[i][0].Term()
			}
			add(op[0], name)
		}
	}
	out.MoreTerms = len(more)
	return out, nil
}

// sentence asks the author of a change to split it.
func (p *changeSplit) sentence() string {
	terms := "some of these terms"
	if len(p.Terms) > 0 {
		quoted := make([]string, len(p.Terms))
		for i, term := range p.Terms {
			quoted[i] = "“" + term + "”"
		}
		terms = strings.Join(quoted, ", ")
		switch p.MoreTerms {
		case 0:
		case 1:
			terms += " and 1 other term"
		default:
			terms += fmt.Sprintf(" and %d other terms", p.MoreTerms)
		}
	}
	return "another member can approve the edits of " + terms + ", but not the whole change; send those edits separately"
}

// approvesOther refuses a verdict of a member who does not decide each term of
// the change. projects are the ones whose terms its reviewer manages.
type approvesOther struct{ projects []string }

func (e *approvesOther) Error() string {
	return "a member who manages all of these terms decides this change"
}

// changeSetApproval is who approves a change-set that waits for it.
type changeSetApproval struct {
	// May reports that the reader may make each of its changes themselves.
	May bool `json:"may"`
	// Projects names the projects whose terms the approver manages, of those
	// the reader may view, and MoreProjects counts the rest.
	Projects     []string `json:"projects,omitempty"`
	MoreProjects int      `json:"more_projects,omitempty"`
}

// approvalOf is what an approval shows its reader, who sees of the projects
// the ones in view.
func (s *Server) approvalOf(ctx context.Context, wsID string, a admission.Approval, inView func(projectID string) bool) (*changeSetApproval, error) {
	names, err := s.workspaceProjectNames(ctx, wsID)
	if err != nil {
		return nil, err
	}
	out := &changeSetApproval{May: a.May}
	for _, id := range a.Projects {
		if name := names[id]; name != "" && inView(id) && len(out.Projects) < projectsNamed {
			out.Projects = append(out.Projects, name)
		} else {
			out.MoreProjects++
		}
	}
	slices.Sort(out.Projects)
	return out, nil
}

// sentence says who decides, for an answer that refuses somebody else.
func (a *changeSetApproval) sentence() string {
	const who = "a member who manages these terms"
	switch {
	case len(a.Projects) == 0:
		return who + " in every project they apply in decides this change"
	case a.MoreProjects == 0:
		return fmt.Sprintf("%s in %s decides this change", who, strings.Join(a.Projects, ", "))
	case a.MoreProjects == 1:
		return fmt.Sprintf("%s in %s and 1 other project decides this change", who, strings.Join(a.Projects, ", "))
	}
	return fmt.Sprintf("%s in %s and %d other projects decides this change", who, strings.Join(a.Projects, ", "), a.MoreProjects)
}

// verdictRefusal answers a verdict that was not recorded.
func (s *Server) verdictRefusal(c *echo.Context, wsID string, err error) error {
	if other, ok := errors.AsType[*approvesOther](err); ok {
		who, err := s.approvalOf(c.Request().Context(), wsID, admission.Approval{Projects: other.projects}, s.viewableProjects(c))
		if err != nil {
			return serverErr(c, err)
		}
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: who.sentence(), Code: codeApprovesOther})
	}
	switch {
	case errors.Is(err, errChangeSetEdited):
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error(), Code: codeChangeSetEdited})
	case errors.Is(err, errChangeSetUnread):
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error(), Code: codeChangeSetUnread})
	case noSuch(err):
		return notFoundOr(c, err, "change-set")
	}
	return refusedOr(c, http.StatusConflict, err)
}
