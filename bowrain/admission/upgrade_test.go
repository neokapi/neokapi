package admission_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/workspace"
)

// demotedIn names the operations of a project's log that the server's
// verdicts leave demoted.
func demotedIn(t *testing.T, s store, proj admission.Project) map[string]bool {
	t.Helper()
	entries, err := admission.ReadProjectLog(t.Context(), s, proj.ID, proj.Key)
	require.NoError(t, err)
	var verdicts []workspace.Op
	for _, e := range entries {
		if e.Op.Kind == workspace.OpGateVerdict && admission.SystemWrite(e) {
			verdicts = append(verdicts, e.Op)
		}
	}
	return workspace.Demoted(verdicts)
}

func tool(projectID string) principal.Principal {
	p := person(projectID, manage)
	p.Kind, p.Tool, p.TokenID = principal.Tool, "ci", "tok"
	return p
}

// A judgement is upgraded and never downgraded, on both stores.
func TestAdmit_AJudgementIsUpgradedNeverDowngraded(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			t.Run("a tool pushes a person's write, then the person pushes it", func(t *testing.T) {
				s := open(t)
				proj := project(t, s)
				op := termsOp(t, "c-upgrade")
				_, err := admit(t, s, tool(proj.ID), proj, admission.Batch{Ops: []workspace.Op{op}, Pushed: true})
				require.NoError(t, err)
				require.True(t, demotedIn(t, s, proj)[op.ID], "a tool's write is a suggestion")

				judged, err := admit(t, s, person(proj.ID, manage), proj, admission.Batch{Ops: []workspace.Op{op}, Pushed: true})
				require.NoError(t, err)
				assert.Equal(t, []string{op.ID}, judged.Reinstated)
				assert.False(t, demotedIn(t, s, proj)[op.ID], "the person's push reinstates it")
				admitted, err := admission.ReadJudged(t.Context(), s, proj.ID)
				require.NoError(t, err)
				assert.True(t, admitted[op.ID], "and records its admitted marker")
				assert.Contains(t, ids(gated(t, s, proj).Admitted), op.ID, "readers apply it")
			})
			t.Run("a manager's write pushed again by a tool", func(t *testing.T) {
				s := open(t)
				proj := project(t, s)
				op := termsOp(t, "c-standing")
				_, err := admit(t, s, person(proj.ID, manage), proj, admission.Batch{Ops: []workspace.Op{op}, Pushed: true})
				require.NoError(t, err)
				judged, err := admit(t, s, tool(proj.ID), proj, admission.Batch{Ops: []workspace.Op{op}, Pushed: true})
				require.NoError(t, err)
				assert.Empty(t, judged.Reinstated)
				assert.False(t, demotedIn(t, s, proj)[op.ID], "a weaker pusher never lowers a standing admission")
				assert.Contains(t, ids(gated(t, s, proj).Admitted), op.ID)
			})
			t.Run("other bytes under a held id", func(t *testing.T) {
				s := open(t)
				proj := project(t, s)
				op := termsOp(t, "c-bytes")
				_, err := admit(t, s, tool(proj.ID), proj, admission.Batch{Ops: []workspace.Op{op}, Pushed: true})
				require.NoError(t, err)
				changed := termsOp(t, "c-other")
				changed.ID = op.ID
				_, err = admit(t, s, person(proj.ID, platauth.PermAll), proj, admission.Batch{Ops: []workspace.Op{changed}, Pushed: true})
				var ae *contextop.AdmitError
				require.ErrorAs(t, err, &ae)
				assert.Equal(t, contextop.RefusedConflict, ae.Reason)
				assert.True(t, demotedIn(t, s, proj)[op.ID], "nothing changed")
			})
		})
	}
}
