package admission

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A log can hold an answer about a term rule that changed no term: an answer
// the server recorded before it wrote the terms with each (carrier). Such a rule
// stands and does nothing. CarryOutPast puts it in force, or has it wait for
// somebody to decide.

// PastRules is what CarryOutPast did in a project.
type PastRules struct {
	// InForce counts the rules it put in the terms, TakenOut those it took out
	// of them, and Waiting those that wait for another member's answer now.
	InForce, TakenOut, Waiting int
}

// Rights are what the member who sent a stored write may do today, in the
// project and in each other one of its workspace, within the API token they used.
// A member who holds nothing there, or who has left, is a principal without
// permissions, and so is one whose token is gone. An error is a read that
// failed.
type Rights func(ctx context.Context, by platstore.Pusher) (principal.Principal, error)

// CarryOutPast changes a project's terms as the answers about its rules say,
// where no write has done so, on tx. Each change is the member's who gave the
// answer, and asks for what the answer would ask for today. Where no member who
// gave one may make the change any more, the terms cannot hold the rule, or they
// say the opposite of a rule that is too short to tell which is meant, the
// answers take no effect from then on (workspace.GateLapse), so the rule is a
// suggestion again.
//
// It leaves a rule alone whose words somebody has written since the answer, as a
// checkout does that keeps a rule itself: the terms say what that person decided.
// So it can run again, and does nothing then.
func CarryOutPast(ctx context.Context, tx platstore.ContextTx, project Project, rights Rights) (PastRules, error) {
	if err := errors.Join(tx.LockWorkspace(ctx, project.ID), tx.LockContext(ctx, project.ID)); err != nil {
		return PastRules{}, err
	}
	logs := &sharedReading{tx: tx}
	reading, err := logs.read(ctx, project)
	if err != nil {
		return PastRules{}, err
	}
	c, err := newCarrier(ctx, tx, reading.from(project), nil)
	if err != nil {
		return PastRules{}, err
	}
	log := c.logs[0]
	ledger, err := log.ledger()
	if err != nil {
		return PastRules{}, err
	}
	records, err := ledger.Records(ctx, contextop.Filter{Subjects: true})
	if err != nil {
		return PastRules{}, err
	}
	entries, _, _ := reading.Log(project.ID)
	past, err := readPast(ctx, log, entries, c.language)
	if err != nil {
		return PastRules{}, err
	}
	own, concepts, err := c.terms(ctx, log)
	if err != nil {
		return PastRules{}, err
	}
	r := &pastRun{
		past: past, rights: rights, known: map[platstore.Pusher]principal.Principal{}, lapsed: map[string]workspace.Lapse{},
		hold: holder{logs: logs, reading: reading, project: project, byID: map[string]workspace.Op{}},
		w:    c.over(own, concepts, nil),
	}
	for _, e := range log.Entries {
		r.hold.byID[e.Op.ID] = e.Op
	}
	// Words that leave make room for those that come.
	for _, rec := range records {
		if _, ok := rec.Rule(); ok && rec.Status == optypes.StatusDropped && past.takesOut(rec) {
			if err := r.carry(ctx, rec, past.drops[rec.ID], func(w *ruleWrites) error { return w.takeOut(ctx, rec) }, &r.did.TakenOut); err != nil {
				return PastRules{}, err
			}
		}
	}
	for _, rec := range records {
		if _, ok := rec.Rule(); ok && rec.Status == optypes.StatusEstablished && past.putsIn(rec, r.w.at) {
			if err := r.carry(ctx, rec, past.keeps[rec.ID], func(w *ruleWrites) error { return w.putIn(ctx, rec, false) }, &r.did.InForce); err != nil {
				return PastRules{}, err
			}
		}
	}
	return r.did, r.record(ctx, tx, project)
}

// pastAnswer is an answer about a rule as the log holds it.
type pastAnswer struct {
	op string
	// at is when it took effect, and by who put it in force: the member who
	// approved it after it waited for a review, or else the one who sent it.
	at int64
	by platstore.Pusher
}

// pastLog is what a project's log shows of the answers about its rules and of
// the writes of its terms.
type pastLog struct {
	// keeps and drops are the answers about each rule, the newest first.
	keeps, drops map[string][]pastAnswer
	// language is the one the project is written in.
	language model.LocaleID
	// written is the last write that changed what the terms say about a word.
	written map[pastWord]pastWrite
	// unread is when a write was accepted that cannot be read. It may have
	// changed any word.
	unread int64
}

// pastWord is a word in a language, in lower case.
type pastWord struct {
	text     string
	language model.LocaleID
}

// pastWrite is when a write of the terms was accepted, its operation, and the
// cause it names.
type pastWrite struct {
	at    int64
	op    string
	cause string
}

// reinstated finds, by operation, the last verdict of a log that put it in force
// after it stood as a suggestion, for each verdict that names the member whose
// approval or push did so.
func reinstated(entries []Entry) map[string]Entry {
	out := map[string]Entry{}
	for _, e := range entries {
		if !SystemWrite(e) || reinstatedBy(e.Op) == "" {
			continue
		}
		for _, id := range workspace.VerdictReinstates(e.Op) {
			if last, ok := out[id]; !ok || last.Op.ID < e.Op.ID {
				out[id] = e
			}
		}
	}
	return out
}

func reinstatedBy(verdict workspace.Op) string {
	return cmp.Or(workspace.VerdictApprovedBy(verdict), workspace.VerdictReinstatedBy(verdict))
}

// readPast reads what the project's log l shows. stored is the same log as the
// store holds it: the verdicts of the gate, which name who approved an answer,
// are in it alone.
func readPast(ctx context.Context, l ProjectLog, stored []Entry, language model.LocaleID) (*pastLog, error) {
	out := &pastLog{keeps: map[string][]pastAnswer{}, drops: map[string][]pastAnswer{}, language: language, written: map[pastWord]pastWrite{}}
	verdicts := reinstated(stored)
	entries := slices.Clone(l.Entries)
	slices.SortStableFunc(entries, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(a.AcceptedAt, b.AcceptedAt), cmp.Compare(a.Accepted, b.Accepted))
	})
	reader := GatedReader(l.Blobs, l.Project.ID, l.Entries)
	says := map[string]termtypes.Concept{}
	for _, e := range entries {
		if decidesRules(e.Op) {
			answer := pastAnswer{op: e.Op.ID, at: e.AcceptedAt, by: e.PushedBy}
			if verdict, ok := verdicts[e.Op.ID]; ok {
				// A verdict names the member and no API token, so an approval
				// given with a narrower token counts with all their rights.
				answer.by = platstore.Member(reinstatedBy(verdict.Op))
			}
			about, id := out.keeps, answered(e.Op)
			if e.Op.Kind == contextop.OpKindPrefix+string(contextop.KindDrop) {
				about = out.drops
			}
			about[id] = append([]pastAnswer{answer}, about[id]...)
			continue
		}
		if e.Op.Kind != projector.KindTerms {
			continue
		}
		change, err := projector.TermsChangeOf(ctx, reader, e.Op)
		if failed := ctx.Err(); failed != nil {
			return nil, failed
		}
		origin, errOrigin := projector.OriginOf(e.Op)
		if err != nil || errOrigin != nil {
			out.unread = e.AcceptedAt
			continue
		}
		wrote := func(was, is termtypes.Concept) {
			for _, word := range wordsChanged(was, is) {
				out.written[word] = pastWrite{at: e.AcceptedAt, op: e.Op.ID, cause: origin.Cause}
			}
		}
		for _, id := range change.DeleteConcepts {
			wrote(says[id], termtypes.Concept{})
			delete(says, id)
		}
		for _, c := range change.PutConcepts {
			wrote(says[c.ID], c)
			says[c.ID] = c
		}
	}
	return out, nil
}

// wordsChanged are the words that two versions of a concept say something
// different about: those of each term that differs, or all of them where the
// concept holds at another point or time.
func wordsChanged(was, is termtypes.Concept) []pastWord {
	everything := !sameJSON(was.Properties, is.Properties)
	terms := func(c termtypes.Concept) map[pastWord]termtypes.Term {
		out := map[pastWord]termtypes.Term{}
		for _, t := range c.Terms {
			out[pastWord{strings.ToLower(t.Text), model.NormalizeLocale(t.Locale)}] = t
		}
		return out
	}
	before, after := terms(was), terms(is)
	var out []pastWord
	changed := func(of, other map[pastWord]termtypes.Term) {
		for key, t := range of {
			if same, ok := other[key]; ok && !everything && sameJSON(same, t) {
				continue
			}
			for _, word := range append([]string{t.Text}, t.Forms...) {
				out = append(out, pastWord{strings.ToLower(word), model.NormalizeLocale(t.Locale)})
			}
		}
	}
	changed(before, after)
	changed(after, before)
	return out
}

// wordsOf are the words of a rule that a check looks for, or the word to write
// for one that avoids none. A rule that names no language is about words of the
// project's, or of the one kapi 1.4 kept every rule in.
func (l *pastLog) wordsOf(rec contextop.Record) []pastWord {
	rule, _ := rec.Rule()
	words := rule.AllForms()
	if len(words) == 0 {
		words = []string{rule.Replacement}
	}
	var out []pastWord
	for _, word := range words {
		out = append(out, l.inLanguages(rec, word)...)
	}
	return out
}

// inLanguages is a word of a rule in each language it is looked for in.
func (l *pastLog) inLanguages(rec contextop.Record, word string) []pastWord {
	languages := []model.LocaleID{l.language, "en"}
	if named := rec.Subject.Language(); named != "" {
		languages = []model.LocaleID{named}
	}
	out := make([]pastWord, 0, len(languages))
	for _, language := range languages {
		out = append(out, pastWord{strings.ToLower(word), model.NormalizeLocale(language)})
	}
	return out
}

// putsIn reports a rule in force whose answer no write has carried out.
func (l *pastLog) putsIn(rec contextop.Record, now time.Time) bool {
	keeps := l.keeps[rec.ID]
	if len(keeps) == 0 || l.unread >= keeps[0].at || rec.Scope.Level == contextop.LevelWorkspace {
		// A rule of the workspace comes from a checkout, with its own write.
		return false
	}
	if rec.Scope.ValidTo != nil && !rec.Scope.ValidTo.After(now) {
		return false
	}
	return !slices.ContainsFunc(l.wordsOf(rec), func(word pastWord) bool { return l.written[word].at >= keeps[0].at })
}

// takesOut reports a rule that somebody set aside, and whose words are in the
// terms because of the rule alone: the last write of each carried the rule out.
func (l *pastLog) takesOut(rec contextop.Record) bool {
	drops := l.drops[rec.ID]
	if len(drops) == 0 || l.unread >= drops[0].at || rec.Scope.Level == contextop.LevelWorkspace {
		return false
	}
	return !slices.ContainsFunc(l.wordsOf(rec), func(word pastWord) bool {
		last, written := l.written[word]
		return written && (last.cause != rec.ID || last.at >= drops[0].at)
	})
}

// unclear reports a rule that is one word and no other, where the terms say to
// write that word: such a record of kapi 1.4 was a word to write, and says
// "avoid" today.
func (l *pastLog) unclear(rec contextop.Record, concepts []termtypes.Concept) bool {
	rule, _ := rec.Rule()
	if rule.Replacement != "" || len(rule.AllForms()) != 1 {
		return false
	}
	return slices.ContainsFunc(l.wordsOf(rec), func(word pastWord) bool {
		i := terms.IndexOfTerm(concepts, word.text, word.language)
		if i < 0 {
			return false
		}
		t := concepts[i].Terms[terms.TermIndex(&concepts[i], word.text, word.language)]
		return !t.Status.Discouraged() && !t.CompetitorTerm && t.Status != model.TermProposed
	})
}

// pastRun is one run of CarryOutPast.
type pastRun struct {
	past   *pastLog
	rights Rights
	known  map[platstore.Pusher]principal.Principal
	hold   holder
	// w is the terms as the steps leave them.
	w     *ruleWrites
	steps []pastStep
	// lapsed are the answers that take no effect any more, with why.
	lapsed map[string]workspace.Lapse
	did    PastRules
}

// pastStep is what one member's answers write, in order.
type pastStep struct {
	by  principal.Principal
	ops []workspace.Op
}

// carry makes what write does with a rule the change of the first of answers
// whose member may make it, and counts it in did. Where none may, all of them
// lapse.
func (r *pastRun) carry(ctx context.Context, rec contextop.Record, answers []pastAnswer, write func(*ruleWrites) error, did *int) error {
	next := *r.w
	next.ops = nil
	err := write(&next)
	if _, unwritable := errors.AsType[*contextop.AdmitError](err); err != nil && !unwritable {
		return err
	}
	if err == nil && len(next.ops) == 0 {
		return nil // The terms say so already.
	}
	why := workspace.LapseRights
	switch {
	case err != nil:
		why = workspace.LapseDates
	case rec.Status == optypes.StatusEstablished && r.past.unclear(rec, r.w.concepts):
		why = workspace.LapseTerms
	}
	for _, a := range answers {
		if why != workspace.LapseRights {
			break
		}
		p, ok := r.known[a.by]
		if !ok {
			var failed error
			if p, failed = r.rights(ctx, a.by); failed != nil {
				return failed
			}
			r.known[a.by] = p
		}
		r.hold.p = p
		if holds, _, failed := r.hold.may(ctx, next.ops); failed != nil {
			return failed
		} else if !holds || !p.At(r.hold.project.ID).Has(ReviewPermission) {
			continue
		}
		if n := len(r.steps); n > 0 && r.steps[n-1].by.Pusher() == p.Pusher() {
			r.steps[n-1].ops = append(r.steps[n-1].ops, next.ops...)
		} else {
			r.steps = append(r.steps, pastStep{by: p, ops: next.ops})
		}
		r.w = &next
		*did++
		return nil
	}
	for _, a := range answers {
		lapse := workspace.Lapse{By: a.by.UserID, Why: why}
		if why == workspace.LapseRights && a.by.TokenID != "" {
			lapse.Why = workspace.LapseToken
		}
		r.lapsed[a.op] = lapse
	}
	r.did.Waiting++
	return nil
}

// record appends what the run came to.
func (r *pastRun) record(ctx context.Context, tx platstore.ContextTx, project Project) error {
	for _, s := range r.steps {
		j, err := Admit(ctx, tx, s.by, project, Batch{Ops: s.ops, Answer: true, carried: opIDs(s.ops)})
		if err != nil {
			return err
		}
		if len(j.IDs(contextop.Suggested)) > 0 {
			return ErrMayNotApprove
		}
	}
	if len(r.lapsed) == 0 {
		return nil
	}
	entries, err := ReadProjectLog(ctx, tx, project.ID, project.Key)
	if err != nil {
		return err
	}
	latest := ""
	for _, e := range entries {
		latest = max(latest, e.Op.ID)
	}
	now := time.Now().UTC()
	op, err := workspace.GateLapse(project.Key, now, r.lapsed)
	if err != nil {
		return err
	}
	verdict, err := verdictObject(op, now, latest)
	if err != nil {
		return err
	}
	return tx.PutContextObjects(ctx, project.ID, platstore.ServerPusher(), []platstore.ContextObject{verdict})
}

// LapsedIn are the rules of a log whose answers took effect once and do so no
// more, with why (CarryOutPast), by the rule's id. An answer that somebody has
// put in force again is not among them; one that somebody gave since does not
// matter here, and shows in the rule's own standing.
func LapsedIn(entries []Entry) map[string]workspace.Lapse {
	var verdicts []workspace.Op
	why := map[string]workspace.Lapse{}
	for _, e := range entries {
		if e.Op.Kind == workspace.OpGateVerdict && SystemWrite(e) {
			verdicts = append(verdicts, e.Op)
			maps.Copy(why, workspace.VerdictLapsed(e.Op))
		}
	}
	if len(why) == 0 {
		return nil
	}
	demoted := workspace.Demoted(verdicts)
	out := map[string]workspace.Lapse{}
	for _, e := range entries {
		if lapse, ok := why[e.Op.ID]; ok && demoted[e.Op.ID] {
			out[answered(e.Op)] = lapse
		}
	}
	return out
}

// answered is the id of the rule that an operation decides: the one it answers,
// or the one it is.
func answered(op workspace.Op) string {
	var body struct {
		Target string `json:"target"`
	}
	if json.Unmarshal(op.Payload, &body) != nil {
		return op.ID
	}
	return cmp.Or(body.Target, op.ID)
}
