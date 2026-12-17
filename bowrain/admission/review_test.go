package admission_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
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
