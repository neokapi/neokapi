package admission

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termsinput"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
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
	// language is the one the project is written in.
	language model.LocaleID
	// others are the terms of the logs after the first, once they were read.
	others []ProjectTerms
	// stood are the project's term rules, once they were read.
	stood map[string]contextop.Record
}

// newCarrier is the carrier of the project whose log is the first of logs.
func newCarrier(ctx context.Context, tx platstore.ContextTx, logs []ProjectLog) (*carrier, error) {
	listed, err := tx.WorkspaceProjects(ctx, logs[0].Project.ID)
	if err != nil {
		return nil, err
	}
	c := &carrier{logs: logs, language: "en"}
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
// that the terms hold as it stands needs none, so ops that bring their own
// writes, as a checkout's do, need none either.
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
	return w.terms(r, projector.WithRule(w.concepts, r, w.language, moved))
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
	return w.terms(r, projector.WithoutRule(w.concepts, r, w.language, "en"))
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
	c, err := newCarrier(ctx, l.tx, logs)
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

// reviewsWhereItLands reports whether p holds the review permission in every
// project where an answer changes the rules in force. A term that several
// projects hold is in the log of each, so an answer in one of them changes what
// holds in all. In the projects within, whose logs the answer is recorded in,
// reviewedAnswer asks for it.
func (l *logTx) reviewsWhereItLands(ctx context.Context, p principal.Principal, adm contextop.Admission, within []string) (bool, error) {
	ops := l.steering(adm)
	if holds, err := l.reviewsElsewhere(ctx, p, ops, within); err != nil || holds {
		return holds, err
	}
	d, err := l.changesRules(ctx, ops)
	return len(d) == 0, err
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
