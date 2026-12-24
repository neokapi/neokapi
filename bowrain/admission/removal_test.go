package admission_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A push may repeat a removal only where the project's own admitted
// history proves it. A later operation on that checkout can then land.
func TestAdmit_RepeatedRemoval(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			for kind, change := range map[string]projector.TermsChange{
				"concept":  {DeleteConcepts: []string{"c-own"}},
				"relation": {DeleteRelations: []string{"r-cross"}},
			} {
				t.Run(kind, func(t *testing.T) {
					s := open(t)
					proj, _ := sharedWorkspace(t, s)
					owner := person(proj.ID, manage)
					second := owner
					second.UserID = "bob"
					first := changeOp(t, change)
					repeated := changeOp(t, change)
					j, err := admit(t, s, owner, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{first}})
					require.NoError(t, err)
					require.Contains(t, j.IDs(contextop.Admitted), first.ID)
					next := termsOp(t, "c-new")
					j, err = admit(t, s, second, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{repeated, next}})
					require.NoError(t, err)
					assert.Equal(t, []string{repeated.ID, next.ID}, j.IDs(contextop.Admitted))
					rd := gated(t, s, proj)
					fold, err := projector.FoldTerms(t.Context(), rd.Reader, key, time.Time{}, nil)
					require.NoError(t, err)
					assert.Contains(t, fold.Revisions, "c-new")
					assert.Empty(t, fold.Relations)
					assert.Contains(t, ids(rd.Admitted), repeated.ID)
					if kind == "concept" {
						assert.NotContains(t, fold.Revisions, "c-own")
					}
				})
				t.Run("suggested "+kind+" removal does not count", func(t *testing.T) {
					s := open(t)
					proj, _ := sharedWorkspace(t, s)
					limited := person(proj.ID, platauth.PermViewContent|platauth.PermTranslate)
					first := changeOp(t, change)
					j, err := admit(t, s, limited, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{first}})
					require.NoError(t, err)
					require.Contains(t, j.IDs(contextop.Suggested), first.ID)
					_, err = admit(t, s, person(proj.ID, manage), proj, admission.Batch{Pushed: true, Ops: []workspace.Op{changeOp(t, change)}})
					assertUnreadable(t, err)
				})
			}
			t.Run("empty ids in history cannot prove a removal", func(t *testing.T) {
				s := open(t)
				proj := project(t, s)
				ctx := t.Context()
				// Seed a malformed historical segment with an authentic judgement.
				bad := changeOp(t, projector.TermsChange{DeleteConcepts: []string{""}, DeleteRelations: []string{""}})
				data, err := workspace.EncodeSegment([]workspace.Op{bad})
				require.NoError(t, err)
				require.NoError(t, s.PutContextObjects(ctx, proj.ID, platstore.Member("seeder"),
					[]platstore.ContextObject{{Name: workspace.SegmentName("w1", bad.ID), Data: data}}))
				mark, err := admission.JudgementObject([]string{bad.ID})
				require.NoError(t, err)
				require.NoError(t, s.PutContextObjects(ctx, proj.ID, platstore.ServerPusher(), []platstore.ContextObject{mark}))
				for _, change := range []projector.TermsChange{
					{DeleteConcepts: []string{"unknown"}},
					{DeleteRelations: []string{"unknown"}},
					{DeleteConcepts: []string{""}},
					{DeleteRelations: []string{""}},
				} {
					_, err := admit(t, s, person(proj.ID, manage), proj, admission.Batch{Pushed: true, Ops: []workspace.Op{changeOp(t, change)}})
					assertUnreadable(t, err)
				}
			})
			t.Run("a repeat cannot authorize another removal", func(t *testing.T) {
				s := open(t)
				proj, _ := sharedWorkspace(t, s)
				owner := person(proj.ID, manage)
				deletion := changeOp(t, projector.TermsChange{DeleteConcepts: []string{"c-own"}})
				_, err := admit(t, s, owner, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{deletion}})
				require.NoError(t, err)
				for _, change := range []projector.TermsChange{
					{DeleteConcepts: []string{"c-own", "c-unknown"}},
					{DeleteConcepts: []string{"c-own"}, DeleteRelations: []string{"r-unknown"}},
				} {
					_, err = admit(t, s, owner, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{changeOp(t, change)}})
					assertUnreadable(t, err)
				}
				limited := person(proj.ID, platauth.PermViewContent|platauth.PermTranslate)
				repeat := changeOp(t, projector.TermsChange{DeleteConcepts: []string{"c-own"}})
				j, err := admit(t, s, limited, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{repeat}})
				require.NoError(t, err)
				require.Contains(t, j.IDs(contextop.Suggested), repeat.ID)
			})
			t.Run("a deleted concept cannot support a relation", func(t *testing.T) {
				s := open(t)
				proj, _ := sharedWorkspace(t, s)
				owner := person(proj.ID, manage)
				deletion := changeOp(t, projector.TermsChange{DeleteConcepts: []string{"c-own"}})
				_, err := admit(t, s, owner, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{deletion}})
				require.NoError(t, err)
				hidden := changeOp(t, projector.TermsChange{DeleteRelations: []string{"r-cross"}})
				_, err = admit(t, s, owner, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{hidden}})
				assertUnreadable(t, err)
				relation := changeOp(t, projector.TermsChange{PutRelations: []termtypes.ConceptRelation{{ID: "r-new", SourceID: "c-own", TargetID: "c-shared"}}})
				_, err = admit(t, s, owner, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{relation}})
				assertUnreadable(t, err)
			})
			t.Run("only the readable project can prove removal", func(t *testing.T) {
				s := open(t)
				proj, otherID := sharedWorkspace(t, s)
				del := func() workspace.Op { return changeOp(t, projector.TermsChange{DeleteConcepts: []string{"c-own"}}) }
				_, err := admit(t, s, person(proj.ID, manage), proj, admission.Batch{Pushed: true, Ops: []workspace.Op{del()}})
				require.NoError(t, err)
				_, err = admit(t, s, person(proj.ID, platauth.PermManageTerms), proj, admission.Batch{Pushed: true, Ops: []workspace.Op{del()}})
				assertUnreadable(t, err)
				other := admission.Project{ID: otherID, Key: otherKey}
				member := person(otherID, manage)
				member.Workspace = 0
				op := del()
				op.Project = otherKey
				_, err = admit(t, s, member, other, admission.Batch{Pushed: true, Ops: []workspace.Op{op}})
				assertUnreadable(t, err)
				_, err = admit(t, s, person(proj.ID, manage), proj, admission.Batch{Ops: []workspace.Op{del()}})
				assertUnreadable(t, err)
			})
			t.Run("a recreation ends the removal", func(t *testing.T) {
				s := open(t)
				proj, _ := sharedWorkspace(t, s)
				owner := person(proj.ID, manage)
				del := func() workspace.Op { return changeOp(t, projector.TermsChange{DeleteConcepts: []string{"c-own"}}) }
				_, err := admit(t, s, owner, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{del()}})
				require.NoError(t, err)
				_, err = admit(t, s, owner, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{termsOp(t, "c-own")}})
				require.NoError(t, err)
				limited := person(proj.ID, platauth.PermViewContent|platauth.PermTranslate)
				removal := del()
				j, err := admit(t, s, limited, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{removal}})
				require.NoError(t, err)
				require.Contains(t, j.IDs(contextop.Suggested), removal.ID)
				// The concept is in force again, whatever somebody suggests, so
				// its removal is judged as a first one and not as a repeat.
				again := del()
				j, err = admit(t, s, owner, proj, admission.Batch{Pushed: true, Ops: []workspace.Op{again}})
				require.NoError(t, err)
				require.Contains(t, j.IDs(contextop.Admitted), again.ID)
				fold, err := projector.FoldTerms(t.Context(), gated(t, s, proj).Reader, key, time.Time{}, nil)
				require.NoError(t, err)
				assert.NotContains(t, fold.Revisions, "c-own")
			})
		})
	}
}

func assertUnreadable(t *testing.T, err error) {
	t.Helper()
	var ae *contextop.AdmitError
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, contextop.RefusedUnreadable, ae.Reason)
}
