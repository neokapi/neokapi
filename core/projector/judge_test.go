package projector_test

import (
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A write pulled from a remote that does not govern what it holds is judged
// by the actor it records, with the checkout's own admission: a person's
// takes effect, an agent's or a tool's stands as a suggestion, and one that
// names nobody, or whose kind nobody knows, stands as a suggestion too.
//
// A store write that carries out a decision is judged by its actor as well:
// the cause it names and the id it carries are its writer's say-so, so a
// tool's or an agent's such write stands as a suggestion whatever it cites,
// and a person's takes effect.
func TestJudgePulledJudgesByTheRecordedActor(t *testing.T) {
	ctx := t.Context()
	_, ws, _ := open(t)
	ledger := contextop.NewLedger(ws, contextop.Allow)
	rule := optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{Term: "utilise", Replacement: "use"}}
	agent := optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s1"}

	kept, err := ledger.Append(ctx, contextop.Record{Project: key, Actor: agent, Kind: contextop.KindObserve, Subject: rule})
	require.NoError(t, err)
	_, err = ledger.Append(ctx, contextop.Record{Project: key, Actor: testPerson, Kind: contextop.KindKeep, Target: kept.ID})
	require.NoError(t, err)
	unkept, err := ledger.Append(ctx, contextop.Record{Project: key, Actor: agent, Kind: contextop.KindObserve,
		Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{Term: "leverage", Replacement: "use"}}})
	require.NoError(t, err)
	demotedKept, err := ledger.Append(ctx, contextop.Record{Project: key, Actor: agent, Kind: contextop.KindObserve,
		Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{Term: "berth", Replacement: "quay"}}})
	require.NoError(t, err)
	demotedKeep, err := ledger.Append(ctx, contextop.Record{Project: key, Actor: agent, Kind: contextop.KindKeep, Target: demotedKept.ID})
	require.NoError(t, err)
	last, err := ws.NewestOpID(ctx)
	require.NoError(t, err)
	at := time.Now()
	verdict, err := workspace.GateVerdict(key, at, []string{demotedKeep.ID})
	require.NoError(t, err)
	verdict.ID = workspace.NewOpID(at, last)
	last = verdict.ID
	_, err = ws.Record(ctx, verdict)
	require.NoError(t, err)

	n := 0
	write := func(t *testing.T, origin projector.Origin, actor *optypes.Actor, change projector.TermsChange) workspace.Op {
		t.Helper()
		op, err := projector.TermsWrite(key, at, origin, change)
		require.NoError(t, err)
		last = workspace.NewOpID(at, last)
		op.ID = last
		if actor != nil {
			op, err = projector.Attribute(op, *actor)
			require.NoError(t, err)
		}
		return op
	}
	put := func(text string) projector.TermsChange {
		n++
		return projector.TermsChange{PutConcepts: []termtypes.Concept{concept("c-"+string(rune('a'+n)), text, model.TermPreferred)}}
	}
	tool := optypes.Actor{Kind: optypes.ActorTool, Name: "settle"}
	unnamed := optypes.Actor{Kind: optypes.ActorPerson}
	apply := projector.Origin{By: "apply"}

	byPerson := write(t, apply, &testPerson, put("berth"))
	byAgent := write(t, apply, &agent, put("berth"))
	byTool := write(t, apply, &tool, put("berth"))
	byNobody := write(t, apply, nil, put("berth"))
	byUnnamedPerson := write(t, apply, &unnamed, put("berth"))
	landsTheRule := write(t, projector.Origin{By: "keep", Cause: kept.ID}, &tool, put("use"))
	landsAnotherTerm := write(t, projector.Origin{By: "keep", Cause: kept.ID}, &tool, put("anchor"))
	takesOutARuleInForce := write(t, projector.Origin{By: "keep", Cause: kept.ID}, &tool, projector.TermsChange{DeleteConcepts: []string{"c-use"}})
	landsAnUnkeptRule := write(t, projector.Origin{By: "keep", Cause: unkept.ID}, &tool, put("use"))
	landsADemotedKeep := write(t, projector.Origin{By: "keep", Cause: demotedKept.ID}, &tool, put("quay"))
	takesOutAnUnkeptRule := write(t, projector.Origin{By: "observe", Cause: unkept.ID}, &tool, projector.TermsChange{DeleteConcepts: []string{"c-leverage"}})
	landsTheRuleAsPerson := write(t, projector.Origin{By: "keep", Cause: kept.ID}, &testPerson, put("use"))
	takesOutAnotherConcept := write(t, projector.Origin{By: "observe", Cause: unkept.ID}, &tool, projector.TermsChange{DeleteConcepts: []string{"c-berth"}})
	// A write whose id claims a time before every decision the log holds.
	backdated, err := projector.TermsWrite(key, at, projector.Origin{By: "keep", Cause: kept.ID}, put("use"))
	require.NoError(t, err)
	backdated.ID = workspace.NewOpID(at.Add(-24*time.Hour), "")
	backdated, err = projector.Attribute(backdated, tool)
	require.NoError(t, err)
	unknown := workspace.Op{ID: workspace.NewOpID(at, last), Project: key, Kind: "terms.rewrite", At: at, Payload: []byte(`{}`)}
	memoryPair := workspace.Op{ID: workspace.NewOpID(at, unknown.ID), Project: key, Kind: projector.KindMemory, At: at, Payload: []byte(`{}`)}

	demoted, err := projector.JudgePulled(ctx, ws, []workspace.Op{
		byPerson, byAgent, byTool, byNobody, byUnnamedPerson,
		landsTheRule, landsAnotherTerm, takesOutARuleInForce, landsAnUnkeptRule, landsADemotedKeep, takesOutAnUnkeptRule,
		landsTheRuleAsPerson, takesOutAnotherConcept, backdated,
		unknown, memoryPair,
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		byAgent.ID, byTool.ID, byNobody.ID, byUnnamedPerson.ID,
		landsTheRule.ID, landsAnotherTerm.ID, takesOutARuleInForce.ID, landsAnUnkeptRule.ID, landsADemotedKeep.ID,
		takesOutAnUnkeptRule.ID, takesOutAnotherConcept.ID, backdated.ID,
		unknown.ID,
	}, demoted, "only a person's writes, and writes that govern nothing, take effect")
}
