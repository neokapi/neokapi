package projector_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

// A write pulled from a remote that does not govern what it holds is judged
// by the actor it records, with the checkout's own admission: a person's
// takes effect, an agent's or a tool's stands as a suggestion, and one that
// names nobody, or whose kind nobody knows, stands as a suggestion too. A
// store write that carries out a decision follows that decision.
func TestJudgePulledJudgesByTheRecordedActor(t *testing.T) {
	ctx := t.Context()
	_, ws, _ := open(t)
	at := time.Now()
	last := ""
	nextID := func() string {
		last = workspace.NewOpID(at, last)
		return last
	}

	// Two decisions the checkout holds: one in force, one a verdict demoted.
	decided := workspace.Op{ID: nextID(), Project: key, Kind: contextop.OpKindPrefix + string(contextop.KindEdit), At: at,
		Payload: []byte(`{"actor":{"kind":"person","name":"dana"}}`)}
	suggested := workspace.Op{ID: nextID(), Project: key, Kind: contextop.OpKindPrefix + string(contextop.KindEdit), At: at,
		Payload: []byte(`{"actor":{"kind":"agent","name":"claude","session":"s1"}}`)}
	verdict, err := workspace.GateVerdict(key, at, []string{suggested.ID})
	require.NoError(t, err)
	verdict.ID = nextID()
	_, err = ws.Record(ctx, decided, suggested, verdict)
	require.NoError(t, err)

	write := func(t *testing.T, origin projector.Origin, actor *contextop.Actor) workspace.Op {
		t.Helper()
		op, err := projector.TermsWrite(key, at, origin, projector.TermsChange{
			PutConcepts: []terms.Concept{concept("c-"+nextID(), "berth", model.TermPreferred)},
		})
		require.NoError(t, err)
		op.ID = last
		if actor != nil {
			op, err = projector.Attribute(op, *actor)
			require.NoError(t, err)
		}
		return op
	}
	tool := contextop.Actor{Kind: contextop.ActorTool, Name: "settle"}
	agent := contextop.Actor{Kind: contextop.ActorAgent, Name: "claude", Session: "s2"}
	unnamed := contextop.Actor{Kind: contextop.ActorPerson}

	byPerson := write(t, projector.Origin{By: "apply"}, &testPerson)
	byAgent := write(t, projector.Origin{By: "apply"}, &agent)
	byTool := write(t, projector.Origin{By: "apply"}, &tool)
	byNobody := write(t, projector.Origin{By: "apply"}, nil)
	byUnnamedPerson := write(t, projector.Origin{By: "apply"}, &unnamed)
	carryingOut := write(t, projector.Origin{By: "keep", Cause: decided.ID}, &tool)
	carryingOutSuggestion := write(t, projector.Origin{By: "keep", Cause: suggested.ID}, &tool)
	unknown := workspace.Op{ID: nextID(), Project: key, Kind: "terms.rewrite", At: at, Payload: []byte(`{}`)}
	memoryPair := workspace.Op{ID: nextID(), Project: key, Kind: projector.KindMemory, At: at, Payload: []byte(`{}`)}

	demoted, err := projector.JudgePulled(ctx, ws, []workspace.Op{
		byPerson, byAgent, byTool, byNobody, byUnnamedPerson, carryingOut, carryingOutSuggestion, unknown, memoryPair,
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		byAgent.ID, byTool.ID, byNobody.ID, byUnnamedPerson.ID, carryingOutSuggestion.ID, unknown.ID,
	}, demoted)
}
