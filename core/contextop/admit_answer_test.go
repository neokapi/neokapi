package contextop

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
)

// A two-sided decision stands or falls together: when one side lies beyond
// the principal's reach, the whole answer stands as a suggestion. Admitted
// apart, each side is judged on its own.
func TestAdmit_AnAnswerStandsOrFallsTogether(t *testing.T) {
	inReach := observeTerm(t, agent, map[string]string{"region": "nordics"})
	beyond := observeTerm(t, agent, map[string]string{"region": "iberia"})
	decide := func(answer bool) (Judged, *memTx) {
		g := manager()
		g.region = "nordics"
		tx := &memTx{ops: []workspace.Op{inReach, beyond}}
		keepOne := keep(t, person, inReach)
		dropOther := contextOp(t, Record{Actor: person, Kind: KindDrop, Target: beyond.ID})
		j, err := Admit(t.Context(), tx, AdmitPrincipal{Actor: person, Authority: g},
			AdmitProject{Key: admitKey, Answer: answer}, []workspace.Op{keepOne, dropOther})
		require.NoError(t, err)
		return j, tx
	}

	j, tx := decide(true)
	require.Len(t, j.Ops, 2)
	for _, x := range j.Ops {
		assert.Equal(t, Suggested, x.Outcome, "%s stands with the rest of its answer", x.Op.Kind)
	}
	assert.Equal(t, AnswerWhy, j.Ops[0].Why, "the side within reach says why it waits")
	assert.Empty(t, tx.puts[0].Admitted, "no side of the answer is marked admitted")
	assert.Len(t, tx.puts[0].Demoted, 2)

	j, _ = decide(false)
	assert.Equal(t, []string{j.Ops[0].Op.ID}, j.IDs(Admitted), "judged apart, the side within reach takes effect")
	assert.Equal(t, []string{j.Ops[1].Op.ID}, j.IDs(Suggested))
}
