package admission

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termsinput"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A term rule that somebody keeps is a record of the context ledger. Checks and
// drafts read the project's terms. A checkout writes the term when a person
// keeps a rule there, and pushes both. An answer the server records itself has
// no checkout behind it, so admission writes the term with it: it reads which
// rules stand before the answer and which stand after it, and adds what that
// changes in the terms to the same answer. Every checkout receives the write
// with its next pull.

// carrier works out the writes that carry out decisions about one project's
// term rules.
type carrier struct {
	// logs are the admitted logs of the workspace, the project's own first.
	logs []ProjectLog
	// sent is the project's log as the store holds it, for decisions that a push
	// brought. It is empty for decisions the server makes.
	sent []Entry
	// language is the one the project is written in.
	language model.LocaleID
	// others are the terms of the logs after the first, once they were read.
	others []ProjectTerms
	// stood are the project's term rules, once they were read.
	stood map[string]contextop.Record
}

// newCarrier is the carrier of the project whose log is the first of logs. sent
// is that log as the store holds it, for operations that wait in it.
func newCarrier(ctx context.Context, tx platstore.ContextTx, logs []ProjectLog, sent []Entry) (*carrier, error) {
	listed, err := tx.WorkspaceProjects(ctx, logs[0].Project.ID)
	if err != nil {
		return nil, err
	}
	c := &carrier{logs: logs, sent: sent, language: "en"}
	for _, p := range listed {
		if p.ID == logs[0].Project.ID {
			c.language = cmp.Or(p.Language, c.language)
		}
	}
	return c, nil
}

// terms are the terms l has, each as the workspace has it: a term that several
// projects hold is one record, and the version accepted last is the
// workspace's. own are l's own versions.
func (c *carrier) terms(ctx context.Context, l ProjectLog) (own *projector.TermsFold, concepts []termtypes.Concept, err error) {
	fold := func(l ProjectLog) (*projector.TermsFold, error) {
		return projector.FoldTerms(ctx, GatedReader(l.Blobs, l.Project.ID, l.Entries), l.Project.Key, time.Time{}, nil)
	}
	if own, err = fold(l); err != nil {
		return nil, nil, err
	}
	if c.others == nil {
		c.others = []ProjectTerms{}
		for _, other := range c.logs[1:] {
			theirs, err := fold(other)
			if err != nil {
				return nil, nil, err
			}
			c.others = append(c.others, TermsOf(other.Project.ID, theirs, other.Entries))
		}
	}
	stands := map[string]termtypes.Concept{}
	for _, w := range MergeTerms(append(slices.Clip(c.others), TermsOf(l.Project.ID, own, l.Entries))).Concepts {
		stands[w.Concept.ID] = w.Concept
	}
	for _, held := range own.Concepts {
		if now, ok := stands[held.ID]; ok {
			held = PlacedAs(now, held)
		}
		concepts = append(concepts, held)
	}
	return own, concepts, nil
}

// writes returns the operations that carry out what ops, accepted last in the
// project's log, change about its term rules: one for each rule that comes into
// force, leaves it or says something else, with the rule as its cause. A rule
// that the terms hold as it stands needs none.
//
// A checkout writes the terms of what a person decides in it, and a push brings
// both. So a decision that waits gets a write only where the words of its push
// say something else than the rule, or nothing. What somebody wrote about the
// words since stays, unless it says the opposite (sentWords.since).
//
// A rule that a correction contests stays in the terms until somebody decides
// between the two, as it stays a governed rule until then (InForce).
//
// A rule the terms cannot hold, such as one with a date outside the years they
// keep, is left out, and the error is then a *contextop.AdmitError beside the
// writes of the others.
func (c *carrier) writes(ctx context.Context, ops []workspace.Op) ([]workspace.Op, error) {
	if !slices.ContainsFunc(ops, decidesRules) {
		return nil, nil
	}
	l := c.logs[0]
	after := l.with(ops)
	if c.stood == nil {
		var err error
		if c.stood, err = termRules(ctx, l); err != nil {
			return nil, err
		}
	}
	was := c.stood
	is, err := termRules(ctx, after)
	if err != nil {
		return nil, err
	}
	own, concepts, err := c.terms(ctx, after)
	if err != nil {
		return nil, err
	}
	var unwritable error
	left := func(err error) error {
		if _, refused := errors.AsType[*contextop.AdmitError](err); refused {
			unwritable = cmp.Or(unwritable, err)
			return nil
		}
		return err
	}
	w := c.over(own, concepts, ops)
	w.sent = c.sentWith(ops)
	var out []contextop.Record
	for _, id := range slices.Sorted(maps.Keys(was)) {
		gone := was[id]
		if now, stands := is[id]; stands {
			if gone.Scope.Level == now.Scope.Level {
				var has bool
				if gone, has = projector.WordsLeft(gone, now); !has {
					continue
				}
			}
		}
		if err := left(w.takeOut(ctx, gone)); err != nil {
			return nil, err
		}
		out = append(out, gone)
	}
	for _, id := range slices.Sorted(maps.Keys(is)) {
		r := is[id]
		if r.Status != optypes.StatusEstablished {
			continue
		}
		prior, stood := was[id]
		moved := stood && !sameJSON(prior.Scope, r.Scope)
		if stood && !moved && prior.Status == optypes.StatusEstablished && sameJSON(prior.Subject, r.Subject) &&
			!slices.ContainsFunc(out, func(gone contextop.Record) bool { return projector.SharesWords(gone, r) }) {
			// It stood before, and no word of it went with another rule.
			continue
		}
		if err := left(w.putIn(ctx, r, moved)); err != nil {
			return nil, err
		}
	}
	return w.ops, unwritable
}

// sentWords is what the terms say about the words of rules that a push brought
// decisions about.
type sentWords struct {
	past *pastLog
	// by is the last decision about each rule, by the rule's id, and last the
	// last of all: a rule that a correction replaces is changed by the decision
	// about another.
	by   map[string]decided
	last decided
	// put are the words that the writes accepted with a decision say something
	// about, by that time. A write that repeats what the terms said counts.
	put map[int64]map[pastWord]bool
}

// decided is when a decision was accepted, and its operation.
type decided struct {
	at int64
	op string
}

// before reports that w was written after the decision, later in the same push
// or in another one.
func (d decided) before(w pastWrite) bool {
	return w.at > d.at || w.at == d.at && w.op > d.op
}

// sentWith reads the words around the waiting operations ops, once a rule asks
// for them. It is nil where no push brought them.
func (c *carrier) sentWith(ops []workspace.Op) func(context.Context) (*sentWords, error) {
	if len(c.sent) == 0 {
		return nil
	}
	var read *sentWords
	return func(ctx context.Context) (*sentWords, error) {
		if read != nil {
			return read, nil
		}
		s := &sentWords{by: map[string]decided{}, put: map[int64]map[pastWord]bool{}}
		l, among := c.logs[0], opIDs(ops)
		l.Entries = slices.Clone(l.Entries)
		for _, e := range c.sent {
			if !among[e.Op.ID] {
				continue
			}
			l.Entries = append(l.Entries, e)
			if !decidesRules(e.Op) {
				continue
			}
			this := decided{e.AcceptedAt, e.Op.ID}
			later := func(a, b decided) decided {
				if cmp.Or(cmp.Compare(a.at, b.at), cmp.Compare(a.op, b.op)) < 0 {
					return b
				}
				return a
			}
			id := answered(e.Op)
			s.by[id], s.last = later(s.by[id], this), later(s.last, this)
			s.put[e.AcceptedAt] = map[pastWord]bool{}
		}
		var err error
		if s.past, err = readPast(ctx, l, nil, c.language); err != nil {
			return nil, err
		}
		reader := GatedReader(l.Blobs, l.Project.ID, l.Entries)
		for _, e := range l.Entries {
			put, with := s.put[e.AcceptedAt]
			if !with || e.Op.Kind != projector.KindTerms {
				continue
			}
			change, err := projector.TermsChangeOf(ctx, reader, e.Op)
			if failed := ctx.Err(); failed != nil {
				return nil, failed
			}
			if err != nil {
				continue // Nobody can read what it says, so it says nothing here.
			}
			for _, cp := range change.PutConcepts {
				for _, word := range wordsChanged(termtypes.Concept{}, cp) {
					put[word] = true
				}
			}
		}
		read = s
		return s, nil
	}
}

func (s *sentWords) decision(r contextop.Record) decided {
	if d, ok := s.by[r.ID]; ok {
		return d
	}
	return s.last
}

// since reports that somebody wrote each word of the rule r after the decision
// about it, and that the terms still do what r says: a word to avoid is
// forbidden, a rival's name, or as r marks it, with what r says to write instead,
// and a word to write may be written. What that person wrote stays.
func (s *sentWords) since(r contextop.Record, concepts []termtypes.Concept) bool {
	rule, _ := r.Rule()
	avoids := len(rule.AllForms()) > 0
	forms := []string{rule.Replacement}
	if avoids {
		forms, _ = contextop.SplitForms(rule)
	}
	d := s.decision(r)
	return !slices.ContainsFunc(forms, func(form string) bool {
		return !slices.ContainsFunc(s.past.inLanguages(r, form), func(word pastWord) bool {
			c, t, ok := word.in(concepts)
			if !ok || !d.before(s.past.written[word]) {
				return false
			}
			if avoids {
				return (t.CompetitorTerm || t.Status == model.TermForbidden || t.Status == r.Subject.TermStatus()) &&
					(rule.Replacement == "" || strings.EqualFold(terms.Replacement(c, t), rule.Replacement))
			}
			return !t.CompetitorTerm && !t.Status.Discouraged()
		})
	})
}

// standing is r with the status that its push gave the word to write, where r
// states none: a word that was entered as approved does not become preferred.
func (s *sentWords) standing(r contextop.Record, concepts []termtypes.Concept) contextop.Record {
	rule, _ := r.Rule()
	if len(rule.AllForms()) > 0 || r.Subject.Entry != nil && r.Subject.Entry.Status != "" {
		return r
	}
	for _, word := range s.past.inLanguages(r, rule.Replacement) {
		if _, t, ok := word.in(concepts); ok && s.put[s.decision(r).at][word] {
			entry := optypes.TermEntry{}
			if r.Subject.Entry != nil {
				entry = *r.Subject.Entry
			}
			entry.Status = t.Status
			r.Subject.Entry = &entry
			return r
		}
	}
	return r
}

// in finds the word among the terms, with the concept it is in.
func (w pastWord) in(concepts []termtypes.Concept) (termtypes.Concept, termtypes.Term, bool) {
	i := terms.IndexOfTerm(concepts, w.text, w.language)
	if i < 0 {
		return termtypes.Concept{}, termtypes.Term{}, false
	}
	return concepts[i], concepts[i].Terms[terms.TermIndex(&concepts[i], w.text, w.language)], true
}

// over collects writes over the terms own and concepts, which follow ops in the
// project's log.
func (c *carrier) over(own *projector.TermsFold, concepts []termtypes.Concept, ops []workspace.Op) *ruleWrites {
	l := c.logs[0]
	w := &ruleWrites{key: l.Project.Key, language: c.language, held: own.Concepts, concepts: concepts, rules: own.Rules, at: time.Now().UTC()}
	for _, e := range l.Entries {
		w.latest = max(w.latest, e.Op.ID)
	}
	for _, op := range slices.Concat(l.Suggestions, ops) {
		w.latest = max(w.latest, op.ID)
	}
	return w
}

// decidesRules reports an operation that can change which rules stand: an
// answer to a suggestion, a widening, or a rule somebody wrote or read in.
func decidesRules(op workspace.Op) bool {
	rule, err := contextop.RuleOf(op.Kind)
	return err == nil && rule.Context() && rule.Governs()
}

// termRules are the term rules a project's log established, by id. A contested
// one is among them.
func termRules(ctx context.Context, l ProjectLog) (map[string]contextop.Record, error) {
	ledger, err := l.ledger()
	if err != nil {
		return nil, err
	}
	records, err := ledger.Records(ctx, contextop.Filter{Subjects: true})
	if err != nil {
		return nil, err
	}
	out := map[string]contextop.Record{}
	for _, r := range records {
		if _, ok := r.Rule(); ok && r.Established {
			out[r.ID] = r
		}
	}
	return out, nil
}

// sameJSON reports whether two values are written alike.
func sameJSON(a, b any) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && string(x) == string(y)
}

// ruleWrites collects the writes that carry rules out, each over what the ones
// before it left.
type ruleWrites struct {
	key      workspace.ProjectKey
	language model.LocaleID
	// held are the concepts as the project's log has them, and concepts as they
	// come to be.
	held, concepts []termtypes.Concept
	rules          map[string]workspace.Rule
	at             time.Time
	latest         string
	ops            []workspace.Op
	// sent reads what the pushes that brought the decisions wrote. It is nil for
	// decisions that no push brought.
	sent func(context.Context) (*sentWords, error)
}

// putIn writes a rule that stands now.
func (w *ruleWrites) putIn(ctx context.Context, r contextop.Record, moved bool) error {
	if r.Scope.Level == contextop.LevelWorkspace {
		op, writes, err := projector.WidenRule(ctx, w.key, w.at, w.origin(r), w.rules, r)
		if err != nil || !writes {
			return err
		}
		return w.add(op, nil)
	}
	change := projector.WithRule(w.concepts, r, w.language, moved)
	if w.sent != nil && !change.Empty() {
		sent, err := w.sent(ctx)
		if err != nil || sent.since(r, w.concepts) {
			return err
		}
		change = projector.WithRule(w.concepts, sent.standing(r, w.concepts), w.language, moved)
	}
	return w.terms(r, change)
}

// takeOut takes back a rule that stands no more. A rule that names no language
// is looked for in the project's, and in the one kapi 1.4 kept every rule in.
func (w *ruleWrites) takeOut(ctx context.Context, r contextop.Record) error {
	if r.Scope.Level == contextop.LevelWorkspace {
		op, writes, err := projector.NarrowRule(ctx, w.key, w.at, w.origin(r), w.rules, r)
		if err != nil || !writes {
			return err
		}
		return w.add(op, nil)
	}
	change := projector.WithoutRule(w.concepts, r, w.language, "en")
	if w.sent != nil && !change.Empty() {
		sent, err := w.sent(ctx)
		if err != nil || sent.since(r, w.concepts) {
			return err
		}
	}
	return w.terms(r, change)
}

func (*ruleWrites) origin(r contextop.Record) projector.Origin {
	return projector.Origin{By: Writer, Cause: r.ID}
}

// terms adds a change of the terms.
func (w *ruleWrites) terms(r contextop.Record, change projector.TermsChange) error {
	change, err := change.Over(byConceptID(w.held))
	if err != nil || change.Empty() {
		return err
	}
	if err := termsinput.Change(change); err != nil {
		return &contextop.AdmitError{Reason: contextop.RefusedUnreadable, Op: r.ID, Kind: projector.KindTerms,
			Err: fmt.Errorf("the rule cannot be written to the terms: %w", err)}
	}
	w.held, w.concepts = withChange(w.held, change), withChange(w.concepts, change)
	op, err := projector.TermsWrite(w.key, w.at, w.origin(r), change)
	return w.add(op, err)
}

func byConceptID(concepts []termtypes.Concept) map[string]termtypes.Concept {
	out := make(map[string]termtypes.Concept, len(concepts))
	for _, c := range concepts {
		out[c.ID] = c
	}
	return out
}

// withChange is concepts with a change made, in the order of their ids.
func withChange(concepts []termtypes.Concept, change projector.TermsChange) []termtypes.Concept {
	held := byConceptID(concepts)
	maps.Copy(held, byConceptID(change.PutConcepts))
	for _, id := range change.DeleteConcepts {
		delete(held, id)
	}
	out := make([]termtypes.Concept, 0, len(held))
	for _, id := range slices.Sorted(maps.Keys(held)) {
		out = append(out, held[id])
	}
	return out
}

func (w *ruleWrites) add(op workspace.Op, err error) error {
	if err != nil {
		return err
	}
	op.ID = workspace.NewOpID(w.at, w.latest)
	w.latest = op.ID
	w.ops = append(w.ops, op)
	return nil
}

// carriesOut judges the writes that carry out what an answer puts in force in
// its project's log, as the same principal: whoever answers needs the right to
// change the terms where the rule's words are, and to review a rule in every
// project that holds them. holds is false when they may not take effect.
//
// A push brings the writes of its checkout. The system may write no term of a
// rule, and a settling it records follows from evidence that a checkout reads
// too, which writes the term.
func (l *logTx) carriesOut(ctx context.Context, by principal.Principal, p contextop.AdmitPrincipal, in contextop.AdmitProject, adm contextop.Admission) (carried contextop.Admission, holds bool, err error) {
	if l.batch.Pushed || l.batch.brings || l.pusher.Server {
		return contextop.Admission{}, true, nil
	}
	effective := append(slices.Clone(adm.Admitted), adm.Reinstated...)
	ops := slices.DeleteFunc(slices.Clone(l.batch.Ops), func(op workspace.Op) bool { return !slices.Contains(effective, op.ID) })
	if !slices.ContainsFunc(ops, decidesRules) {
		return contextop.Admission{}, true, nil
	}
	logs, err := workspaceLogs(ctx, l.tx, l.project)
	if err != nil {
		return contextop.Admission{}, false, err
	}
	logs[0].Blobs = batchBlobs{l}
	c, err := newCarrier(ctx, l.tx, logs, nil)
	if err != nil {
		return contextop.Admission{}, false, err
	}
	writes, err := c.writes(ctx, ops)
	if err != nil || len(writes) == 0 {
		return contextop.Admission{}, err == nil, err
	}
	j, carried, err := contextop.Judge(ctx, l, p, in, writes)
	if err != nil || len(j.IDs(contextop.Suggested)) > 0 {
		return carried, false, err
	}
	holds, err = l.reviewsElsewhere(ctx, by, writes, []string{l.project.ID})
	return carried, holds, err
}

// waitsWhereItLands returns the answers of the batch (Batch.Answers) that change
// the rules in force in a project where p does not hold the review permission. A
// term that several projects hold is in the log of each, so an answer in one of
// them changes what holds in all. In the projects within, whose logs the answer
// is recorded in, reviewedAnswer asks for it.
func (l *logTx) waitsWhereItLands(ctx context.Context, p principal.Principal, adm contextop.Admission, within map[string][]string) ([]string, error) {
	var names, waits []string
	ops := map[string][]workspace.Op{}
	for _, op := range l.steering(adm) {
		name := l.batch.Answers[op.ID]
		if _, ok := ops[name]; !ok {
			names = append(names, name)
		}
		ops[name] = append(ops[name], op)
	}
	for _, name := range names {
		if holds, err := l.reviewsElsewhere(ctx, p, ops[name], within[name]); err != nil {
			return nil, err
		} else if holds {
			continue
		}
		d, err := l.changesRules(ctx, ops[name])
		if err != nil {
			return nil, err
		}
		if len(d) > 0 {
			waits = append(waits, name)
		}
	}
	return waits, nil
}

// reviewsElsewhere reports whether p holds the review permission in every
// project besides within that ops land in.
func (l *logTx) reviewsElsewhere(ctx context.Context, p principal.Principal, ops []workspace.Op, within []string) (bool, error) {
	for _, op := range ops {
		rule, err := contextop.RuleOf(op.Kind)
		if err != nil {
			return false, err
		}
		lands, err := l.landing(ctx, op, rule, nil)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(lands.Projects, func(id string) bool { return !slices.Contains(within, id) && !p.At(id).Has(ReviewPermission) }) {
			return false, nil
		}
	}
	return true, nil
}

// carry adds to an admission the writes that carry it out.
func (l *logTx) carry(adm *contextop.Admission, carried contextop.Admission) error {
	if len(carried.Ops) == 0 {
		return nil
	}
	l.batch.carried = opIDs(carried.Ops)
	l.batch.Ops = slices.Concat(l.batch.Ops, carried.Ops)
	if len(l.batch.Objects) > 0 {
		data, err := workspace.EncodeSegment(carried.Ops)
		if err != nil {
			return err
		}
		l.batch.Objects = append(slices.Clone(l.batch.Objects),
			platstore.ContextObject{Name: workspace.SegmentName(Writer, carried.Ops[0].ID), Data: data})
	}
	adm.Ops = slices.Concat(adm.Ops, carried.Ops)
	adm.Admitted = slices.Concat(adm.Admitted, carried.Admitted)
	adm.Latest = max(adm.Latest, carried.Latest)
	return nil
}

// carryRelease carries out what p's approval of the operations released put in
// force in a project's log, which c read before it. A checkout sends the writes
// of its terms with what it decided, and they are among the operations released,
// so this writes something only for a decision that came without them.
func carryRelease(ctx context.Context, tx platstore.ContextTx, p principal.Principal, c *carrier, released []workspace.Op) error {
	writes, err := c.writes(ctx, released)
	if err != nil || len(writes) == 0 {
		return err
	}
	project := c.logs[0].Project
	entries, err := ReadProjectLog(ctx, tx, project.ID, project.Key)
	if err != nil {
		return err
	}
	// The verdict that approved them is newer than what the carrier read.
	latest := ""
	for _, e := range entries {
		latest = max(latest, e.Op.ID)
	}
	for i := range writes {
		writes[i].ID = workspace.NewOpID(writes[i].At, latest)
		latest = writes[i].ID
	}
	j, err := Admit(ctx, tx, p, project, Batch{Ops: writes, Answer: true, carried: opIDs(writes)})
	if err == nil && len(j.IDs(contextop.Suggested)) > 0 {
		err = ErrMayNotApprove
	}
	return err
}

// opIDs are the ids of ops.
func opIDs(ops []workspace.Op) map[string]bool {
	out := make(map[string]bool, len(ops))
	for _, op := range ops {
		out[op.ID] = true
	}
	return out
}
