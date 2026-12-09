package facetest

import (
	"testing"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/facetest/fixture"
	"github.com/stretchr/testify/require"
)

// ApproveDecision approves the app catalog's one nb translation in the
// fixture as a person, the way a review surface does: a decide operation
// through the change service. The decision context faces are asked about is
// this one.
func ApproveDecision(t *testing.T, p Project) {
	t.Helper()
	ctx := t.Context()
	a := &host.App{}
	a.InitRegistries()
	defer a.Shutdown()

	edition := model.EditionKey{Locale: "nb"}
	svc, err := a.ChangeService(ctx, host.ChangeServiceOptions{Project: p.Recipe, Origin: "facetest", TargetLocale: edition.Locale})
	require.NoError(t, err)
	page, err := svc.Read(ctx, change.ReadRequest{
		Doc: fixture.DecisionTarget, Blocks: []string{fixture.DecisionKey}, Editions: []model.EditionKey{edition},
	})
	require.NoError(t, err)
	require.NotEmpty(t, page.Blocks, "the fixture's catalog holds the block")
	b := page.Blocks[0]
	at, rev := b.Ref, b.Rev
	if at.Edition.Canonical() != edition.Canonical() {
		at.Edition, rev = edition, model.AbsentRevision
		if ed, ok := b.Editions[at.EditionText()]; ok {
			rev = ed.Rev
		}
	}
	approver := change.Actor{Kind: change.ActorPerson, Name: "facetest"}
	res, err := svc.Apply(host.WithChangeActor(ctx, approver), change.Set{Ops: []change.Op{
		{Kind: change.KindDecide, At: at, IfMatch: rev, Body: &change.Decide{Outcome: change.OutcomeEstablish}},
	}}, approver)
	require.NoError(t, err)
	// A face that asks after another approved the translation finds it
	// approved already.
	require.Contains(t, []change.OpStatus{change.OpApplied, change.OpUnchanged}, res.Ops[0].Status, "%+v", res.Ops[0].Error)
}
