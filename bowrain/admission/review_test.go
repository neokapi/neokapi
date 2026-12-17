package admission_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// termOf is a concept with one English term.
func termOf(id, text string, status model.TermStatus) termtypes.Concept {
	return termtypes.Concept{ID: id, Terms: []termtypes.Term{{Text: text, Locale: "en", Status: status}}}
}

func puts(concepts ...termtypes.Concept) projector.TermsChange {
	return projector.TermsChange{PutConcepts: concepts}
}

// inForce folds what a project's log has in force.
func inForce(t *testing.T, s store, p admission.Project) map[string]termtypes.Concept {
	t.Helper()
	fold := folded(t, s, p)
	out := map[string]termtypes.Concept{}
	for _, c := range fold.Concepts {
		out[c.ID] = c
	}
	return out
}

func folded(t *testing.T, s store, p admission.Project) *projector.TermsFold {
	t.Helper()
	rd, err := termslog.ReadGated(t.Context(), s, &termslog.Gate{}, p.ID, p.Key)
	require.NoError(t, err)
	fold, err := projector.FoldTerms(t.Context(), rd.Reader, p.Key, time.Time{}, nil)
	require.NoError(t, err)
	return fold
}

// A governed change pushed by a person who manages terms waits for its
// review, and the ordinary part of the same operation takes effect. On both
// stores.
func TestReview_APushedGovernedChangeWaits(t *testing.T) {
	definition := func(c termtypes.Concept, text string) termtypes.Concept {
		c.Definition = text
		return c
	}
	noTranslate := func(c termtypes.Concept) termtypes.Concept {
		c.DoNotTranslate = true
		return c
	}
	berth := termOf("c-berth", "berth", model.TermApproved)
	banned := termOf("c-slip", "slip", model.TermForbidden)
	cases := []struct {
		name   string
		push   []projector.TermsChange
		waits  []int
		expect map[string]termtypes.Concept
	}{
		{"a new forbidden term", []projector.TermsChange{puts(termOf("c-new", "dock", model.TermForbidden))}, []int{0},
			map[string]termtypes.Concept{"c-berth": berth, "c-slip": banned}},
		{"a status change with an ordinary edit", []projector.TermsChange{puts(definition(termOf("c-berth", "berth", model.TermForbidden), "where a ship lies"))}, []int{0},
			map[string]termtypes.Concept{"c-berth": definition(berth, "where a ship lies"), "c-slip": banned}},
		{"a ban lifted", []projector.TermsChange{puts(termOf("c-slip", "slip", model.TermApproved))}, []int{0},
			map[string]termtypes.Concept{"c-berth": berth, "c-slip": banned}},
		{"a forbidden term removed from its concept", []projector.TermsChange{puts(termtypes.Concept{ID: "c-slip"})}, []int{0},
			map[string]termtypes.Concept{"c-berth": berth, "c-slip": banned}},
		{"a concept removed", []projector.TermsChange{{DeleteConcepts: []string{"c-berth"}}}, []int{0},
			map[string]termtypes.Concept{"c-berth": berth, "c-slip": banned}},
		{"do not translate", []projector.TermsChange{puts(noTranslate(berth))}, []int{0},
			map[string]termtypes.Concept{"c-berth": berth, "c-slip": banned}},
		{"an ordinary concept beside a governed one", []projector.TermsChange{puts(termOf("c-pier", "pier", model.TermApproved), termOf("c-new", "dock", model.TermForbidden))}, []int{0},
			map[string]termtypes.Concept{"c-berth": berth, "c-slip": banned, "c-pier": termOf("c-pier", "pier", model.TermApproved)}},
		{"an ordinary edit", []projector.TermsChange{puts(definition(berth, "where a ship lies"))}, nil,
			map[string]termtypes.Concept{"c-berth": definition(berth, "where a ship lies"), "c-slip": banned}},
		{"two writes that cancel out", []projector.TermsChange{puts(termOf("c-new", "dock", model.TermApproved)), {DeleteConcepts: []string{"c-new"}}}, nil,
			map[string]termtypes.Concept{"c-berth": berth, "c-slip": banned}},
	}
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					s := open(t)
					proj, _ := sharedWorkspace(t, s)
					p := person(proj.ID, manage)
					_, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{changeOp(t, puts(berth, banned))}})
					require.NoError(t, err)

					var ops []workspace.Op
					for _, c := range tc.push {
						ops = append(ops, changeOp(t, c))
					}
					judged, err := admit(t, s, p, proj, admission.Batch{Pushed: true, Ops: ops})
					require.NoError(t, err)
					var waits []string
					for _, i := range tc.waits {
						waits = append(waits, ops[i].ID)
					}
					assert.ElementsMatch(t, waits, judged.IDs(contextop.Suggested))

					got := inForce(t, s, proj)
					for id, want := range tc.expect {
						have, ok := got[id]
						if assert.True(t, ok, id) {
							assert.Equal(t, want.Definition, have.Definition, id)
							assert.Equal(t, want.DoNotTranslate, have.DoNotTranslate, id)
							require.Len(t, have.Terms, len(want.Terms), id)
							assert.Equal(t, want.Terms[0].Status, have.Terms[0].Status, id)
						}
					}
					assert.NotContains(t, got, "c-new")
				})
			}
		})
	}
}

// A relation to a concept that waits, and a later ordinary edit of that
// concept, wait with it. Neither refuses the push, nor does a push that
// repeats them.
func TestReview_WhatDependsOnAWaitingConceptWaits(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj, _ := sharedWorkspace(t, s)
			p := person(proj.ID, manage)
			_, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{changeOp(t, puts(termOf("c-berth", "berth", model.TermApproved)))}})
			require.NoError(t, err)
			joins := projector.TermsChange{PutRelations: []termtypes.ConceptRelation{{ID: "r-new", SourceID: "c-new", TargetID: "c-berth", RelationType: graph.LabelRelated}}}
			edited := termOf("c-new", "dock", model.TermForbidden)
			edited.Definition = "a place to moor"
			for _, change := range []projector.TermsChange{puts(termOf("c-new", "dock", model.TermForbidden)), joins, puts(edited)} {
				op := changeOp(t, change)
				judged, err := admit(t, s, p, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{op}})
				require.NoError(t, err)
				assert.Equal(t, []string{op.ID}, judged.IDs(contextop.Suggested))
			}
			fold := folded(t, s, proj)
			for _, r := range fold.Relations {
				assert.NotEqual(t, "r-new", r.ID)
			}
			assert.NotContains(t, inForce(t, s, proj), "c-new")
		})
	}
}

// A reset that would lift a ban waits, as the removal it amounts to would.
func TestReview_APushedResetOfAGovernedTermWaits(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj, _ := sharedWorkspace(t, s)
			p := person(proj.ID, manage)
			rule := changeOp(t, puts(termOf("c-slip", "slip", model.TermForbidden)))
			_, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{rule}})
			require.NoError(t, err)
			payload, err := json.Marshal(map[string]string{"before": rule.ID})
			require.NoError(t, err)
			at = at.Add(time.Second)
			reset := workspace.Op{ID: workspace.NewOpID(at, rule.ID), Project: key, Kind: workspace.OpContextReset, At: at, Payload: payload}
			judged, err := admit(t, s, p, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{reset}})
			require.NoError(t, err)
			assert.Equal(t, []string{reset.ID}, judged.IDs(contextop.Suggested))
			assert.Equal(t, model.TermForbidden, inForce(t, s, proj)["c-slip"].Terms[0].Status)
		})
	}
}

// An operation that waits keeps waiting when it is pushed again, and an older
// one that a newer one of the log outweighs changes nothing and takes effect.
func TestReview_ResentAndOlderOperations(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj, _ := sharedWorkspace(t, s)
			p := person(proj.ID, manage)
			older := changeOp(t, puts(termOf("c-berth", "berth", model.TermForbidden)))
			_, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{changeOp(t, puts(termOf("c-berth", "berth", model.TermApproved)))}})
			require.NoError(t, err)
			judged, err := admit(t, s, p, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{older}})
			require.NoError(t, err)
			assert.Empty(t, judged.IDs(contextop.Suggested))
			assert.Equal(t, model.TermApproved, inForce(t, s, proj)["c-berth"].Terms[0].Status)

			ban := changeOp(t, puts(termOf("c-berth", "berth", model.TermForbidden)))
			for range 2 {
				judged, err = admit(t, s, p, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{ban}})
				require.NoError(t, err)
				assert.Empty(t, judged.Reinstated)
				assert.Equal(t, model.TermApproved, inForce(t, s, proj)["c-berth"].Terms[0].Status)
			}
		})
	}
}

// What the server records itself, for a person or as the system, takes
// effect as it is judged now. A tool's push stands as a suggestion whole.
func TestReview_OnlyAPersonsPushWaitsForIt(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj, _ := sharedWorkspace(t, s)
			p := person(proj.ID, manage)
			ban := changeOp(t, puts(termOf("c-slip", "slip", model.TermForbidden)))
			judged, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{ban}})
			require.NoError(t, err)
			assert.Equal(t, []string{ban.ID}, judged.IDs(contextop.Admitted))

			tool := p
			tool.Kind = principal.Tool
			mixed := changeOp(t, puts(termOf("c-pier", "pier", model.TermApproved), termOf("c-dock", "dock", model.TermForbidden)))
			judged, err = admit(t, s, tool, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{mixed}})
			require.NoError(t, err)
			assert.Equal(t, []string{mixed.ID}, judged.IDs(contextop.Suggested))
			assert.NotContains(t, inForce(t, s, proj), "c-pier")
		})
	}
}

// A manager who sends a translator's suggestion again makes its ordinary part
// take effect, and its governed part waits. Sending it once more changes
// nothing, also after somebody else wrote the concept.
func TestReview_AManagerResendsASuggestion(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj, _ := sharedWorkspace(t, s)
			p := person(proj.ID, manage)
			_, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{changeOp(t, puts(termOf("c-berth", "berth", model.TermApproved)))}})
			require.NoError(t, err)
			edited := termOf("c-berth", "berth", model.TermForbidden)
			edited.Definition = "where a ship lies"
			op := changeOp(t, puts(edited))
			_, err = admit(t, s, person(proj.ID, platauth.PermViewContent|platauth.PermTranslate), proj, admission.Batch{Pushed: true, Ops: []workspace.Op{op}})
			require.NoError(t, err)
			assert.Empty(t, inForce(t, s, proj)["c-berth"].Definition, "a translator's write waits whole")

			held := &admission.Held{}
			_, err = admit(t, s, p, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{op}, Held: held})
			require.NoError(t, err)
			assert.Equal(t, []string{op.ID}, held.IDs)
			got := inForce(t, s, proj)["c-berth"]
			assert.Equal(t, "where a ship lies", got.Definition)
			assert.Equal(t, model.TermApproved, got.Terms[0].Status)

			later := got
			later.Definition = "a mooring"
			_, err = admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{changeOp(t, puts(later))}})
			require.NoError(t, err)
			_, err = admit(t, s, p, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{op}})
			require.NoError(t, err)
			assert.Equal(t, "a mooring", inForce(t, s, proj)["c-berth"].Definition)
		})
	}
}

// termRuleOp is an agent's suggestion to stop using term.
func termRuleOp(t *testing.T, term string) workspace.Op {
	t.Helper()
	op := ledgerOp(t, contextop.KindObserve, "", "")
	op.Payload = []byte(`{"actor":{"kind":"person"},"subject":{"kind":"term","term":{"term":"` + term + `","replacement":"x"}}}`)
	return op
}

// ledgerOp is an operation of the context ledger as a checkout records it.
func ledgerOp(t *testing.T, kind contextop.Kind, subject, target string) workspace.Op {
	t.Helper()
	at = at.Add(time.Second)
	body := map[string]any{"actor": map[string]string{"kind": "person"}}
	if subject != "" {
		body["subject"] = map[string]any{"kind": subject}
	}
	if target != "" {
		body["target"] = target
	}
	payload, err := json.Marshal(body)
	require.NoError(t, err)
	return workspace.Op{ID: workspace.NewOpID(at, ""), Project: key, Kind: contextop.OpKindPrefix + string(kind), At: at, Payload: payload}
}

// The ledger's record of a term rule waits with the rule, since an
// established record governs too. What puts no term rule in force, or takes
// none out, does not wait.
func TestReview_LedgerDecisionsOnTermRules(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj, _ := sharedWorkspace(t, s)
			p := person(proj.ID, manage)
			push := func(op workspace.Op) []string {
				judged, err := admit(t, s, p, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{op}})
				require.NoError(t, err)
				return judged.IDs(contextop.Suggested)
			}
			rule, other, note := ledgerOp(t, contextop.KindObserve, "term", ""), ledgerOp(t, contextop.KindObserve, "term", ""), ledgerOp(t, contextop.KindObserve, "note", "")
			for _, op := range []workspace.Op{rule, other, note} {
				assert.Empty(t, push(op), "a suggestion governs nothing")
			}
			for _, kind := range []contextop.Kind{contextop.KindKeep, contextop.KindEstablish, contextop.KindWiden} {
				op := ledgerOp(t, kind, "", rule.ID)
				assert.Equal(t, []string{op.ID}, push(op), kind)
			}
			direct := ledgerOp(t, contextop.KindEdit, "term", "")
			assert.Equal(t, []string{direct.ID}, push(direct))
			assert.Empty(t, push(ledgerOp(t, contextop.KindDrop, "", other.ID)), "nothing established it")
			if len(push(ledgerOp(t, contextop.KindKeep, "", note.ID))) > 0 {
				t.Error("a note is no term rule")
			}

			kept := ledgerOp(t, contextop.KindKeep, "", rule.ID)
			_, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{kept}})
			require.NoError(t, err)
			drop := ledgerOp(t, contextop.KindDrop, "", rule.ID)
			assert.Equal(t, []string{drop.ID}, push(drop), "it takes an established rule out")
		})
	}
}

// Once the change is in force through a merged change-set, the decision that
// caused the write is established. One whose rule is not in force is left a
// suggestion, and so is the write itself.
func TestEstablish_OnlyWhatIsInForce(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj, _ := sharedWorkspace(t, s)
			p := person(proj.ID, manage)
			var ids []string
			keep := func(id string) workspace.Op {
				rule := termRuleOp(t, id)
				kept := ledgerOp(t, contextop.KindKeep, "", rule.ID)
				at = at.Add(time.Second)
				write, err := projector.TermsWrite(key, at, projector.Origin{By: "apply"}, puts(termOf(id, id, model.TermForbidden)))
				require.NoError(t, err)
				write.ID = workspace.NewOpID(at, "")
				held := &admission.Held{}
				_, err = admit(t, s, p, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{rule, kept, write}, Held: held})
				require.NoError(t, err)
				assert.ElementsMatch(t, []string{kept.ID, write.ID}, held.IDs)
				ids = append(ids, held.IDs...)
				return kept
			}
			merged, replaced := keep("c-merged"), keep("c-replaced")
			_, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{changeOp(t, puts(termOf("c-merged", "c-merged", model.TermForbidden)))}})
			require.NoError(t, err)
			for range 2 {
				require.NoError(t, s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
					return admission.Establish(ctx, tx, proj, ids, "reviewer")
				}))
			}
			admitted := map[string]bool{}
			for _, e := range gated(t, s, proj).Admitted {
				admitted[e.Op.ID] = true
			}
			assert.True(t, admitted[merged.ID])
			assert.False(t, admitted[replaced.ID])
			assert.NotContains(t, inForce(t, s, proj), "c-replaced")
		})
	}
}
