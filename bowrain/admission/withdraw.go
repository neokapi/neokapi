package admission

import (
	"context"
	"errors"
	"slices"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A change that waits for review leaves it in two ways without an approval:
// somebody withdraws it, or somebody ends the suggestion it would settle.
// Both take it from its reviewer, so both follow one rule (MayWithdraw).

// HeldWhy says why a decision stands as a suggestion while a change somebody
// else sent to the same suggestion waits for review.
const HeldWhy = "a change somebody else proposed to the same rule waits for review, and a reviewer decides it"

// ErrMayNotWithdraw refuses a withdrawal MayWithdraw does not allow.
var ErrMayNotWithdraw = errors.New("only a reviewer, or the member who proposed all of it, may withdraw what waits for review")

// MayWithdraw reports whether p may take out of review what senders sent to
// the project: p holds the review permission there, or sent all of it.
func MayWithdraw(p principal.Principal, project Project, senders []string) bool {
	if p.At(project.ID).Has(ReviewPermission) {
		return true
	}
	return p.UserID != "" && !slices.ContainsFunc(senders, func(sender string) bool { return sender != p.UserID })
}

// Withdraw stops the waiting operations ids of a project from waiting, as p:
// they stay suggestions nobody has decided, and no approval puts them in
// force. An id that no longer waits is left as it is. When p may not withdraw
// every one that waits, it withdraws none and returns ErrMayNotWithdraw.
func Withdraw(ctx context.Context, tx platstore.ContextTx, p principal.Principal, project Project, ids []string) error {
	if err := tx.LockWorkspace(ctx, project.ID); err != nil {
		return err
	}
	if err := tx.LockContext(ctx, project.ID); err != nil {
		return err
	}
	entries, err := ReadProjectLog(ctx, tx, project.ID, project.Key)
	if err != nil {
		return err
	}
	waiting := WaitingIn(entries)
	still := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { _, ok := waiting[id]; return !ok })
	if len(still) == 0 {
		return nil
	}
	if !MayWithdraw(p, project, sendersOf(waiting, still)) {
		return ErrMayNotWithdraw
	}
	latest := ""
	for _, e := range entries {
		latest = max(latest, e.Op.ID)
	}
	verdict, err := VerdictSegment(project.Key, latest, still, nil, p.UserID)
	if err != nil {
		return err
	}
	return tx.PutContextObjects(ctx, project.ID, platstore.ServerPusher(), []platstore.ContextObject{verdict})
}

// sendersOf names who sent each of the waiting operations ids, one for each. A
// claim token's push has no member, and its sender is empty.
func sendersOf(waiting map[string]string, ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, waiting[id])
	}
	return out
}

// WaitingOn lists what waits for review to settle the suggestion id: the
// operation itself, a decision on it, and the terms written to carry out
// either. It returns the operations, in the order the log holds them, and the
// members who sent them, each once. waiting is WaitingIn of entries.
func WaitingOn(entries []Entry, waiting map[string]string, id string) (ids, senders []string) {
	if len(waiting) == 0 {
		return nil, nil
	}
	take := func(settles func(op workspace.Op) bool) {
		for _, e := range entries {
			sender, ok := waiting[e.Op.ID]
			if !ok || slices.Contains(ids, e.Op.ID) || !settles(e.Op) {
				continue
			}
			ids = append(ids, e.Op.ID)
			if sender != "" && !slices.Contains(senders, sender) {
				senders = append(senders, sender)
			}
		}
	}
	take(func(op workspace.Op) bool {
		_, target := contextop.ScopeOf(op)
		return op.ID == id || target == id
	})
	take(func(op workspace.Op) bool {
		origin, err := projector.OriginOf(op)
		return err == nil && origin.Cause != "" && (origin.Cause == id || slices.Contains(ids, origin.Cause))
	})
	return ids, senders
}

// decides reports an operation that ends a suggestion: one that keeps, drops
// or withdraws it in the ledger, keeps or drops it in the terms store, or
// resets the project's context to before it.
func decides(op workspace.Op) bool {
	switch op.Kind {
	case contextop.OpKindPrefix + string(contextop.KindKeep), contextop.OpKindPrefix + string(contextop.KindDrop),
		contextop.OpKindPrefix + string(contextop.KindWithdraw), workspace.OpContextReset:
		return true
	case projector.KindTerms:
		cause, _ := resolves(op)
		return cause != ""
	}
	return false
}

// settledBy lists the waiting operations that op, in force, would leave
// nothing to settle. waiting is WaitingIn of entries.
func settledBy(op workspace.Op, entries []Entry, waiting map[string]string) []string {
	if op.Kind == workspace.OpContextReset {
		return setAsideBy(op, entries, waiting)
	}
	_, on := contextop.ScopeOf(op)
	if op.Kind == projector.KindTerms {
		on, _ = resolves(op)
	}
	// A decision may name an earlier decision on the suggestion, which acts
	// on the suggestion too.
	acts := map[string]string{}
	for _, e := range entries {
		if _, target := contextop.ScopeOf(e.Op); target != "" {
			acts[e.Op.ID] = target
		}
	}
	var out []string
	for seen := map[string]bool{}; on != "" && !seen[on]; on = acts[on] {
		seen[on] = true
		ids, _ := WaitingOn(entries, waiting, on)
		out = append(out, ids...)
	}
	return out
}

// HeldAnswers lists the operations of judged that stand as suggestions
// because of what somebody else has waiting for review (HeldWhy).
func HeldAnswers(judged contextop.Judged) []workspace.Op {
	var out []workspace.Op
	for _, j := range judged.Ops {
		if j.Outcome == contextop.Suggested && j.Why == HeldWhy {
			out = append(out, j.Op)
		}
	}
	return out
}

// LeftWaiting lists the operations of the log entries that wait for review
// and that the held answer op leaves to a reviewer.
func LeftWaiting(entries []Entry, op workspace.Op) []string {
	return settledBy(op, entries, WaitingIn(entries))
}

// setAsideBy lists the waiting operations that the reset op sets aside.
func setAsideBy(op workspace.Op, entries []Entry, waiting map[string]string) []string {
	var log []workspace.Op
	for _, e := range entries {
		log = append(log, e.Op)
	}
	demoted := workspace.Demoted(log)
	// A demoted reset sets nothing aside.
	log = slices.DeleteFunc(log, func(held workspace.Op) bool { return held.Kind == workspace.OpContextReset && demoted[held.ID] })
	before, after := workspace.SetAside(log), workspace.SetAside(append(log, op))
	var out []string
	for _, e := range entries {
		if _, ok := waiting[e.Op.ID]; ok && after[e.Op.ID] && !before[e.Op.ID] {
			out = append(out, e.Op.ID)
		}
	}
	return out
}

// leaveToReview keeps as a suggestion each operation of the append that
// would settle, in force, what somebody else has waiting for review, when p
// may not withdraw that change (MayWithdraw). The change would otherwise have
// nothing left to do, and its approval would be refused as out of date.
func (l *logTx) leaveToReview(ctx context.Context, p principal.Principal, j contextop.Judged, adm contextop.Admission) (contextop.Judged, contextop.Admission, error) {
	if p.Kind == principal.System || p.At(l.project.ID).Has(ReviewPermission) || !slices.ContainsFunc(l.batch.Ops, decides) {
		return j, adm, nil
	}
	entries, err := ReadProjectLog(ctx, l.tx, l.project.ID, l.project.Key)
	if err != nil {
		return j, adm, err
	}
	waiting := WaitingIn(entries)
	if len(waiting) == 0 {
		return j, adm, nil
	}
	held := map[string]bool{}
	for _, op := range l.batch.Ops {
		outcome, judged := j.Outcome(op.ID)
		if !decides(op) || (!slices.Contains(j.Reinstated, op.ID) && !(judged && outcome == contextop.Admitted)) {
			continue
		}
		ids := settledBy(op, entries, waiting)
		held[op.ID] = len(ids) > 0 && !MayWithdraw(p, l.project, sendersOf(waiting, ids))
	}
	free := func(ids []string) []string {
		return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return held[id] })
	}
	j.Reinstated, adm.Reinstated, adm.Admitted = free(j.Reinstated), free(adm.Reinstated), free(adm.Admitted)
	j.Ops, adm.Demoted = slices.Clone(j.Ops), slices.Clone(adm.Demoted)
	for i, x := range j.Ops {
		if held[x.Op.ID] {
			j.Ops[i].Outcome, j.Ops[i].Why = contextop.Suggested, HeldWhy
			adm.Demoted = append(adm.Demoted, x.Op.ID)
		}
	}
	return j, adm, nil
}
