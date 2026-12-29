package admission

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A change that waits for review leaves it in two ways without an approval:
// somebody withdraws or rejects it, or somebody ends the suggestion it would
// settle. Both decide it, so both follow one rule (mayEnd): the member who may
// approve a change may end it, and so may the one who sent it.

// HeldWhy says why a decision stands as a suggestion while a change somebody
// else sent to the same suggestion waits for review.
const HeldWhy = "a change somebody else proposed to the same rule waits for review, and a reviewer decides it"

// ErrMayNotWithdraw refuses to take a change out of review for a member who
// neither may approve it nor sent it.
var ErrMayNotWithdraw = errors.New("only a member who may approve all of it, or the one who proposed all of it, may withdraw what waits for review")

// mayEnd names which of the waiting operations of a project p may take out of
// review: each that p sent, and each that p may approve (MayApprove). waiting
// holds who sent each (WaitingIn), and entries is the project's log. A claim
// token's push has no member, and its sender is empty.
func mayEnd(ctx context.Context, logs *sharedReading, entries []Entry, p principal.Principal, project Project, waiting map[string]string) (map[string]bool, error) {
	out := map[string]bool{}
	var others [][]string
	for _, id := range slices.Sorted(maps.Keys(waiting)) {
		if p.UserID != "" && waiting[id] == p.UserID {
			out[id] = true
		} else {
			others = append(others, []string{id})
		}
	}
	if len(others) == 0 || !p.At(project.ID).Has(ReviewPermission) {
		return out, nil
	}
	may, err := mayApprove(ctx, logs, entries, p, project, others)
	if err != nil {
		return nil, err
	}
	for i, ids := range others {
		if may[i].May {
			out[ids[0]] = true
		}
	}
	return out, nil
}

// Withdraw stops the waiting operations ids of a project from waiting, as p:
// they stay suggestions nobody has decided, and no approval puts them in
// force. An id that no longer waits is left as it is. When p may not withdraw
// every one that waits, it withdraws none and returns ErrMayNotWithdraw.
func Withdraw(ctx context.Context, tx platstore.ContextTx, p principal.Principal, project Project, ids []string) error {
	if err := lock(ctx, tx, project); err != nil {
		return err
	}
	entries, err := ReadProjectLog(ctx, tx, project.ID, project.Key)
	if err != nil {
		return err
	}
	waiting := WaitingIn(entries)
	maps.DeleteFunc(waiting, func(id, _ string) bool { return !slices.Contains(ids, id) })
	if len(waiting) == 0 {
		return nil
	}
	ends, err := mayEnd(ctx, &sharedReading{tx: tx}, entries, p, project, waiting)
	if err != nil {
		return err
	}
	if len(ends) < len(waiting) {
		return ErrMayNotWithdraw
	}
	still := slices.Sorted(maps.Keys(waiting))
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

// lock holds the workspace and the project's log until the transaction ends. A
// transaction can take both again.
func lock(ctx context.Context, tx platstore.ContextTx, project Project) error {
	if err := tx.LockWorkspace(ctx, project.ID); err != nil {
		return err
	}
	return tx.LockContext(ctx, project.ID)
}

// Settle stops the waiting operations ids of a project from waiting, as p
// (Withdraw), after an answer about them took effect. An answer that ends a
// suggestion settles all that waits on it, and the terms that say the same
// (termsOfEnded). One that keeps the suggestion settles what says the same, and
// leaves a change of its wording to a reviewer (stillAsked).
func Settle(ctx context.Context, tx platstore.ContextTx, p principal.Principal, project Project, ids []string) error {
	if err := lock(ctx, tx, project); err != nil {
		return err
	}
	entries, err := ReadProjectLog(ctx, tx, project.ID, project.Key)
	if err != nil {
		return err
	}
	stands, err := standsIn(ctx, entries)
	if err != nil {
		return err
	}
	asked, err := stillAsked(ctx, tx, project, entries, stands, ids)
	if err != nil {
		return err
	}
	settled := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return asked[id] })
	terms, err := termsOfEnded(ctx, tx, project, entries, stands, settled)
	if err != nil {
		return err
	}
	if len(terms) > 0 {
		// The answer settles the rest also where p may not end the terms.
		if err := Withdraw(ctx, tx, p, project, slices.Concat(settled, terms)); !errors.Is(err, ErrMayNotWithdraw) {
			return err
		}
	}
	return Withdraw(ctx, tx, p, project, settled)
}

// stillAsked names those of the waiting operations ids that a reviewer has
// something to decide about although their suggestion is in force: their
// approval would change what it says. What one member sent about one suggestion
// is judged together, since a rule and the terms that carry it out never part.
func stillAsked(ctx context.Context, tx platstore.ContextTx, project Project, entries []Entry, stands outcomes, ids []string) (map[string]bool, error) {
	type about struct{ suggestion, sender string }
	waiting, acts := WaitingIn(entries), linksIn(entries, nil)
	sent := map[about][]string{}
	for _, e := range entries {
		sender, waits := waiting[e.Op.ID]
		if !waits || !slices.Contains(ids, e.Op.ID) {
			continue
		}
		id := e.Op.ID
		if origin, err := projector.OriginOf(e.Op); err == nil && origin.Cause != "" {
			id = origin.Cause
		}
		if on := acts.bearer(id); stands.kept[on] {
			at := about{on, sender}
			sent[at] = append(sent[at], e.Op.ID)
		}
	}
	if len(sent) == 0 {
		return nil, nil
	}
	groups := slices.Collect(maps.Values(sent))
	changes, before, err := changesEach(ctx, tx, project, groups)
	if err != nil {
		return nil, err
	}
	asked := map[string]bool{}
	for i, group := range groups {
		if slices.ContainsFunc(changes[i], func(d Difference) bool { return !before.repeatedBy(d) }) {
			for _, id := range group {
				asked[id] = true
			}
		}
	}
	return asked, nil
}

// termsOfEnded names the waiting writes of the terms that an answer which ended a
// rule leaves without a reason. `kapi apply` records a word that a person decides
// as a rule and as a term, and only a keep names the rule as the cause of its
// terms. Left in review, the term would put the word in force with the approval of
// the rest. settled are the operations that the answer ended.
//
// Such a write says what an ended rule said, and beside it only what rules say
// that wait still: words with one replacement share a concept, and a write puts
// all of it. The approval of those rules writes their terms (carryRelease). The
// rules and the write have one sender. A write that says anything else stays for
// a reviewer.
func termsOfEnded(ctx context.Context, tx platstore.ContextTx, project Project, entries []Entry, stands outcomes, settled []string) ([]string, error) {
	type rules struct{ ended, waiting []contextop.Record }
	waiting, acts := WaitingIn(entries), linksIn(entries, nil)
	bySender := map[string]*rules{}
	for _, e := range entries {
		sender := waiting[e.Op.ID]
		if sender == "" || !strings.HasPrefix(e.Op.Kind, contextop.OpKindPrefix) || stands.records[e.Op.ID].Kind == contextop.KindDrop {
			continue // It does not wait, no member sent it, or it ends a rule itself.
		}
		on := acts.bearer(e.Op.ID)
		of := cmp.Or(bySender[sender], &rules{})
		bySender[sender] = of
		for _, id := range slices.Compact([]string{e.Op.ID, on}) {
			r := stands.records[id]
			if _, rule := r.Subject.Rule(); !rule {
				continue
			}
			if slices.Contains(settled, e.Op.ID) && !stands.kept[on] {
				of.ended = append(of.ended, r)
			} else if !slices.Contains(settled, e.Op.ID) {
				of.waiting = append(of.waiting, r)
			}
		}
	}
	maps.DeleteFunc(bySender, func(_ string, of *rules) bool { return len(of.ended) == 0 })
	if len(bySender) == 0 {
		return nil, nil
	}
	logs, err := workspaceLogs(ctx, tx, project)
	if err != nil {
		return nil, err
	}
	c, err := newCarrier(ctx, tx, logs, nil)
	if err != nil {
		return nil, err
	}
	type said struct{ ended, waiting statedTerms }
	say := func(rules []contextop.Record) (statedTerms, error) {
		out := statedTerms{}
		for _, r := range rules {
			if err := out.add(r.ID, ledgerRule{Subject: r.Subject, Scope: r.Scope, Profile: r.Basis.Profile}, project.ID, c.language); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	says := map[string]said{}
	for sender, of := range bySender {
		ended, err := say(of.ended)
		if err != nil {
			return nil, err
		}
		waits, err := say(of.waiting)
		if err != nil {
			return nil, err
		}
		says[sender] = said{ended, waits}
	}
	var writes [][]string
	var by []said
	reader := GatedReader(tx, project.ID, entries)
	for _, e := range entries {
		sender, waits := waiting[e.Op.ID]
		of, ended := says[sender]
		if !waits || !ended || e.Op.Kind != projector.KindTerms || slices.Contains(settled, e.Op.ID) {
			continue
		}
		change, err := projector.TermsChangeOf(ctx, reader, e.Op)
		if failed := ctx.Err(); failed != nil {
			return nil, failed
		}
		// Nobody can compare a write that cannot be read, so it stays.
		if err == nil && of.ended.mentioned(change) {
			writes, by = append(writes, []string{e.Op.ID}), append(by, of)
		}
	}
	if len(writes) == 0 {
		return nil, nil
	}
	changes, _, err := changesEach(ctx, tx, project, writes)
	if err != nil {
		return nil, err
	}
	var out []string
	for i, diffs := range changes {
		unfounded, more := false, false
		for _, d := range diffs {
			waits, err := by[i].waiting.bring(d)
			if err != nil {
				return nil, err
			}
			ended, err := by[i].ended.bring(d)
			if err != nil {
				return nil, err
			}
			unfounded = unfounded || ended && !waits
			more = more || !ended && !waits
		}
		if unfounded && !more {
			out = append(out, writes[i]...)
		}
	}
	return out, nil
}

// outcomes is what became of the suggestions of a project's log.
type outcomes struct {
	// kept are the ones in force: the rules that the ledger holds as established,
	// and the store writes whose latest answer in force keeps them.
	kept map[string]bool
	// records are the ledger's, by id.
	records map[string]contextop.Record
}

// standsIn reads what became of the suggestions of a project's log.
func standsIn(ctx context.Context, entries []Entry) (outcomes, error) {
	var verdicts []workspace.Op
	log := make([]Entry, 0, len(entries))
	for _, e := range entries {
		// A verdict counts only as the server wrote it.
		if e.Op.Kind == workspace.OpGateVerdict {
			if !SystemWrite(e) {
				continue
			}
			verdicts = append(verdicts, e.Op)
		}
		log = append(log, e)
	}
	records, err := contextop.NewLedger(readOnly{GatedReader(nil, "", log)}, nil).Records(ctx, contextop.Filter{})
	if err != nil {
		return outcomes{}, err
	}
	out := outcomes{kept: map[string]bool{}, records: make(map[string]contextop.Record, len(records))}
	for _, r := range records {
		out.records[r.ID] = r
		if r.Status == optypes.StatusEstablished {
			out.kept[r.ID] = true
		}
	}
	demoted := workspace.Demoted(verdicts)
	latest := map[string]string{}
	for _, e := range log {
		if !storeAnswer(e.Op) || demoted[e.Op.ID] {
			continue
		}
		origin, err := projector.OriginOf(e.Op)
		if err != nil || e.Op.ID < latest[origin.Cause] {
			continue
		}
		latest[origin.Cause] = e.Op.ID
		out.kept[origin.Cause] = origin.By == projector.OriginKeep
	}
	return out, nil
}

// AdmitPush is Admit for what a checkout pushed. An answer of the push that
// takes effect also takes out of review what it settles (Settle), as an answer in
// the web app does. answered lists the waiting operations that such answers are
// about, whether or not they go on waiting. A change-set that releases one of them
// has to be brought up to date, since its merge would be refused as out of date.
//
// Admission has judged by then that p may settle them, or the answer would stand
// as a suggestion. The answer stands when p may not withdraw all of them, so
// they go on waiting.
func AdmitPush(ctx context.Context, tx platstore.ContextTx, p principal.Principal, project Project, batch Batch) (judged contextop.Judged, answered []string, err error) {
	if judged, err = Admit(ctx, tx, p, project, batch); err != nil {
		return judged, nil, err
	}
	var answers []workspace.Op
	inForce := func(op workspace.Op) {
		if ledgerAnswer(op) || storeAnswer(op) {
			answers = append(answers, op)
		}
	}
	for _, j := range judged.Ops {
		if j.Outcome == contextop.Admitted {
			inForce(j.Op)
		}
	}
	for _, id := range judged.Reinstated {
		if i := slices.IndexFunc(batch.Ops, func(op workspace.Op) bool { return op.ID == id }); i >= 0 {
			inForce(batch.Ops[i])
		}
	}
	if len(answers) == 0 {
		return judged, nil, nil
	}
	entries, err := ReadProjectLog(ctx, tx, project.ID, project.Key)
	if err != nil {
		return judged, nil, err
	}
	if answered, err = SettledBy(ctx, entries, answers); err != nil || len(answered) == 0 {
		return judged, nil, err
	}
	switch err := Settle(ctx, tx, p, project, answered); {
	case errors.Is(err, ErrMayNotWithdraw):
		slog.WarnContext(ctx, "admission: what a pushed answer settles goes on waiting for review", "project", project.ID, "ops", answered, "error", err)
		return judged, nil, nil
	case err != nil:
		return judged, nil, err
	}
	return judged, answered, nil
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

// SettledBy lists the operations of the log entries that wait for review and
// that the answers ops settle once they take effect: what a held answer leaves
// to a reviewer, and what one in force has decided. A reset is read on its own,
// since what it sets aside can hold another answer.
func SettledBy(ctx context.Context, entries []Entry, ops []workspace.Op) ([]string, error) {
	waiting := WaitingIn(entries)
	if len(waiting) == 0 {
		return nil, nil
	}
	settles := waitingOn(entries, waiting, linksIn(entries, nil))
	left := map[string]bool{}
	var answers []string
	var worlds [][]string
	for _, op := range ops {
		switch {
		case op.Kind == workspace.OpContextReset:
			worlds = append(worlds, []string{op.ID})
		case ledgerAnswer(op):
			answers = append(answers, op.ID)
		default:
			ids, _ := settles(op.ID)
			for _, id := range ids {
				left[id] = true
			}
		}
	}
	if len(answers) > 0 {
		worlds = append(worlds, answers)
	}
	if len(worlds) > 0 {
		t, err := newTrial(ctx, entries, ops, waiting, nil, slices.Concat(worlds...))
		if err != nil {
			return nil, err
		}
		for _, w := range worlds {
			ended, _ := t.ends(w)
			for _, id := range ended {
				left[id] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(left)), nil
}

// ledgerAnswer reports a context operation that acts on another one or resets
// the context: the ones that can answer a suggestion in the ledger.
func ledgerAnswer(op workspace.Op) bool {
	if !strings.HasPrefix(op.Kind, contextop.OpKindPrefix) {
		return false
	}
	_, target := contextop.ScopeOf(op)
	return target != "" || op.Kind == workspace.OpContextReset
}

// storeAnswer reports a write that keeps or drops a suggestion in a store the
// gate governs.
func storeAnswer(op workspace.Op) bool {
	if !gated(op.Kind) {
		return false
	}
	_, ok := resolves(op)
	return ok
}

// trial tells what answers would do to the suggestions that waiting changes
// are about, by the ledger's own fold of the log with the answers in force
// and without them (contextop.Rehearsal). No kind of operation is judged by
// its name: the fold decides what a decision, a chain of them or a reset
// means.
type trial struct {
	reh *contextop.Rehearsal
	// asks are the operations the fold is asked about for each waiting one:
	// the operation itself, and for a store write the suggestion that caused
	// it as well.
	asks map[string][]string
	ids  []string
	// stands says, for the operations of the batch that are no answer on
	// trial, whether they take effect.
	stands map[string]bool
	// answers are the operations on trial, and before the replies while none
	// of them takes effect.
	answers []string
	before  map[string]contextop.Reply
}

// newTrial reads the log entries with the batch ops added. waiting names the
// waiting operations to protect, stands is trial.stands, and answers are the
// operations of the batch to try.
func newTrial(ctx context.Context, entries []Entry, ops []workspace.Op, waiting map[string]string, stands map[string]bool, answers []string) (*trial, error) {
	t := &trial{asks: map[string][]string{}, stands: stands, answers: answers}
	// A verdict counts only as the server wrote it.
	log := slices.DeleteFunc(slices.Clone(entries), func(e Entry) bool { return e.Op.Kind == workspace.OpGateVerdict && !SystemWrite(e) })
	for _, e := range log {
		if _, ok := waiting[e.Op.ID]; !ok {
			continue
		}
		ask := []string{e.Op.ID}
		if origin, err := projector.OriginOf(e.Op); err == nil && origin.Cause != "" {
			ask = append(ask, origin.Cause)
		}
		t.asks[e.Op.ID] = ask
		t.ids = append(t.ids, ask...)
	}
	var err error
	if t.reh, err = contextop.NewLedger(readOnly{GatedReader(nil, "", log)}, nil).Rehearse(ctx, ops); err != nil {
		return nil, err
	}
	t.before = t.replies(nil)
	return t, nil
}

// replies folds the log with inForce of the answers in force.
func (t *trial) replies(inForce []string) map[string]contextop.Reply {
	choice := make(map[string]bool, len(t.stands)+len(t.answers))
	maps.Copy(choice, t.stands)
	for _, id := range t.answers {
		choice[id] = false
	}
	for _, id := range inForce {
		choice[id] = true
	}
	return t.reh.Replies(choice, t.ids)
}

// ends lists the waiting operations whose suggestion is decided, closed or
// out of reach with inForce of the answers in force, and the operations that
// decided one.
func (t *trial) ends(inForce []string) (waiting []string, by map[string]bool) {
	after := t.replies(inForce)
	by = map[string]bool{}
	for id, asks := range t.asks {
		ended := false
		for _, ask := range asks {
			was, is := t.before[ask], after[ask]
			ended = ended || was.Reached && !is.Reached || was.Open && !is.Open
			for _, op := range is.By {
				if !slices.Contains(was.By, op) {
					ended, by[op] = true, true
				}
			}
		}
		if ended {
			waiting = append(waiting, id)
		}
	}
	return waiting, by
}

// held names the answers that must stand as suggestions so that the others,
// in force together, end nothing that waits.
//
// The fold names the operations that decided a suggestion, so those are held
// at once. What is left ends one without deciding it, as a reset does. Those
// answers are added in the order of the batch, in halves, and one is held
// when it ends something beside the ones that took effect before it. A held
// answer stays in the log as a suggestion, since a later one can act on a
// suggestion through it.
func (t *trial) held() map[string]bool {
	held := map[string]bool{}
	rest := t.answers
	for {
		ended, by := t.ends(rest)
		if len(ended) == 0 {
			return held
		}
		undecided := slices.DeleteFunc(slices.Clone(rest), func(id string) bool { return by[id] })
		if len(undecided) == len(rest) {
			break
		}
		for _, id := range rest {
			if by[id] {
				held[id] = true
			}
		}
		rest = undecided
	}
	var inForce []string
	var add func(ids []string)
	add = func(ids []string) {
		with := slices.Concat(inForce, ids)
		ended, _ := t.ends(with)
		switch {
		case len(ended) == 0:
			inForce = with
		case len(ids) == 1:
			held[ids[0]] = true
		default:
			add(ids[:len(ids)/2])
			add(ids[len(ids)/2:])
		}
	}
	add(rest)
	return held
}

// leaveToReview keeps as a suggestion each operation of the append that
// would settle, in force, what somebody else has waiting for review, when p
// may not end that change (mayEnd). The change would otherwise have
// nothing left to do, and its approval would be refused as out of date.
//
// What an operation settles is read from its outcome: the ledger folds the
// log with the append in force and without it (trial). A write to a store
// settles the suggestion it names, as the gate resolves it.
func (l *logTx) leaveToReview(ctx context.Context, p principal.Principal, j contextop.Judged, adm contextop.Admission) (contextop.Judged, contextop.Admission, error) {
	if p.Kind == principal.System {
		return j, adm, nil
	}
	stands := map[string]bool{}
	var answers, writes []string
	for _, op := range l.batch.Ops {
		outcome, judged := j.Outcome(op.ID)
		inForce := slices.Contains(j.Reinstated, op.ID) || judged && outcome == contextop.Admitted
		switch {
		case inForce && ledgerAnswer(op):
			answers = append(answers, op.ID)
		case inForce && storeAnswer(op):
			writes = append(writes, op.ID)
		case inForce || judged:
			stands[op.ID] = inForce
		}
	}
	if len(answers)+len(writes) == 0 {
		return j, adm, nil
	}
	entries, err := ReadProjectLog(ctx, l.tx, l.project.ID, l.project.Key)
	if err != nil {
		return j, adm, err
	}
	theirs := WaitingIn(entries)
	if len(theirs) == 0 {
		return j, adm, nil
	}
	ends, err := mayEnd(ctx, l.logs, entries, p, l.project, theirs)
	if err != nil {
		return j, adm, err
	}
	maps.DeleteFunc(theirs, func(id, _ string) bool { return ends[id] })
	if len(theirs) == 0 {
		return j, adm, nil
	}
	held := map[string]bool{}
	if len(answers) > 0 {
		t, err := newTrial(ctx, entries, l.batch.Ops, theirs, stands, answers)
		if err != nil {
			return j, adm, err
		}
		held = t.held()
	}
	settles := waitingOn(entries, theirs, linksIn(entries, l.batch.Ops))
	for _, id := range writes {
		if ids, _ := settles(id); len(ids) > 0 {
			held[id] = true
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
