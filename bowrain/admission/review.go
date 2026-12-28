package admission

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A pushed operation that would change a governed term rule waits for review,
// whatever its author may do. What an operation changes is read from the folds
// every reader of the log runs, with the operation and without it. No list of
// operation kinds has to be complete: a put, a removal, a reset, a keep and an
// operation with an old id are judged by the same comparison.

const (
	// ReviewWhy says why a governed operation waits.
	ReviewWhy = "it changes a governed term rule, which takes effect once somebody reviews it"
	// DependsWhy says why an operation that builds on a waiting one waits.
	DependsWhy = "it builds on an operation that waits for review"
)

// workspaceLogs reads the admitted logs of projectID's workspace on tx, with
// project's own first.
func workspaceLogs(ctx context.Context, tx platstore.ContextTx, project Project) ([]ProjectLog, error) {
	listed, err := tx.WorkspaceProjects(ctx, project.ID)
	if err != nil {
		return nil, err
	}
	// An archived project is not among the listed ones, and its own log still
	// holds what it wrote.
	if !slices.ContainsFunc(listed, func(p platstore.ContextProject) bool { return p.ID == project.ID }) {
		listed = append(listed, platstore.ContextProject{ID: project.ID, Key: string(project.Key)})
	}
	var projects []Project
	for _, p := range listed {
		switch {
		case p.ID == project.ID:
			projects = append(projects, project)
		case p.Key != "":
			projects = append(projects, Project{ID: p.ID, Key: workspace.ProjectKey(p.Key)})
		}
	}
	read, err := readLogs(ctx, tx, projects)
	if err != nil {
		return nil, err
	}
	logs := []ProjectLog{{Project: project}}
	for _, r := range read {
		l := r.admitted(tx)
		if l.Project.ID == project.ID {
			logs[0] = l
			continue
		}
		logs = append(logs, l)
	}
	return logs, nil
}

// projectLog is a project's log as the store holds it.
type projectLog struct {
	project Project
	entries []Entry
	judged  map[string]bool
}

// readLogs reads the logs of several projects on tx, listed with one query.
func readLogs(ctx context.Context, tx platstore.ContextTx, projects []Project) ([]projectLog, error) {
	versions, err := listLogs(ctx, tx, projects)
	if err != nil {
		return nil, err
	}
	return logsOf(ctx, tx, projects, versions)
}

// listLogs lists the segments and the judgements of several projects' logs, by
// project and name.
func listLogs(ctx context.Context, tx platstore.ContextTx, projects []Project) (map[string]map[string]platstore.ObjectVersion, error) {
	ids := make([]string, len(projects))
	for i, p := range projects {
		ids[i] = p.ID
	}
	return tx.VersionsIn(ctx, ids, []string{workspace.RemoteLogDir, bstore.JudgedDir})
}

// logsOf reads the logs of several projects from the objects that versions lists
// (listLogs).
func logsOf(ctx context.Context, tx platstore.ContextTx, projects []Project, versions map[string]map[string]platstore.ObjectVersion) ([]projectLog, error) {
	var err error
	out := make([]projectLog, len(projects))
	for i, p := range projects {
		segments := map[string]platstore.ObjectVersion{}
		var judgements []string
		for name, v := range versions[p.ID] {
			if strings.HasPrefix(name, bstore.JudgedDir) {
				judgements = append(judgements, name)
				continue
			}
			segments[name] = v
		}
		out[i].project = p
		if out[i].entries, err = logOf(ctx, tx, p.ID, p.Key, segments); err != nil {
			return nil, err
		}
		if out[i].judged, err = judgedBy(ctx, tx, p.ID, judgements); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// admitted is the log with what stands as a suggestion set apart, its blobs
// read through blobs.
func (p projectLog) admitted(blobs ObjectReader) ProjectLog {
	l := ProjectLog{Project: p.project, Blobs: blobs}
	l.Entries, l.Suggestions = (&Gate{}).Admit(p.entries, p.judged)
	// The gate applied the verdicts. Left in, one that set an operation
	// aside would hide what it changes when it is judged again.
	l.Entries = slices.DeleteFunc(l.Entries, func(e Entry) bool { return e.Op.Kind == workspace.OpGateVerdict })
	in := map[string]bool{}
	for _, e := range l.Entries {
		in[e.Op.ID] = true
	}
	for _, e := range p.entries {
		if rule, err := contextop.RuleOf(e.Op.Kind); err == nil && rule.Context() && !in[e.Op.ID] && !e.PushedBy.Server {
			l.Refused = append(l.Refused, e.Op)
		}
	}
	return l
}

// withOps is logs with ops accepted last in the first project's log.
func withOps(logs []ProjectLog, ops []workspace.Op) []ProjectLog {
	out := slices.Clone(logs)
	out[0] = out[0].with(ops)
	return out
}

// with is the log with ops accepted last.
func (l ProjectLog) with(ops []workspace.Op) ProjectLog {
	l.Entries = slices.Clone(l.Entries)
	for _, op := range ops {
		l.Entries = append(l.Entries, Entry{Op: op, AcceptedAt: 1<<63 - 1, Accepted: int64(len(l.Entries) + 1)})
	}
	return l
}

// split decides which of ops, in order, wait for review. waitingPuts are the
// concepts that only operations already waiting in the log put. alone are the
// operations that may change a rule in force without waiting (decidesAlone);
// one that builds on an operation that waits, or puts a concept that one put,
// waits with it. It returns why each waits, by id.
func split(ctx context.Context, logs []ProjectLog, ops []workspace.Op, waitingPuts, alone map[string]bool) (map[string]string, error) {
	waits := map[string]string{}
	if !slices.ContainsFunc(ops, func(op workspace.Op) bool { return maySteer(op.Kind) }) {
		return waits, nil
	}
	before, err := RulesInForce(ctx, logs)
	if err != nil {
		return nil, err
	}
	after, err := RulesInForce(ctx, withOps(logs, ops))
	if err != nil {
		return nil, err
	}
	if maps.Equal(before, after) && len(waitingPuts) == 0 {
		return waits, nil
	}
	ix, err := newIndex(ctx, logs)
	if err != nil {
		return nil, err
	}
	puts := maps.Clone(waitingPuts)
	if puts == nil {
		puts = map[string]bool{}
	}
	var accepted []workspace.Op
	// quiet checks that what was accepted beside the operations of alone leaves
	// every governed rule as it was: each was judged by itself, and two can
	// change a rule between them.
	quiet := func() error {
		after, err := RulesInForce(ctx, withOps(logs, accepted))
		if err != nil {
			return err
		}
		if d := Differ(before, after); len(d) > 0 {
			return &contextop.AdmitError{Reason: contextop.RefusedUnreadable,
				Err: fmt.Errorf("the operations that need no review change the %s rule of %s between them", d[0].Key.Kind, d[0].Key.ID)}
		}
		return nil
	}
	// decided reports that the last accepted operation was one of alone, whose
	// change before does not hold yet.
	decided := false
	for _, op := range ops {
		t, err := ix.touches(ctx, op)
		if err != nil {
			return nil, err
		}
		why, changed := "", false
		switch {
		case t.dependsOn(puts, waits, ix),
			alone[op.ID] && slices.ContainsFunc(t.puts, func(id string) bool { return puts[id] }):
			why = DependsWhy
		default:
			if changed, err = ix.changes(ctx, op, t); err != nil {
				return nil, err
			}
			if changed && !alone[op.ID] {
				why = ReviewWhy
			}
		}
		if why != "" {
			waits[op.ID] = why
			for _, id := range t.puts {
				puts[id] = true
			}
			continue
		}
		switch {
		case changed && !decided:
			err = quiet()
		case decided && !changed:
			before, err = RulesInForce(ctx, withOps(logs, accepted))
		}
		if err != nil {
			return nil, err
		}
		decided = changed
		accepted = append(accepted, op)
		ix.add(0, Entry{Op: op, AcceptedAt: 1<<63 - 1, Accepted: int64(len(ix.entries[0]) + 1)}, t)
	}
	if decided {
		return waits, nil
	}
	return waits, quiet()
}

// maySteer reports the operation kinds a governed term rule is folded from.
func maySteer(kind string) bool {
	return kind == projector.KindTerms || kind == projector.KindRules ||
		strings.HasPrefix(kind, contextop.OpKindPrefix) || kind == workspace.OpForgetProject
}

// touched is what one operation can change.
type touched struct {
	concepts, relations, rules, subjects map[string]bool
	// puts are the concepts the operation puts, and joins the concepts its
	// relations join without putting them.
	puts, joins []string
	cause       string
	// wide reports an operation whose effect on the ledger is read from all
	// of it.
	wide bool
}

func newTouched() touched {
	return touched{concepts: map[string]bool{}, relations: map[string]bool{}, rules: map[string]bool{}, subjects: map[string]bool{}}
}

func (t touched) merge(o touched) touched {
	maps.Copy(t.concepts, o.concepts)
	maps.Copy(t.relations, o.relations)
	maps.Copy(t.rules, o.rules)
	maps.Copy(t.subjects, o.subjects)
	t.wide = t.wide || o.wide
	return t
}

// dependsOn reports an operation that builds on one that waits: it joins a
// concept only a waiting operation puts, or names a waiting operation.
func (t touched) dependsOn(puts map[string]bool, waits map[string]string, ix *index) bool {
	if waits[t.cause] != "" {
		return true
	}
	for id := range t.subjects {
		if waits[id] != "" {
			return true
		}
	}
	return slices.ContainsFunc(t.joins, func(id string) bool { return puts[id] && !ix.holds(id) })
}

// index finds the operations that touch a concept, a relation, a widened rule
// or a ledger subject, so one operation is judged by folding those alone.
type index struct {
	logs    []ProjectLog
	entries [][]Entry
	touch   [][]touched
	// by maps "c:<concept>", "r:<relation>", "w:<rule>" and "s:<subject>" to
	// positions in entries, per project.
	by []map[string][]int
	// resets are the positions of each project's resets.
	resets [][]int
	// joins maps a concept to the relations that join it, and ends a relation
	// to the concepts it has joined.
	joins, ends map[string]map[string]bool
	ops         map[string]workspace.Op
}

func newIndex(ctx context.Context, logs []ProjectLog) (*index, error) {
	ix := &index{
		logs: logs, entries: make([][]Entry, len(logs)), touch: make([][]touched, len(logs)), by: make([]map[string][]int, len(logs)),
		resets: make([][]int, len(logs)), joins: map[string]map[string]bool{}, ends: map[string]map[string]bool{},
		ops: map[string]workspace.Op{},
	}
	for i, l := range logs {
		ix.by[i] = map[string][]int{}
		if i == 0 {
			for _, op := range l.Refused {
				ix.ops[op.ID] = op
			}
			for _, e := range l.Entries {
				ix.ops[e.Op.ID] = e.Op
			}
		}
		for _, e := range l.Entries {
			t, err := ix.direct(ctx, i, e.Op)
			if err != nil {
				return nil, err
			}
			ix.add(i, e, t)
		}
	}
	return ix, nil
}

// add files an operation at the end of project i's log.
func (ix *index) add(i int, e Entry, t touched) {
	at := len(ix.entries[i])
	ix.entries[i] = append(ix.entries[i], e)
	ix.touch[i] = append(ix.touch[i], t)
	if i == 0 {
		ix.ops[e.Op.ID] = e.Op
	}
	if e.Op.Kind == workspace.OpContextReset || e.Op.Kind == workspace.OpForgetProject {
		ix.resets[i] = append(ix.resets[i], at)
		return
	}
	for prefix, ids := range map[string]map[string]bool{"c:": t.concepts, "r:": t.relations, "w:": t.rules, "s:": t.subjects} {
		for id := range ids {
			ix.by[i][prefix+id] = append(ix.by[i][prefix+id], at)
		}
	}
	for r := range t.relations {
		for c := range t.concepts {
			link(ix.joins, c, r)
			link(ix.ends, r, c)
		}
	}
}

func link(m map[string]map[string]bool, a, b string) {
	if m[a] == nil {
		m[a] = map[string]bool{}
	}
	m[a][b] = true
}

// holds reports whether any project's admitted log puts the concept.
func (ix *index) holds(concept string) bool {
	for i := range ix.by {
		for _, at := range ix.by[i]["c:"+concept] {
			if slices.Contains(ix.touch[i][at].puts, concept) {
				return true
			}
		}
	}
	return false
}

// direct is what an operation of project i names itself.
func (ix *index) direct(ctx context.Context, i int, op workspace.Op) (touched, error) {
	t := newTouched()
	reader := GatedReader(ix.logs[i].Blobs, ix.logs[i].Project.ID, nil)
	switch {
	case op.Kind == projector.KindTerms:
		change, err := projector.TermsChangeOf(ctx, reader, op)
		if err != nil {
			return t, err
		}
		for _, c := range change.PutConcepts {
			t.concepts[c.ID] = true
			t.puts = append(t.puts, c.ID)
		}
		for _, id := range change.DeleteConcepts {
			t.concepts[id] = true
		}
		for _, r := range change.PutRelations {
			t.relations[r.ID] = true
			for _, id := range []string{r.SourceID, r.TargetID} {
				t.concepts[id] = true
				if !slices.Contains(t.puts, id) {
					t.joins = append(t.joins, id)
				}
			}
		}
		for _, id := range change.DeleteRelations {
			t.relations[id] = true
		}
	case op.Kind == projector.KindRules:
		widened, narrowed, err := projector.RulesChangeOf(ctx, reader, op)
		if err != nil {
			return t, err
		}
		for _, r := range widened {
			narrowed = append(narrowed, r.ID)
		}
		for _, id := range narrowed {
			t.rules[id] = true
			if c, ok := strings.CutPrefix(id, projector.RuleKindConcept+":"); ok {
				t.concepts[c] = true
			}
		}
	case op.Kind == workspace.OpContextReset:
	case strings.HasPrefix(op.Kind, contextop.OpKindPrefix):
		id := op.ID
		for range len(ix.ops) + 1 {
			_, target := contextop.ScopeOf(op)
			next, ok := ix.ops[target]
			if target == "" {
				break
			}
			id = target
			if !ok {
				break
			}
			op = next
		}
		t.subjects[id] = true
	}
	if op.Kind == projector.KindTerms || op.Kind == projector.KindRules {
		origin, err := projector.OriginOf(op)
		if err != nil {
			return t, err
		}
		t.cause = origin.Cause
	}
	return t, nil
}

const kindEstablish = contextop.OpKindPrefix + string(contextop.KindEstablish)

// touches is what a new operation of the first project can change.
func (ix *index) touches(ctx context.Context, op workspace.Op) (touched, error) {
	if op.Kind == workspace.OpForgetProject {
		return touched{}, &contextop.AdmitError{Reason: contextop.RefusedSystem, Op: op.ID, Kind: op.Kind}
	}
	if op.Kind != workspace.OpContextReset {
		ix.ops[op.ID] = op
		t, err := ix.direct(ctx, 0, op)
		if err != nil {
			return t, err
		}
		if op.Kind == kindEstablish {
			t.wide = true
		}
		return t, nil
	}
	// A reset changes what it sets aside, and what an earlier reset it sets
	// aside had covered.
	held := make([]workspace.Op, 0, len(ix.entries[0])+1)
	for _, e := range ix.entries[0] {
		held = append(held, e.Op)
	}
	was, is := workspace.SetAside(held), workspace.SetAside(append(held, op))
	t := newTouched()
	for at, e := range ix.entries[0] {
		if was[e.Op.ID] != is[e.Op.ID] {
			t = t.merge(ix.touch[0][at])
		}
	}
	return t, nil
}

// changes reports whether accepting op changes a governed rule. It folds only
// the operations that touch what op touches.
func (ix *index) changes(ctx context.Context, op workspace.Op, t touched) (bool, error) {
	concepts, relations := maps.Clone(t.concepts), maps.Clone(t.relations)
	for c := range t.concepts {
		for r := range ix.joins[c] {
			relations[r] = true
		}
	}
	near := maps.Clone(concepts)
	for r := range relations {
		maps.Copy(near, ix.ends[r])
	}
	// What settled a rule is read from the whole ledger.
	ledger := strings.HasPrefix(op.Kind, contextop.OpKindPrefix)
	wide := ledger && (t.wide || ix.anySettled())
	logs := make([]ProjectLog, 0, len(ix.logs))
	for i, l := range ix.logs {
		at := map[int]bool{}
		take := func(prefix string, ids map[string]bool) {
			for id := range ids {
				for _, n := range ix.by[i][prefix+id] {
					at[n] = true
				}
			}
		}
		take("c:", near)
		take("r:", relations)
		take("w:", t.rules)
		if i == 0 {
			take("s:", t.subjects)
		}
		if len(at) == 0 && i > 0 {
			continue
		}
		for _, n := range ix.resets[i] {
			at[n] = true
		}
		if i == 0 && wide {
			for n, e := range ix.entries[i] {
				if strings.HasPrefix(e.Op.Kind, contextop.OpKindPrefix) {
					at[n] = true
				}
			}
		}
		l.Entries = nil
		for _, n := range slices.Sorted(maps.Keys(at)) {
			l.Entries = append(l.Entries, ix.entries[i][n])
		}
		if i > 0 {
			l.Refused = nil
		} else if !wide {
			l.Refused = slices.DeleteFunc(slices.Clone(l.Refused), func(op workspace.Op) bool { return !t.subjects[op.ID] })
		}
		logs = append(logs, l)
	}
	before, err := RulesInForce(ctx, logs)
	if err != nil {
		return false, err
	}
	after, err := RulesInForce(ctx, withOps(logs, []workspace.Op{op}))
	if err != nil {
		return false, err
	}
	return !maps.Equal(before, after), nil
}

// anySettled reports whether the first project's ledger holds a settling.
func (ix *index) anySettled() bool {
	return slices.ContainsFunc(ix.entries[0], func(e Entry) bool { return e.Op.Kind == kindEstablish })
}

// Overtaken refuses a release: the waiting operations no longer change what
// their reviewer was shown. Now is what they change as the log stands.
type Overtaken struct{ Now []Difference }

func (*Overtaken) Error() string {
	return "the terms changed after this change was shown for review; review what it changes now"
}

var errNotWaiting = errors.New("admission: the operation does not wait for review")

// Changes returns what the waiting operations ids of a project would change of
// the governed rules in force once somebody approves them, read on tx.
func Changes(ctx context.Context, tx platstore.ContextTx, project Project, ids []string) ([]Difference, error) {
	out, err := ChangesEach(ctx, tx, project, [][]string{ids})
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

// Undecided returns those of the waiting operations ids that leave a reviewer
// something to decide, and what they change, for a change-set that is yet to be
// proposed. Two members can record the same rule. Once one of the two is
// approved, the other records again what the project's context log puts in
// force already, word for word, and Undecided leaves it out. It returns nothing
// when nothing else is left.
func Undecided(ctx context.Context, tx platstore.ContextTx, project Project, ids []string) ([]string, []Difference, error) {
	out, before, err := changesEach(ctx, tx, project, [][]string{ids})
	if err != nil {
		return nil, nil, err
	}
	again := map[string]bool{}
	var left []Difference
	for _, d := range out[0] {
		if before.repeatedBy(d) {
			again[d.Key.ID] = true
		} else {
			left = append(left, d)
		}
	}
	if len(left) == 0 {
		return nil, nil, nil
	}
	rest := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return again[id] })
	if len(rest) == len(ids) {
		return ids, out[0], nil
	}
	without, err := Changes(ctx, tx, project, rest)
	if err != nil {
		return nil, nil, err
	}
	if ChangeDigest(without) != ChangeDigest(left) {
		// Something else among ids rests on what they record again.
		return ids, out[0], nil
	}
	return rest, left, nil
}

// ChangedBy returns what the operations ids of a project, which are in force,
// change of the governed rules, read on tx.
func ChangedBy(ctx context.Context, tx platstore.ContextTx, project Project, ids []string) ([]Difference, error) {
	logs, err := workspaceLogs(ctx, tx, project)
	if err != nil {
		return nil, err
	}
	after, err := RulesInForce(ctx, logs)
	if err != nil {
		return nil, err
	}
	logs = slices.Clone(logs)
	logs[0].Entries = slices.DeleteFunc(slices.Clone(logs[0].Entries), func(e Entry) bool { return slices.Contains(ids, e.Op.ID) })
	before, err := RulesInForce(ctx, logs)
	if err != nil {
		return nil, err
	}
	return Differ(before, after), nil
}

// ChangesEach is Changes for each group of waiting operations, reading the
// log and folding the rules in force once.
func ChangesEach(ctx context.Context, tx platstore.ContextTx, project Project, groups [][]string) ([][]Difference, error) {
	out, _, err := changesEach(ctx, tx, project, groups)
	return out, err
}

// changesEach is ChangesEach, with the rules in force that it compared with.
func changesEach(ctx context.Context, tx platstore.ContextTx, project Project, groups [][]string) ([][]Difference, InForce, error) {
	logs, err := workspaceLogs(ctx, tx, project)
	if err != nil {
		return nil, nil, err
	}
	entries, err := ReadProjectLog(ctx, tx, project.ID, project.Key)
	if err != nil {
		return nil, nil, err
	}
	waiting := waitingIn(entries)
	shown := func(logs []ProjectLog) (InForce, error) {
		rules, w, err := inForce(ctx, logs)
		if err != nil {
			return nil, err
		}
		return rules.withStandings(w)
	}
	before, err := shown(logs)
	if err != nil {
		return nil, nil, err
	}
	c, err := newCarrier(ctx, tx, logs, entries)
	if err != nil {
		return nil, nil, err
	}
	out := make([][]Difference, len(groups))
	for g, ids := range groups {
		var ops []workspace.Op
		for _, id := range ids {
			i := slices.IndexFunc(entries, func(e Entry) bool { return e.Op.ID == id })
			if i < 0 || !waiting[id] {
				return nil, nil, fmt.Errorf("%w: %s", errNotWaiting, workspace.ShortOpID(id))
			}
			ops = append(ops, entries[i].Op)
		}
		// A rule the terms cannot hold is shown without the term it would
		// write. Nobody can approve it (MayApprove).
		carried, err := c.writes(ctx, ops)
		if _, unwritable := errors.AsType[*contextop.AdmitError](err); err != nil && !unwritable {
			return nil, nil, err
		}
		after, err := shown(withOps(logs, slices.Concat(ops, carried)))
		if err != nil {
			return nil, nil, err
		}
		out[g] = Differ(before, after)
		if err := markStated(out[g], project.ID, c.language); err != nil {
			return nil, nil, err
		}
	}
	return out, before, nil
}

// ChangeDigest names a list of differences: two lists have the same digest
// exactly when they hold the same differences in the same order, and mark the
// same ones as stated. A page leaves those out, so the digest covers what its
// reader saw. Differ sorts what it returns, so the digest of a change is stable.
func ChangeDigest(diffs []Difference) string {
	h := sha256.New()
	for _, d := range diffs {
		for _, f := range []string{string(d.Key.Kind), d.Key.Project, d.Key.ID, d.Key.Locale, d.Key.Text, d.Before, d.After} {
			_, _ = fmt.Fprintf(h, "%d:%s", len(f), f)
		}
		if d.Stated {
			_, _ = io.WriteString(h, "stated")
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// IsNotWaiting reports whether err refuses an operation that does not wait
// for review.
func IsNotWaiting(err error) bool { return errors.Is(err, errNotWaiting) }

// WaitingFrom lists the operations of a project's log that wait for review
// and were sent by sender, in the order the log holds them.
func WaitingFrom(ctx context.Context, tx platstore.ContextTx, project Project, sender string) ([]string, error) {
	entries, err := ReadProjectLog(ctx, tx, project.ID, project.Key)
	if err != nil {
		return nil, err
	}
	waiting := WaitingIn(entries)
	var out []string
	for _, e := range entries {
		if by, ok := waiting[e.Op.ID]; ok && by == sender {
			out = append(out, e.Op.ID)
		}
	}
	return out, nil
}

// Waiting lists the operations of a project's log that wait for review, in
// the order the log holds them.
func Waiting(ctx context.Context, tx platstore.ContextTx, project Project) ([]string, error) {
	entries, err := ReadProjectLog(ctx, tx, project.ID, project.Key)
	if err != nil {
		return nil, err
	}
	waiting := waitingIn(entries)
	var out []string
	for _, e := range entries {
		if waiting[e.Op.ID] {
			out = append(out, e.Op.ID)
		}
	}
	return out, nil
}

// WaitingIn reads, from a project's log entries, the operations the server's
// verdicts leave waiting for review, each with the member whose push sent it.
func WaitingIn(entries []Entry) map[string]string {
	var verdicts []workspace.Op
	for _, e := range entries {
		if e.Op.Kind == workspace.OpGateVerdict && SystemWrite(e) {
			verdicts = append(verdicts, e.Op)
		}
	}
	return workspace.WaitingBy(verdicts)
}

// DecidedAlone reads, from a project's log entries, the operations that the
// owner of the workspace decided while nobody else could approve them.
func DecidedAlone(entries []Entry) map[string]bool {
	out := map[string]bool{}
	for _, e := range entries {
		if e.Op.Kind != workspace.OpGateVerdict || !SystemWrite(e) {
			continue
		}
		ids, _ := workspace.VerdictAlone(e.Op)
		for _, id := range ids {
			out[id] = true
		}
	}
	return out
}

// ApprovedAsOne reports whether the latest of the server's verdicts in a
// project's log entries that names any of the operations ids is one
// approval naming exactly them: they were approved together, and nothing
// judged any of them since.
func ApprovedAsOne(entries []Entry, ids []string) bool {
	if len(ids) == 0 {
		return false
	}
	var verdicts []workspace.Op
	for _, e := range entries {
		if e.Op.Kind == workspace.OpGateVerdict && SystemWrite(e) {
			verdicts = append(verdicts, e.Op)
		}
	}
	slices.SortFunc(verdicts, func(a, b workspace.Op) int { return strings.Compare(a.ID, b.ID) })
	want := slices.Compact(slices.Sorted(slices.Values(ids)))
	for _, v := range slices.Backward(verdicts) {
		demoted, reinstated := workspace.VerdictDemotes(v), workspace.VerdictReinstates(v)
		names := func(id string) bool { return slices.Contains(demoted, id) || slices.Contains(reinstated, id) }
		if !slices.ContainsFunc(want, names) {
			continue
		}
		return workspace.VerdictApprovedBy(v) != "" && len(demoted) == 0 &&
			slices.Equal(slices.Compact(slices.Sorted(slices.Values(reinstated))), want)
	}
	return false
}

// waitingIn reads the operations of a project's log entries that the
// server's verdicts leave waiting for review.
func waitingIn(entries []Entry) map[string]bool {
	var verdicts []workspace.Op
	for _, e := range entries {
		if e.Op.Kind == workspace.OpGateVerdict && SystemWrite(e) {
			verdicts = append(verdicts, e.Op)
		}
	}
	return workspace.Waiting(verdicts)
}

// Released is what an approval put in force. It is zero when the approval
// changed nothing.
type Released struct {
	// Ops are the operations approved, in the order the log holds them.
	Ops []workspace.Op
	// Senders are the members who sent them, each once.
	Senders []string
	// Log is the project's log, which names what the operations act on.
	Log []workspace.Op
}

// ErrMayNotApprove refuses an approval by a member who may not make the change
// themselves.
var ErrMayNotApprove = errors.New("a member who may change all of these terms, wherever they apply, approves this")

// Approval is what a member may do about operations that wait.
type Approval struct {
	// May reports that the member may put them in force: they review in the
	// project whose log holds them, and admission would let each take effect as
	// the member's own, wherever it lands and at every point it changes. The
	// same holds for the terms an approval of a rule writes. A term that
	// several projects hold is one record, so an approval that changes it asks
	// for the review permission in each of them.
	May bool
	// Unwritable reports a rule that the terms cannot hold, so that nobody can
	// put the operations in force.
	Unwritable bool
	// Projects are the projects the operations land in.
	Projects []string
}

// MayApprove answers for each group of operations that a project's log holds
// what p may do about it.
func MayApprove(ctx context.Context, tx platstore.ContextTx, p principal.Principal, project Project, groups [][]string) ([]Approval, error) {
	entries, err := ReadProjectLog(ctx, tx, project.ID, project.Key)
	if err != nil {
		return nil, err
	}
	return mayApprove(ctx, &sharedReading{tx: tx}, entries, p, project, groups)
}

// mayApprove is MayApprove over the project's log entries, with the logs of the
// workspace as logs reads them.
func mayApprove(ctx context.Context, logs *sharedReading, entries []Entry, p principal.Principal, project Project, groups [][]string) ([]Approval, error) {
	out := make([]Approval, len(groups))
	reviews := p.At(project.ID).Has(ReviewPermission)
	byID := make(map[string]workspace.Op, len(entries))
	for _, e := range entries {
		byID[e.Op.ID] = e.Op
	}
	reading, err := logs.read(ctx, project)
	if err != nil {
		return nil, err
	}
	hold := &holder{logs: logs, reading: reading, project: project, p: p, byID: byID}
	c, err := newCarrier(ctx, logs.tx, reading.from(project), entries)
	if err != nil {
		return nil, err
	}
	for i, ids := range groups {
		out[i].May = reviews && len(ids) > 0
		ops := make([]workspace.Op, 0, len(ids))
		for _, id := range ids {
			ops = append(ops, byID[id])
		}
		carried, err := c.writes(ctx, ops)
		if _, unwritable := errors.AsType[*contextop.AdmitError](err); unwritable {
			out[i].May, out[i].Unwritable = false, true
		} else if err != nil {
			return nil, err
		}
		holds, lands, err := hold.may(ctx, slices.Concat(ops, carried))
		if err != nil {
			return nil, err
		}
		out[i].May, out[i].Projects = out[i].May && holds, lands
	}
	return out, nil
}

// holder answers whether a principal may put operations of a project's log in
// force.
type holder struct {
	logs    *sharedReading
	reading *Reading
	project Project
	p       principal.Principal
	byID    map[string]workspace.Op
	// batch reads where each operation of an append that is not written yet
	// lands, in the order of the append. It is nil for operations the log holds.
	batch *logTx
}

// may reports whether admission would let each of ops take effect as the
// principal's own, wherever it lands and at every point it changes, and whether
// they review wherever one that can change a rule in force lands. It returns the
// projects the operations land in.
func (h *holder) may(ctx context.Context, ops []workspace.Op) (holds bool, projects []string, err error) {
	holds = true
	for _, op := range ops {
		lt := h.batch
		if lt == nil {
			lt = &logTx{tx: h.logs.tx, project: h.project, logs: h.logs, limited: h.p.Limited()}
		}
		landing := func(ctx context.Context, op workspace.Op, rule contextop.KindRule, byID map[string]workspace.Op) (contextop.Landing, error) {
			l, err := lt.landing(ctx, op, rule, byID)
			projects = append(projects, l.Projects...)
			return l, err
		}
		j, err := contextop.JudgeHeld(ctx, Principal(h.p, h.project.ID), contextop.AdmitProject{Key: h.project.Key, Landing: landing}, op, h.byID)
		if failed := h.reading.Failed(); failed != nil {
			return false, nil, failed
		}
		if _, refused := errors.AsType[*contextop.AdmitError](err); err != nil && !refused {
			return false, nil, err
		}
		holds = holds && err == nil && j.Outcome == contextop.Admitted
	}
	if slices.ContainsFunc(ops, func(op workspace.Op) bool { return maySteer(op.Kind) }) {
		holds = holds && !slices.ContainsFunc(projects, func(id string) bool { return !h.p.At(id).Has(ReviewPermission) })
	}
	return holds, projects, nil
}

// Release puts the waiting operations ids of a project in force, as p
// approved them, when what they change has the digest shown
// (ChangeDigest): the change the reviewer was shown. It returns *Overtaken,
// and writes nothing, when they change anything else, and ErrMayNotApprove when
// p may not approve them (MayApprove).
func Release(ctx context.Context, tx platstore.ContextTx, project Project, p principal.Principal, ids []string, shown string) (Released, error) {
	return release(ctx, tx, project, p, ids, shown, false)
}

// MergeRelease is Release for a change-set's merge. When an approval of
// exactly the operations ids already put them in force, and nothing judged
// them since, the release is settled and MergeRelease writes nothing. Any
// other settlement of them returns what Release returns for operations that
// no longer wait.
func MergeRelease(ctx context.Context, tx platstore.ContextTx, project Project, p principal.Principal, ids []string, shown string) (Released, error) {
	return release(ctx, tx, project, p, ids, shown, true)
}

func release(ctx context.Context, tx platstore.ContextTx, project Project, p principal.Principal, ids []string, shown string, settledHolds bool) (Released, error) {
	if err := tx.LockWorkspace(ctx, project.ID); err != nil {
		return Released{}, err
	}
	if err := tx.LockContext(ctx, project.ID); err != nil {
		return Released{}, err
	}
	if settledHolds {
		entries, err := ReadProjectLog(ctx, tx, project.ID, project.Key)
		if err != nil {
			return Released{}, err
		}
		if ApprovedAsOne(entries, ids) {
			return Released{}, nil
		}
	}
	now, err := Changes(ctx, tx, project, ids)
	if err != nil {
		return Released{}, err
	}
	if len(now) == 0 || ChangeDigest(now) != shown {
		return Released{}, &Overtaken{Now: now}
	}
	may, err := MayApprove(ctx, tx, p, project, [][]string{ids})
	if err != nil {
		return Released{}, err
	}
	if !may[0].May {
		return Released{}, ErrMayNotApprove
	}
	entries, err := ReadProjectLog(ctx, tx, project.ID, project.Key)
	if err != nil {
		return Released{}, err
	}
	latest := ""
	out := Released{Log: make([]workspace.Op, 0, len(entries))}
	sentBy := WaitingIn(entries)
	for _, e := range entries {
		latest = max(latest, e.Op.ID)
		out.Log = append(out.Log, e.Op)
		if !slices.Contains(ids, e.Op.ID) {
			continue
		}
		out.Ops = append(out.Ops, e.Op)
		if by := sentBy[e.Op.ID]; by != "" && !slices.Contains(out.Senders, by) {
			out.Senders = append(out.Senders, by)
		}
	}
	verdict, err := ApprovalSegment(project.Key, latest, ids, p.UserID)
	if err != nil {
		return Released{}, err
	}
	marker, err := JudgementObject(ids)
	if err != nil {
		return Released{}, err
	}
	logs, err := workspaceLogs(ctx, tx, project)
	if err != nil {
		return Released{}, err
	}
	c, err := newCarrier(ctx, tx, logs, entries)
	if err != nil {
		return Released{}, err
	}
	writes := slices.DeleteFunc(slices.Clone(out.Ops), func(op workspace.Op) bool { return !sharedWrite(op.Kind) })
	before, err := (&logTx{tx: tx, project: project}).beforeWrites(ctx, writes)
	if err != nil {
		return Released{}, err
	}
	if err := tx.PutContextObjects(ctx, project.ID, platstore.ServerPusher(), []platstore.ContextObject{verdict, marker}); err != nil {
		return Released{}, err
	}
	// A change that waited is in force from now on, so the other logs that hold
	// the term or the voice receive it now.
	if err := bring(ctx, tx, p, project, writes, before, brought{whole: true}); err != nil {
		return Released{}, err
	}
	return out, carryRelease(ctx, tx, p, c, out.Ops)
}

// ReviewPermission is what a member needs, beside the permission an
// operation needs, to put in force a change to a governed rule.
const ReviewPermission = platauth.PermManageVoice

// reviewedAnswer refuses what p records outside a push when it would change a
// governed rule in force and p does not hold the review permission. A pushed
// change to a governed rule waits for review (waitForReview); one the server
// records for a member, such as the keep of a suggestion, takes effect when
// it is admitted, so only a member who may review it may record it. What a push
// put in force and admission brings to another log was judged with the push.
func (l *logTx) reviewedAnswer(ctx context.Context, p principal.Principal, adm contextop.Admission) error {
	if l.batch.Pushed || l.batch.byPush || p.Kind == principal.System || p.At(l.project.ID).Has(ReviewPermission) {
		return nil
	}
	ops := l.steering(adm)
	d, err := l.changesRules(ctx, ops)
	if err != nil || len(d) == 0 {
		return err
	}
	return &contextop.AdmitError{Reason: contextop.RefusedPermission, Op: ops[0].ID, Kind: ops[0].Kind,
		Need: contextop.Need(ReviewPermission.String()),
		Err:  fmt.Errorf("it changes the governed %s rule of %s", d[0].Key.Kind, d[0].Key.ID)}
}

// steering are the operations of a batch that take effect with adm and can
// change a rule in force.
func (l *logTx) steering(adm contextop.Admission) []workspace.Op {
	effective := map[string]bool{}
	for _, id := range adm.Admitted {
		effective[id] = true
	}
	for _, id := range adm.Reinstated {
		effective[id] = true
	}
	var ops []workspace.Op
	for _, op := range l.batch.Ops {
		if effective[op.ID] {
			ops = append(ops, op)
		}
	}
	if !slices.ContainsFunc(ops, func(op workspace.Op) bool { return maySteer(op.Kind) }) {
		return nil
	}
	return ops
}

// changesRules is what ops of the batch change of the rules in force.
func (l *logTx) changesRules(ctx context.Context, ops []workspace.Op) ([]Difference, error) {
	if len(ops) == 0 {
		return nil, nil
	}
	logs, err := workspaceLogs(ctx, l.tx, l.project)
	if err != nil {
		return nil, err
	}
	logs[0].Blobs = batchBlobs{l}
	before, err := RulesInForce(ctx, logs)
	if err != nil {
		return nil, err
	}
	after, err := RulesInForce(ctx, withOps(logs, ops))
	if err != nil {
		return nil, err
	}
	return Differ(before, after), nil
}

// waitForReview splits what contextop.Judge admitted from p's push into what
// takes effect and what waits for review. What p decides without another member
// (decidesAlone) takes effect.
func (l *logTx) waitForReview(ctx context.Context, p principal.Principal, j contextop.Judged, adm contextop.Admission) (contextop.Judged, contextop.Admission, error) {
	if !l.batch.Pushed {
		return j, adm, nil
	}
	entries, err := ReadProjectLog(ctx, l.tx, l.project.ID, l.project.Key)
	if err != nil {
		return j, adm, err
	}
	// An operation that already waits for review, sent again, still waits:
	// nothing is judged anew.
	waiting := waitingIn(entries)
	if slices.ContainsFunc(j.Reinstated, func(id string) bool { return waiting[id] }) {
		still := func(ids []string) []string {
			return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return waiting[id] })
		}
		j.Reinstated, adm.Reinstated = still(j.Reinstated), still(adm.Reinstated)
	}
	var ops []workspace.Op
	again := map[string]bool{}
	for _, id := range j.Reinstated {
		again[id] = true
	}
	for _, op := range l.batch.Ops {
		if o, judged := j.Outcome(op.ID); again[op.ID] || (judged && o == contextop.Admitted) {
			ops = append(ops, op)
		}
	}
	if !slices.ContainsFunc(ops, func(op workspace.Op) bool { return maySteer(op.Kind) }) {
		return j, adm, nil
	}
	// The blobs the push carries are read from the batch.
	logs, err := workspaceLogs(ctx, l.tx, l.project)
	if err != nil {
		return j, adm, err
	}
	logs[0].Blobs = batchBlobs{l}
	// An answer the push brings can be about a suggestion that it brings too.
	for _, x := range j.Ops {
		if rule, err := contextop.RuleOf(x.Op.Kind); err == nil && rule.Context() && x.Outcome == contextop.Suggested {
			logs[0].Refused = append(logs[0].Refused, x.Op)
		}
	}
	puts, err := l.waitingPuts(ctx, entries, waiting)
	if err != nil {
		return j, adm, err
	}
	waits, err := split(ctx, logs, ops, puts, nil)
	if err != nil || len(waits) == 0 {
		return j, adm, err
	}
	alone, err := l.decidesAlone(ctx, p, entries, logs, waits)
	if err != nil {
		return j, adm, err
	}
	if len(alone) > 0 {
		all := waits
		for {
			if waits, err = split(ctx, logs, ops, puts, alone); err != nil {
				return j, adm, err
			}
			// One that builds on what waits waits too, and so does what belongs
			// with it.
			held := len(alone)
			maps.DeleteFunc(alone, func(id string, _ bool) bool { return waits[id] != "" })
			if len(alone) == held {
				break
			}
			if err := l.keepTogether(ctx, logs, all, alone); err != nil {
				return j, adm, err
			}
		}
		for _, op := range ops {
			if all[op.ID] == ReviewWhy && waits[op.ID] == "" {
				l.alone = append(l.alone, op.ID)
			}
		}
		j.Alone = l.alone
	}
	fresh := func(ids []string) []string {
		return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return waits[id] != "" })
	}
	j.Reinstated, adm.Reinstated, adm.Admitted = fresh(j.Reinstated), fresh(adm.Reinstated), fresh(adm.Admitted)
	j.Ops = slices.Clone(j.Ops)
	judged := map[string]bool{}
	for i, x := range j.Ops {
		judged[x.Op.ID] = true
		if why := waits[x.Op.ID]; why != "" {
			j.Ops[i].Outcome, j.Ops[i].Why = contextop.Suggested, why
			adm.Demoted = append(adm.Demoted, x.Op.ID)
			l.review = append(l.review, x.Op.ID)
		}
	}
	// A held operation sent again by a principal who may make it waits too,
	// and the answer names it.
	for _, op := range ops {
		if why := waits[op.ID]; why != "" && !judged[op.ID] {
			j.Ops = append(j.Ops, contextop.Judgement{Op: op, Outcome: contextop.Suggested, Why: why})
			adm.Demoted = append(adm.Demoted, op.ID)
			l.review = append(l.review, op.ID)
		}
	}
	return j, adm, nil
}

// waitingPuts are the concepts operations that wait in the log put.
func (l *logTx) waitingPuts(ctx context.Context, entries []Entry, waiting map[string]bool) (map[string]bool, error) {
	out := map[string]bool{}
	for _, e := range entries {
		if e.Op.Kind != projector.KindTerms || !waiting[e.Op.ID] {
			continue
		}
		change, err := projector.TermsChangeOf(ctx, l.reader(), e.Op)
		if err != nil {
			return nil, err
		}
		for _, c := range change.PutConcepts {
			out[c.ID] = true
		}
	}
	return out, nil
}

// batchBlobs reads a project's objects, those the append carries included.
type batchBlobs struct{ l *logTx }

func (b batchBlobs) ListContextObjects(ctx context.Context, projectID, dir string) ([]string, error) {
	return b.l.tx.ListContextObjects(ctx, projectID, dir)
}

func (b batchBlobs) ContextObjectVersions(ctx context.Context, projectID, dir string) (map[string]platstore.ObjectVersion, error) {
	return b.l.tx.ContextObjectVersions(ctx, projectID, dir)
}

func (b batchBlobs) GetContextObject(ctx context.Context, projectID, name string) (*platstore.ContextObject, error) {
	for _, obj := range b.l.batch.Objects {
		if obj.Name == name {
			return &obj, nil
		}
	}
	return b.l.tx.GetContextObject(ctx, projectID, name)
}
