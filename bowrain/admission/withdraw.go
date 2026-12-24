package admission

import (
	"context"
	"errors"
	"slices"
	"strings"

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

// links reads what an operation acts on, for contextop.Bearer: a context
// operation the one it targets, and a store write that keeps or drops a
// suggestion that suggestion, as the gate resolves it (resolves). Any other
// operation acts on nothing.
type links func(id string) (kind contextop.Kind, target string, held bool)

// linksIn are the links over a project's log and the batch a push adds to it.
func linksIn(entries []Entry, batch []workspace.Op) links {
	ops := make(map[string]workspace.Op, len(entries)+len(batch))
	for _, op := range batch {
		ops[op.ID] = op
	}
	for _, e := range entries {
		ops[e.Op.ID] = e.Op
	}
	return func(id string) (kind contextop.Kind, target string, held bool) {
		op, held := ops[id]
		if !held {
			return "", "", false
		}
		if name, ledger := strings.CutPrefix(op.Kind, contextop.OpKindPrefix); ledger {
			_, target = contextop.ScopeOf(op)
			return contextop.Kind(name), target, true
		}
		if cause, ok := resolves(op); ok {
			return contextop.KindKeep, cause, true
		}
		return contextop.KindEdit, "", true
	}
}

// bearer is the suggestion the operation id acts on, through however many
// operations: the id contextop.Bearer comes to, by the walk the ledger's fold
// takes.
func (l links) bearer(id string) string {
	bearer, _ := contextop.Bearer(id, l)
	return bearer
}

// anyOf reports whether ids holds the operation id or one it acts through to
// reach its suggestion, the suggestion included.
func (l links) anyOf(id string, ids map[string]bool) bool {
	met := false
	_, _ = contextop.Bearer(id, func(at string) (contextop.Kind, string, bool) {
		met = met || ids[at]
		return l(at)
	})
	return met
}

// WaitingOn returns a lookup of what waits for review to settle a
// suggestion: the operation itself, the decisions that act on it, through
// however many operations, and the terms written to carry out either. The
// lookup answers for any operation id with what waits on the suggestion it
// acts on: the operations, in the order the log holds them, and the members
// who sent them, each once. waiting is WaitingIn of entries.
func WaitingOn(entries []Entry, waiting map[string]string) func(id string) (ids, senders []string) {
	if len(waiting) == 0 {
		return func(string) (ids, senders []string) { return nil, nil }
	}
	return waitingOn(entries, waiting, linksIn(entries, nil))
}

func waitingOn(entries []Entry, waiting map[string]string, acts links) func(id string) (ids, senders []string) {
	type settling struct{ ids, senders []string }
	on := map[string]settling{}
	for _, e := range entries {
		sender, ok := waiting[e.Op.ID]
		if !ok {
			continue
		}
		at := []string{acts.bearer(e.Op.ID)}
		if origin, err := projector.OriginOf(e.Op); err == nil && origin.Cause != "" {
			if cause := acts.bearer(origin.Cause); cause != at[0] {
				at = append(at, cause)
			}
		}
		for _, id := range at {
			s := on[id]
			s.ids = append(s.ids, e.Op.ID)
			if sender != "" && !slices.Contains(s.senders, sender) {
				s.senders = append(s.senders, sender)
			}
			on[id] = s
		}
	}
	return func(id string) (ids, senders []string) {
		s := on[acts.bearer(id)]
		return slices.Clone(s.ids), slices.Clone(s.senders)
	}
}

// decides reports an operation that ends a suggestion: one that keeps, drops
// or withdraws it in the ledger, keeps or drops it in a store, or resets the
// project's context to before it.
func decides(op workspace.Op) bool {
	switch op.Kind {
	case contextop.OpKindPrefix + string(contextop.KindKeep), contextop.OpKindPrefix + string(contextop.KindDrop),
		contextop.OpKindPrefix + string(contextop.KindWithdraw), workspace.OpContextReset:
		return true
	}
	if !gated(op.Kind) {
		return false
	}
	_, ok := resolves(op)
	return ok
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
	waiting, acts := WaitingIn(entries), linksIn(entries, []workspace.Op{op})
	if op.Kind == workspace.OpContextReset {
		return setAsideBy(op, resettable(entries), waiting, acts)
	}
	ids, _ := waitingOn(entries, waiting, acts)(op.ID)
	return ids
}

// resettable is the log a reset is read over: the operations of entries,
// less the resets the server's verdicts demote, which set nothing aside.
func resettable(entries []Entry) []workspace.Op {
	log := make([]workspace.Op, 0, len(entries))
	for _, e := range entries {
		log = append(log, e.Op)
	}
	demoted := workspace.Demoted(log)
	return slices.DeleteFunc(log, func(op workspace.Op) bool { return op.Kind == workspace.OpContextReset && demoted[op.ID] })
}

// setAsideBy lists the waiting operations of log (resettable) that the reset
// op leaves without effect once it is added: it sets aside the operation, or
// one it acts through. A reset covers no store write, so a waiting one keeps
// its effect.
func setAsideBy(op workspace.Op, log []workspace.Op, waiting map[string]string, acts links) []string {
	before, aside := workspace.SetAside(log), workspace.SetAside(slices.Concat(log, []workspace.Op{op}))
	for id := range before {
		delete(aside, id)
	}
	var out []string
	for _, held := range log {
		if _, ok := waiting[held.ID]; ok && workspace.ResetKind(held.Kind) && acts.anyOf(held.ID, aside) {
			out = append(out, held.ID)
		}
	}
	return out
}

// leaveToReview keeps as a suggestion each operation of the append that
// would settle, in force, what somebody else has waiting for review, when p
// may not withdraw that change (MayWithdraw). The change would otherwise have
// nothing left to do, and its approval would be refused as out of date.
//
// What an operation settles is read over the log with the whole append in it,
// as the ledger will read it. Resets are added one at a time, each judged
// with the ones before it that take effect, so the resets that take effect
// together set aside nothing that is left to a reviewer.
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
	acts := linksIn(entries, l.batch.Ops)
	settles := waitingOn(entries, waiting, acts)
	log := resettable(entries)
	held := map[string]bool{}
	for _, op := range l.batch.Ops {
		outcome, judged := j.Outcome(op.ID)
		if !decides(op) || (!slices.Contains(j.Reinstated, op.ID) && !(judged && outcome == contextop.Admitted)) {
			continue
		}
		reset := op.Kind == workspace.OpContextReset
		var ids []string
		if reset {
			ids = setAsideBy(op, log, waiting, acts)
		} else {
			ids, _ = settles(op.ID)
		}
		held[op.ID] = len(ids) > 0 && !MayWithdraw(p, l.project, sendersOf(waiting, ids))
		if reset && !held[op.ID] {
			log = append(log, op)
		}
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
