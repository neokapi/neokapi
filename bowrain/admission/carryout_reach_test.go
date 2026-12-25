package admission_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// mayApprove is what p may do about each group of operations that wait.
func (w ruleWorld) mayApprove(p principal.Principal, groups ...[]string) []admission.Approval {
	w.t.Helper()
	var out []admission.Approval
	require.NoError(w.t, w.s.InContextTx(w.t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
		out, err = admission.MayApprove(ctx, tx, p, w.proj, groups)
		return err
	}))
	return out
}

// approve releases operations that wait as p, who was shown what they change.
func (w ruleWorld) approve(p principal.Principal, ids ...string) error {
	w.t.Helper()
	shown := admission.ChangeDigest(changes(w.t, w.s, w.proj, ids...))
	return w.s.InContextTx(w.t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
		_, err := admission.Release(ctx, tx, w.proj, p, ids, shown)
		return err
	})
}

// share puts a term in the terms of both projects.
func (w *twoProjects) share(id, word string) {
	w.t.Helper()
	for _, p := range []admission.Project{w.a, w.b} {
		op := w.concept(p, w.shared().Concepts(p.ID), id, func(c *termtypes.Concept) {
			c.Terms = []termtypes.Term{{Text: word, Locale: "en", Status: model.TermPreferred}}
		})
		op.ID = w.shared().NextID(op.At)
		_, err := admit(w.t, w.s, person(p.ID, manage), p, admission.Batch{Ops: []workspace.Op{op}, Answer: true})
		require.NoError(w.t, err)
	}
}

// A term that several projects hold is one record, so a rule kept in one of
// them holds in all. Whoever keeps or approves it reviews in each of them.
func TestAnswer_AsksForTheRightToReviewWhereTheTermIsHeld(t *testing.T) {
	member := func(w *twoProjects, there platauth.Permission) principal.Principal {
		p := memberOf(w.a.ID, "cat", manage)
		p.Elsewhere = map[string]principal.Standing{w.b.ID: {Permissions: there}}
		return p
	}
	for _, tt := range []struct {
		name  string
		there platauth.Permission
		want  contextop.Outcome
	}{
		{"reviews in both", manage, contextop.Admitted},
		{"manages the terms of the other project, and reviews in one", manage &^ platauth.PermManageVoice, contextop.Suggested},
		{"reviews in both, and manages the terms of one", manage &^ platauth.PermManageTerms, contextop.Suggested},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bothStores(t, func(t *testing.T, w *twoProjects) {
				w.share("c-use", "use")
				in := ruleWorld{t: t, s: w.s, proj: w.a}
				holds := func(word string) (out []bool) {
					for _, p := range []admission.Project{w.a, w.b} {
						found := false
						for _, term := range w.shared().Concepts(p.ID)["c-use"].Terms {
							found = found || term.Text == word
						}
						out = append(out, found)
					}
					return out
				}
				who, yes := member(w, tt.there), tt.want == contextop.Admitted

				rule := in.suggest(profile.TermRule{Term: "utilise", Replacement: "use"}, contextop.Scope{})
				assert.Equal(t, tt.want, in.answer(who, decision(t, "cat", contextop.KindKeep, rule)))
				assert.Equal(t, []bool{yes, yes}, holds("utilise"), "the rule stands in both projects or in neither")
				if !yes {
					assert.Equal(t, optypes.StatusSuggested, statusOf(t, w.s, w.a, rule))
				}

				rule = in.suggest(profile.TermRule{Term: "employ", Replacement: "use"}, contextop.Scope{})
				judged, err := admit(t, w.s, memberOf(w.a.ID, "ada", manage), w.a, admission.Batch{
					Ops: []workspace.Op{decision(t, "ada", contextop.KindKeep, rule)}, Pushed: true,
				})
				require.NoError(t, err)
				waits := judged.IDs(contextop.Suggested)
				require.Len(t, waits, 1)
				assert.Equal(t, yes, in.mayApprove(who, waits)[0].May, "the card offers what the approval allows")
				err = in.approve(who, waits...)
				if yes {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, admission.ErrMayNotApprove)
				}
				assert.Equal(t, []bool{yes, yes}, holds("employ"))
			})
		})
	}
}

// A checkout sends the terms it wrote with the rule it kept. Whoever approves
// the terms write by itself reviews in every project it lands in too.
func TestRelease_AsksForTheRightToReviewATermsWriteAlone(t *testing.T) {
	bothStores(t, func(t *testing.T, w *twoProjects) {
		w.share("c-use", "use")
		in := ruleWorld{t: t, s: w.s, proj: w.a}
		rule := in.suggest(profile.TermRule{Term: "utilise", Replacement: "use"}, contextop.Scope{})
		keep := decision(t, "ada", contextop.KindKeep, rule)
		held := w.shared().Concepts(w.a.ID)["c-use"]
		held.Terms = append(slices.Clone(held.Terms), termtypes.Term{Text: "utilise", Locale: "en", Status: model.TermForbidden})
		change, err := puts(held).Over(w.shared().Concepts(w.a.ID))
		require.NoError(t, err)
		write, err := projector.TermsWrite(w.a.Key, at, projector.Origin{By: "keep", Cause: rule}, change)
		write = later(t, write, err)
		judged, err := admit(t, w.s, memberOf(w.a.ID, "ada", manage), w.a, admission.Batch{Ops: []workspace.Op{keep, write}, Pushed: true})
		require.NoError(t, err)
		require.ElementsMatch(t, []string{keep.ID, write.ID}, judged.IDs(contextop.Suggested))

		one := memberOf(w.a.ID, "cat", manage)
		one.Elsewhere = map[string]principal.Standing{w.b.ID: {Permissions: manage &^ admission.ReviewPermission}}
		for _, group := range [][]string{{write.ID}, {keep.ID}, {keep.ID, write.ID}} {
			assert.False(t, in.mayApprove(one, group)[0].May)
			require.ErrorIs(t, in.approve(one, group...), admission.ErrMayNotApprove)
		}
		for _, p := range []admission.Project{w.a, w.b} {
			assert.Len(t, w.shared().Concepts(p.ID)["c-use"].Terms, 1, "nothing came into force")
		}

		both := memberOf(w.a.ID, "ben", manage)
		both.Elsewhere = map[string]principal.Standing{w.b.ID: {Permissions: manage}}
		require.NoError(t, in.approve(both, write.ID))
		for _, p := range []admission.Project{w.a, w.b} {
			assert.Len(t, w.shared().Concepts(p.ID)["c-use"].Terms, 2)
		}
	})
}

// outOfTime is a scope with a date that the terms cannot keep.
func outOfTime() contextop.Scope {
	end := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	return contextop.Scope{ValidTo: &end}
}

// A push or an answer cannot record a rule that nobody could put in force.
func TestAdmit_RefusesARuleOutsideTheYearsTheTermsKeep(t *testing.T) {
	onBothStores(t, func(t *testing.T, w ruleWorld) {
		rule := w.suggest(profile.TermRule{Term: "widgetron"}, contextop.Scope{})
		scope := outOfTime()
		keep := func() workspace.Op {
			return ledgerOp(t, "ada", contextop.KindKeep, map[string]any{"target": rule, "scope": scope})
		}
		for name, batch := range map[string]admission.Batch{
			"pushed suggestion": {Pushed: true, Ops: []workspace.Op{ledgerOp(t, "ada", contextop.KindObserve, map[string]any{
				"subject": optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{Term: "gizmo"}}, "scope": scope,
			})}},
			"pushed keep": {Pushed: true, Ops: []workspace.Op{keep()}},
			"answer":      {Answer: true, Ops: []workspace.Op{keep()}},
		} {
			before := len(w.entries())
			_, err := admit(t, w.s, memberOf(w.proj.ID, "ada", manage), w.proj, batch)
			var refused *contextop.AdmitError
			require.ErrorAs(t, err, &refused, name)
			assert.Equal(t, contextop.RefusedUnreadable, refused.Reason, name)
			assert.Equal(t, batch.Ops[0].ID, refused.Op, name)
			assert.Len(t, w.entries(), before, name)
		}
	})
}

// A log can hold such a rule from before the check. It keeps its own card from
// being approved, and every other one is shown and decided as before.
func TestChangesEach_AnUnwritableRuleStandsAlone(t *testing.T) {
	onBothStores(t, func(t *testing.T, w ruleWorld) {
		ada := memberOf(w.proj.ID, "ada", manage)
		waitsFor := func(rule string) []string {
			judged, err := admit(t, w.s, ada, w.proj, admission.Batch{Ops: []workspace.Op{decision(t, "ada", contextop.KindKeep, rule)}, Pushed: true})
			require.NoError(t, err)
			return judged.IDs(contextop.Suggested)
		}
		first := waitsFor(w.suggest(profile.TermRule{Term: "boat"}, contextop.Scope{}))
		target := w.suggest(profile.TermRule{Term: "widgetron"}, contextop.Scope{})
		bad := ledgerOp(t, "ada", contextop.KindKeep, map[string]any{"target": target, "scope": outOfTime()})
		data, err := workspace.EncodeSegment([]workspace.Op{bad})
		require.NoError(t, err)
		require.NoError(t, w.s.PutContextObjects(t.Context(), w.proj.ID, platstore.Member("ada"),
			[]platstore.ContextObject{{Name: workspace.SegmentName("w1", bad.ID), Data: data}}))
		mark, err := admission.VerdictOf(w.proj.Key, bad.ID, workspace.Verdict{Demoted: []string{bad.ID}, Review: []string{bad.ID}, By: "ada"})
		require.NoError(t, err)
		require.NoError(t, w.s.PutContextObjects(t.Context(), w.proj.ID, platstore.ServerPusher(), []platstore.ContextObject{mark}))
		last := waitsFor(w.suggest(profile.TermRule{Term: "ship"}, contextop.Scope{}))

		ben := memberOf(w.proj.ID, "ben", manage)
		groups := [][]string{first, {bad.ID}, last}
		var shown [][]admission.Difference
		require.NoError(t, w.s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
			shown, err = admission.ChangesEach(ctx, tx, w.proj, groups)
			return err
		}))
		for i, d := range shown {
			assert.NotEmpty(t, d, "group %d is shown", i)
		}
		may := w.mayApprove(ben, groups...)
		assert.Equal(t, []bool{true, false, true}, []bool{may[0].May, may[1].May, may[2].May})
		assert.Equal(t, []bool{false, true, false}, []bool{may[0].Unwritable, may[1].Unwritable, may[2].Unwritable})

		require.Error(t, w.approve(ben, bad.ID))
		require.NoError(t, w.approve(ben, first...))
		require.NoError(t, w.approve(ben, last...))
		assert.Equal(t, []string{"en boat forbidden", "en ship forbidden"}, w.words())
	})
}
