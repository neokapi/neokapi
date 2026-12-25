package admission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// world is a workspace a random test writes to: a few projects, concepts and
// words, so the operations meet often.
type world struct {
	t        *testing.T
	r        *rand.Rand
	s        *sqlitestore.SQLiteStore
	projects []Project
	// sent are the operations each project was sent, kept or not.
	sent map[string][]workspace.Op
	// tick is the world's clock. An operation's id may name another instant.
	tick      time.Time
	proposals []proposal
	trace     []string
	did       map[string]int
}

// proposal is what one push left waiting, as its reviewer was shown it.
type proposal struct {
	project Project
	ids     []string
	shown   []Difference
}

const allPermissions = platauth.PermViewContent | platauth.PermTranslate | platauth.PermManageTerms |
	platauth.PermManageVoice | platauth.PermManageMemory | platauth.PermManageProject

func newWorld(t *testing.T, seed uint64) *world {
	t.Helper()
	s, err := sqlitestore.NewSQLiteStore(filepath.Join(t.TempDir(), "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	w := &world{
		t: t, r: rand.New(rand.NewPCG(seed, 1)), s: s, sent: map[string][]workspace.Op{},
		tick: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), did: map[string]int{},
	}
	for i := range 3 {
		p := &platstore.Project{Name: fmt.Sprint("P", i), WorkspaceID: "ws", DefaultSourceLanguage: model.LocaleEnglish}
		require.NoError(t, s.CreateProject(t.Context(), p))
		k := fmt.Sprintf("k1_random%d_%d", seed, i)
		_, err := s.BindContextKey(t.Context(), p.ID, k)
		require.NoError(t, err)
		w.projects = append(w.projects, Project{ID: p.ID, Key: workspace.ProjectKey(k)})
	}
	return w
}

func pick[T any](r *rand.Rand, from ...T) T { return from[r.IntN(len(from))] }

func (w *world) chance(percent int) bool { return w.r.IntN(100) < percent }

// nextID is an operation id, often one that sorts before or beside ids the
// log holds.
func (w *world) nextID(p Project) (string, time.Time) {
	w.tick = w.tick.Add(time.Duration(1+w.r.IntN(3)) * time.Second)
	at := w.tick
	// Each branch draws in turn, so the chances are tried in this order.
	held := w.sent[p.ID]
	if w.chance(25) {
		at = w.tick.Add(-time.Duration(w.r.IntN(120)) * time.Second)
	} else if w.chance(10) {
		at = w.tick.Add(time.Duration(w.r.IntN(120)) * time.Second)
	} else if len(held) > 0 && w.chance(10) {
		// The id of an operation the log holds, or that another project's
		// log holds.
		return pick(w.r, held...).ID, at
	} else if w.chance(10) {
		if other := w.sent[pick(w.r, w.projects...).ID]; len(other) > 0 {
			return pick(w.r, other...).ID, at
		}
	}
	return workspace.NewOpID(at, ""), at
}

func (w *world) concept() string { return fmt.Sprint("c", w.r.IntN(5)) }

func (w *world) term() termtypes.Term {
	t := termtypes.Term{
		Text: pick(w.r, "Boat", "boat", "ship", "vessel"), Locale: pick[model.LocaleID](w.r, "en", "nb"),
		Status: pick(w.r, model.TermApproved, model.TermForbidden, model.TermPreferred, model.TermDeprecated, model.TermProposed, model.TermAdmitted),
	}
	if w.chance(15) {
		t.Forms = []string{pick(w.r, "boats", "ships")}
	}
	if w.chance(10) {
		t.CompetitorTerm = true
	}
	if w.chance(10) {
		from := time.Date(2026, 1, 1+w.r.IntN(2), 0, 0, 0, 0, time.UTC)
		t.Validity = &graph.Validity{ValidFrom: &from}
	}
	if w.chance(20) {
		t.Note = pick(w.r, "a note", "another note")
	}
	return t
}

// version is a concept to put: the version in force with one thing changed,
// or a new one.
func (w *world) version(inForce map[string]termtypes.Concept) termtypes.Concept {
	id := w.concept()
	c, ok := inForce[id]
	if !ok || w.chance(15) {
		c = termtypes.Concept{ID: id, Terms: []termtypes.Term{w.term()}}
	}
	c.Terms = slices.Clone(c.Terms)
	c.Properties = maps.Clone(c.Properties)
	delete(c.Properties, termscope.PropProjects)
	switch w.r.IntN(9) {
	case 0, 1, 2:
		c.Definition = pick(w.r, "a thing that floats", "a craft", "")
	case 3:
		c.Terms = append(c.Terms, w.term())
	case 4:
		if len(c.Terms) > 0 {
			c.Terms[w.r.IntN(len(c.Terms))] = w.term()
		}
	case 5:
		if len(c.Terms) > 0 {
			c.Terms = slices.Delete(c.Terms, 0, 1)
		}
	case 6:
		c.DoNotTranslate = !c.DoNotTranslate
	case 7:
		c.Advisory = !c.Advisory
	case 8:
		c.SetTextScope(pick(w.r, "", "sentence-start"))
	}
	return c
}

func (w *world) relation() termtypes.ConceptRelation {
	return termtypes.ConceptRelation{
		ID: fmt.Sprint("r", w.r.IntN(3)), SourceID: w.concept(), TargetID: w.concept(),
		RelationType: pick(w.r, graph.LabelReplacedBy, graph.LabelRelated),
	}
}

func (w *world) termsWrite(p Project, change projector.TermsChange) workspace.Op {
	id, at := w.nextID(p)
	origin := projector.Origin{By: "test"}
	if w.chance(10) && len(w.sent[p.ID]) > 0 {
		origin = projector.Origin{By: pick(w.r, projector.OriginKeep, projector.OriginDrop), Cause: pick(w.r, w.sent[p.ID]...).ID}
	}
	op, err := projector.TermsWrite(p.Key, at, origin, change)
	require.NoError(w.t, err)
	op.ID = id
	return op
}

func (w *world) context(p Project, kind contextop.Kind, body map[string]any) workspace.Op {
	id, at := w.nextID(p)
	if body["actor"] == nil {
		body["actor"] = optypes.Actor{Kind: optypes.ActorPerson, Name: "ada"}
	}
	raw, err := json.Marshal(body)
	require.NoError(w.t, err)
	return workspace.Op{ID: id, Project: p.Key, Kind: contextop.OpKindPrefix + string(kind), At: at, Payload: raw}
}

func (w *world) subject() map[string]any {
	return map[string]any{"kind": "term", "term": profile.TermRule{Term: pick(w.r, "boat", "ship"), Replacement: pick(w.r, "vessel", "craft")}}
}

// target is an operation a context operation acts on, usually one the ledger
// holds.
func (w *world) target(p Project) string {
	var ids []string
	for _, op := range w.sent[p.ID] {
		if strings.HasPrefix(op.Kind, contextop.OpKindPrefix) || w.chance(5) {
			ids = append(ids, op.ID)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	return pick(w.r, ids...)
}

// op is one random operation.
func (w *world) op(p Project, inForce map[string]termtypes.Concept) (workspace.Op, bool) {
	var change projector.TermsChange
	switch n := w.r.IntN(100); {
	case n < 40:
		change.PutConcepts = append(change.PutConcepts, w.version(inForce))
		if w.chance(15) {
			change.PutConcepts = append(change.PutConcepts, w.version(inForce))
		}
		if w.chance(10) {
			change.PutRelations = append(change.PutRelations, w.relation())
		}
	case n < 45:
		change.DeleteConcepts = []string{w.concept()}
	case n < 53:
		change.PutRelations = []termtypes.ConceptRelation{w.relation()}
	case n < 57:
		change.DeleteRelations = []string{fmt.Sprint("r", w.r.IntN(3))}
	case n < 63:
		id, at := w.nextID(p)
		write := projector.WidenConcept
		if w.chance(50) {
			write = projector.NarrowConcept
		}
		op, err := write(p.Key, at, projector.Origin{By: "test"}, w.concept())
		require.NoError(w.t, err)
		op.ID = id
		return op, true
	case n < 70:
		return w.context(p, contextop.KindEdit, map[string]any{"subject": w.subject()}), true
	case n < 76:
		return w.context(p, contextop.KindObserve, map[string]any{"subject": w.subject(),
			"actor": optypes.Actor{Kind: optypes.ActorAgent, Name: "x", Session: "s"}}), true
	case n < 80:
		return w.context(p, contextop.KindCorrect, map[string]any{"subject": w.subject(),
			"correction": contextop.Correction{From: pick(w.r, "boat", "ship"), To: pick(w.r, "vessel", "craft")}}), true
	case n < 91:
		target := w.target(p)
		if target == "" {
			return workspace.Op{}, false
		}
		body := map[string]any{"target": target}
		kind := pick(w.r, contextop.KindKeep, contextop.KindKeep, contextop.KindDrop, contextop.KindWithdraw, contextop.KindWiden, contextop.KindEstablish)
		if kind == contextop.KindWiden {
			body["scope"] = contextop.Scope{Level: contextop.LevelWorkspace}
		}
		if kind == contextop.KindKeep && w.chance(30) {
			body["subject"] = w.subject()
		}
		return w.context(p, kind, body), true
	case n < 98:
		if len(w.sent[p.ID]) == 0 {
			return workspace.Op{}, false
		}
		return w.context(p, contextop.KindReset, map[string]any{"before": pick(w.r, w.sent[p.ID]...).ID}), true
	default:
		id, at := w.nextID(p)
		return workspace.Op{ID: id, Project: p.Key, Kind: workspace.OpForgetProject, At: at, Payload: []byte(`{}`)}, true
	}
	return w.termsWrite(p, change), true
}

// steers is what a check, a translation and a screen read from the terms in
// one project, through the projections they use themselves. It names each rule
// once and leaves out what review does not cover: retired terms, and a
// replacement that is no preferred term.
func (w *world) steers() (map[string]bool, map[string]termtypes.Concept) {
	ctx := w.t.Context()
	var folds []ProjectTerms
	out := map[string]bool{}
	say := func(p string, kind string, v any) {
		raw, err := json.Marshal(v)
		require.NoError(w.t, err)
		out[p+" "+kind+" "+string(raw)] = true
	}
	for _, p := range w.projects {
		entries, err := ReadProjectLog(ctx, w.s, p.ID, p.Key)
		require.NoError(w.t, err)
		judged, err := ReadJudged(ctx, w.s, p.ID)
		require.NoError(w.t, err)
		admitted, _ := (&Gate{}).Admit(entries, judged)
		reader := GatedReader(w.s, p.ID, admitted)
		fold, err := projector.FoldTerms(ctx, reader, p.Key, time.Time{}, nil)
		require.NoError(w.t, err)
		folds = append(folds, TermsOf(p.ID, fold, admitted))
		records, err := contextop.NewLedger(readOnly{reader}, nil).Records(ctx, contextop.Filter{Subjects: true})
		require.NoError(w.t, err)
		for _, r := range records {
			if rule, ok := r.Rule(); ok && r.Established {
				say(p.ID, "ledger", []any{r.ID, rule, r.Scope})
			}
		}
	}
	merged := MergeTerms(folds)
	inForce := map[string]termtypes.Concept{}
	for _, c := range merged.Concepts {
		concept := c.Concept
		if c.Widened {
			termscope.Limit(&concept)
		} else {
			termscope.Limit(&concept, c.Projects...)
		}
		inForce[concept.ID] = concept
		for _, p := range w.projects {
			if !termscope.AppliesIn(concept, p.ID) {
				continue
			}
			for _, loc := range []model.LocaleID{"en", "nb"} {
				preferred := concept.PreferredTerm(loc)
				if preferred != nil && preferred.Status == model.TermPreferred {
					say(p.ID, "preferred", []any{concept.ID, loc, preferred.Text, terms.NormalizeForms(preferred.Text, preferred.Forms), preferred.Validity})
				}
				for _, rule := range terms.SourceWordRules([]termtypes.Concept{concept}, loc) {
					i := slices.IndexFunc(concept.Terms, func(t termtypes.Term) bool {
						return t.Text == rule.Term && t.Locale == loc && (t.Status == model.TermForbidden || t.CompetitorTerm)
					})
					if i < 0 {
						continue
					}
					rule.Note, rule.Advisory = "", concept.Advisory
					if preferred == nil || preferred.Status != model.TermPreferred || rule.Replacement != preferred.Text {
						rule.Replacement = ""
					}
					say(p.ID, "word", []any{loc, rule})
				}
				if rule, ok := terms.RuleForConcept(concept, loc, "de"); ok && rule.DoNotTranslate {
					say(p.ID, "keep", []any{loc, rule})
				}
			}
		}
	}
	for _, r := range merged.Relations {
		if r.Relation.RelationType == graph.LabelReplacedBy {
			say("", "replaced", []any{r.Relation.ID, r.Relation.SourceID, r.Relation.TargetID})
		}
	}
	return out, inForce
}

// rules reads the governed rules in force as admission does.
func (w *world) rules() InForce {
	rules, _ := w.inForce()
	return rules
}

// standings are the rules in force with every term of the workspace.
func (w *world) standings() InForce {
	rules, held := w.inForce()
	out, err := rules.withStandings(held)
	require.NoError(w.t, err)
	return out
}

func (w *world) inForce() (rules InForce, held WorkspaceTerms) {
	require.NoError(w.t, w.s.InContextTx(w.t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
		logs, err := workspaceLogs(ctx, tx, w.projects[0])
		if err != nil {
			return err
		}
		rules, held, err = inForce(ctx, logs)
		return err
	}))
	return rules, held
}

func (w *world) admit(p Project, ops []workspace.Op, pushed bool) (contextop.Judged, error) {
	who := principal.Principal{Kind: principal.Person, UserID: "ada", ProjectID: p.ID, Project: allPermissions, Workspace: allPermissions}
	var out contextop.Judged
	err := w.s.InContextTx(w.t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
		out, err = Admit(ctx, tx, who, p, Batch{Ops: ops, Pushed: pushed})
		return err
	})
	return out, err
}

func (w *world) note(format string, args ...any) {
	w.trace = append(w.trace, fmt.Sprintf(format, args...))
}

func describe(ops []workspace.Op) string {
	var b strings.Builder
	for _, op := range ops {
		fmt.Fprintf(&b, "\n    %s %s %s", op.ID, op.Kind, op.Payload)
	}
	return b.String()
}

// push sends a batch from a checkout whose person may manage everything.
func (w *world) push() {
	p := pick(w.r, w.projects...)
	steers, inForce := w.steers()
	before := w.rules()
	var ops []workspace.Op
	for range 1 + w.r.IntN(5) {
		if op, ok := w.op(p, inForce); ok && !slices.ContainsFunc(ops, func(o workspace.Op) bool { return o.ID == op.ID }) {
			ops = append(ops, op)
		}
	}
	if len(ops) > 0 && w.chance(10) && len(w.sent[p.ID]) > 0 {
		// The checkout sends an operation again.
		if op := pick(w.r, w.sent[p.ID]...); !slices.ContainsFunc(ops, func(o workspace.Op) bool { return o.ID == op.ID }) {
			ops = append(ops, op)
		}
	}
	if len(ops) == 0 {
		return
	}
	judged, err := w.admit(p, ops, true)
	w.note("push to %s: %v%s", p.ID, err, describe(ops))
	after, _ := w.steers()
	if assert.Equal(w.t, steers, after, "a push changed a governed rule before anybody reviewed it") {
		assert.Empty(w.t, Differ(before, w.rules()), "a push changed a governed rule before anybody reviewed it")
	}
	if err != nil {
		w.did["push refused"]++
		_, ok := errors.AsType[*contextop.AdmitError](err)
		require.True(w.t, ok, "%v", err)
		return
	}
	w.sent[p.ID] = append(w.sent[p.ID], ops...)
	waiting := judged.IDs(contextop.Suggested)
	w.did["operations accepted"] += len(judged.IDs(contextop.Admitted))
	w.did["operations waiting"] += len(waiting)
	if len(waiting) > 0 {
		w.proposals = append(w.proposals, proposal{project: p, ids: waiting, shown: w.changes(p, waiting)})
	}
}

func (w *world) changes(p Project, ids []string) []Difference {
	var out []Difference
	require.NoError(w.t, w.s.InContextTx(w.t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
		out, err = Changes(ctx, tx, p, ids)
		return err
	}))
	return out
}

// approve releases a waiting change as its reviewer was shown it, however
// long ago that was.
func (w *world) approve() {
	if len(w.proposals) == 0 {
		return
	}
	i := w.r.IntN(len(w.proposals))
	pr := w.proposals[i]
	before := w.standings()
	steers, _ := w.steers()
	var released Released
	ben := principal.Principal{Kind: principal.Person, UserID: "ben", Project: platauth.PermAll, Workspace: platauth.PermAll}
	err := w.s.InContextTx(w.t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
		released, err = Release(ctx, tx, pr.project, ben, pr.ids, ChangeDigest(pr.shown))
		return err
	})
	w.note("approve %v in %s: %v", pr.ids, pr.project.ID, err)
	if err == nil {
		assert.Len(w.t, released.Ops, len(pr.ids), "an approval names each operation it put in force")
	} else {
		assert.Empty(w.t, released.Ops, "a refused approval names no operation")
	}
	got := Differ(before, w.standings())
	if overtaken, ok := errors.AsType[*Overtaken](err); ok {
		w.did["approvals overtaken"]++
		assert.Empty(w.t, got, "a refused approval changed a governed rule")
		pr.shown = overtaken.Now
		w.proposals[i] = pr
		if len(pr.shown) == 0 {
			w.proposals = slices.Delete(w.proposals, i, i+1)
		}
		return
	}
	if errors.Is(err, errNotWaiting) {
		w.proposals = slices.Delete(w.proposals, i, i+1)
		return
	}
	require.NoError(w.t, err)
	w.did["approvals"]++
	// The mark says how a page shows a difference, which the rules do not hold.
	shown := slices.Clone(pr.shown)
	for i := range shown {
		shown[i].Stated = false
	}
	assert.Equal(w.t, shown, got, "an approval changed something other than what its reviewer was shown")
	if after, _ := w.steers(); len(got) == 0 {
		assert.Equal(w.t, steers, after)
	}
	w.proposals = slices.Delete(w.proposals, i, i+1)
}

// write records an operation through the server's own routes, so the rules a
// push meets change under it.
func (w *world) write() {
	p := pick(w.r, w.projects...)
	_, inForce := w.steers()
	op, ok := w.op(p, inForce)
	if !ok || op.Kind == workspace.OpForgetProject {
		return
	}
	_, err := w.admit(p, []workspace.Op{op}, false)
	w.note("write to %s: %v%s", p.ID, err, describe([]workspace.Op{op}))
	if err == nil {
		w.sent[p.ID] = append(w.sent[p.ID], op)
	}
}

// TestReview_RandomPushes writes random operations to a workspace of several
// projects, with ids that clash, sort before held ones and repeat another
// project's. However they meet, a push changes no governed rule, and an
// approval changes exactly what its reviewer was shown.
func TestReview_RandomPushes(t *testing.T) {
	seeds := uint64(60)
	if testing.Short() {
		seeds = 10
	}
	did := map[string]int{}
	for seed := range seeds {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			w := newWorld(t, seed)
			for range 60 {
				switch n := w.r.IntN(10); {
				case n < 2:
					w.write()
				case n < 8:
					w.push()
				default:
					w.approve()
				}
				if t.Failed() {
					t.Log(strings.Join(w.trace, "\n"))
					t.FailNow()
				}
			}
			for k, n := range w.did {
				did[k] += n
			}
		})
	}
	t.Log(did)
	for _, k := range []string{"operations accepted", "operations waiting", "approvals", "approvals overtaken", "push refused"} {
		assert.Positive(t, did[k], "the random operations never reached: %s", k)
	}
}
