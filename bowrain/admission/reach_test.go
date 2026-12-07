package admission_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

// reach is a workspace of two bound projects: c-own applies in this project
// alone, c-shared in both, and relation r-cross joins the two.
type reach struct{ own, other string }

func (r reach) Bound(context.Context) ([]string, error) { return []string{r.own, r.other}, nil }

func (r reach) ConceptProjects(_ context.Context, id string) ([]string, bool, error) {
	switch id {
	case "c-own":
		return []string{r.own}, true, nil
	case "c-shared":
		return []string{r.own, r.other}, true, nil
	}
	return nil, false, nil
}

func (r reach) RelationConcepts(_ context.Context, id string) ([]string, bool, error) {
	if id == "r-cross" {
		return []string{"c-own", "c-shared"}, true, nil
	}
	return nil, false, nil
}

// changeOp is a terms write applying change.
func changeOp(t *testing.T, change projector.TermsChange) workspace.Op {
	t.Helper()
	at = at.Add(time.Second)
	op, err := projector.TermsWrite(key, at, projector.Origin{By: "test"}, change)
	require.NoError(t, err)
	op.ID = workspace.NewOpID(at, "")
	return op
}

func TestAdmit_JudgesWhereTheEffectLands(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			proj.Reach = reach{own: proj.ID, other: "other-project"}
			// A member who manages terms in this project only: on any other
			// project the principal holds no more than its workspace role.
			p := person(proj.ID, manage)
			p.Workspace = platauth.PermViewContent | platauth.PermTranslate

			cases := map[string]struct {
				change projector.TermsChange
				want   contextop.Outcome
			}{
				"put of a concept held here":             {projector.TermsChange{PutConcepts: []terms.Concept{{ID: "c-own"}}}, contextop.Admitted},
				"put of a new concept":                   {projector.TermsChange{PutConcepts: []terms.Concept{{ID: "c-new"}}}, contextop.Admitted},
				"delete of a concept held here":          {projector.TermsChange{DeleteConcepts: []string{"c-own"}}, contextop.Admitted},
				"put of a shared concept":                {projector.TermsChange{PutConcepts: []terms.Concept{{ID: "c-shared"}}}, contextop.Suggested},
				"delete of a shared concept":             {projector.TermsChange{DeleteConcepts: []string{"c-shared"}}, contextop.Suggested},
				"relation put onto a shared concept":     {projector.TermsChange{PutRelations: []terms.ConceptRelation{{ID: "r-new", SourceID: "c-own", TargetID: "c-shared"}}}, contextop.Suggested},
				"put of a relation that crosses":         {projector.TermsChange{PutRelations: []terms.ConceptRelation{{ID: "r-cross", SourceID: "c-own", TargetID: "c-own"}}}, contextop.Suggested},
				"delete of a relation that crosses":      {projector.TermsChange{DeleteRelations: []string{"r-cross"}}, contextop.Suggested},
				"relation between concepts held here":    {projector.TermsChange{PutRelations: []terms.ConceptRelation{{ID: "r-new", SourceID: "c-own", TargetID: "c-own"}}}, contextop.Admitted},
				"relation onto a concept the write puts": {projector.TermsChange{PutConcepts: []terms.Concept{{ID: "c-new"}}, PutRelations: []terms.ConceptRelation{{ID: "r-new", SourceID: "c-own", TargetID: "c-new"}}}, contextop.Admitted},
			}
			for what, tc := range cases {
				t.Run(what, func(t *testing.T) {
					op := changeOp(t, tc.change)
					judged, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{op}})
					require.NoError(t, err)
					got, _ := judged.Outcome(op.ID)
					assert.Equal(t, tc.want, got)
				})
			}

			at = at.Add(time.Second)
			voice := workspace.Op{ID: workspace.NewOpID(at, ""), Project: key, Kind: projector.KindVoice, Payload: []byte(`{}`), At: at}
			judged, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{voice}})
			require.NoError(t, err)
			got, _ := judged.Outcome(voice.ID)
			assert.Equal(t, contextop.Suggested, got, "a voice write lands in the whole workspace")
		})
	}
}

// A write whose landing cannot be read is refused: nothing defaults it to
// this project.
func TestAdmit_RefusesAWriteWhoseLandingCannotBeRead(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			proj.Reach = reach{own: proj.ID, other: "other-project"}
			for what, change := range map[string]projector.TermsChange{
				"delete of a concept no project holds":     {DeleteConcepts: []string{"c-gone"}},
				"delete of a relation no project holds":    {DeleteRelations: []string{"r-gone"}},
				"relation onto a concept no project holds": {PutRelations: []terms.ConceptRelation{{ID: "r-new", SourceID: "c-own", TargetID: "c-gone"}}},
			} {
				t.Run(what, func(t *testing.T) {
					_, err := admit(t, s, person(proj.ID, manage), proj, admission.Batch{Ops: []workspace.Op{changeOp(t, change)}})
					var ae *contextop.AdmitError
					require.ErrorAs(t, err, &ae)
					assert.Equal(t, contextop.RefusedUnreadable, ae.Reason)
				})
			}
		})
	}
}
