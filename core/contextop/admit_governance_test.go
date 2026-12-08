package contextop

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
)

// governanceOp is a governance write over base.
func governanceOp(t *testing.T, base string) workspace.Op {
	t.Helper()
	op := storeOp("governance.write")
	payload, err := json.Marshal(map[string]string{"base": base})
	require.NoError(t, err)
	op.Payload = payload
	return op
}

// baseOf reads the base a governanceOp carries.
func baseOf(_ context.Context, op workspace.Op) (string, error) {
	var b struct {
		Base string `json:"base"`
	}
	err := json.Unmarshal(op.Payload, &b)
	return b.Base, err
}

// Governance writes form a chain: one is appended only over the head, the
// newest held write no verdict demotes; a suggestion moves no head; and two
// writes in one append chain over each other.
func TestAdmit_GovernanceWritesChain(t *testing.T) {
	tx := &memTx{}
	run := func(by Actor, g Authority, ops ...workspace.Op) (Judged, error) {
		return Admit(t.Context(), tx, AdmitPrincipal{Actor: by, Authority: g},
			AdmitProject{Key: admitKey, Pushed: true, Base: baseOf}, ops)
	}

	first := governanceOp(t, "")
	j, err := run(person, manager(), first)
	require.NoError(t, err)
	assert.Equal(t, []string{first.ID}, j.IDs(Admitted), "the first write needs no head")

	t.Run("a write over no head, when there is one, is stale", func(t *testing.T) {
		_, err := run(person, manager(), governanceOp(t, ""))
		var ae *AdmitError
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, RefusedStale, ae.Reason)
		assert.Equal(t, first.ID, ae.Head)
	})

	suggested := governanceOp(t, first.ID)
	t.Run("a member who may not manage the project suggests it", func(t *testing.T) {
		j, err := run(person, translator(), suggested)
		require.NoError(t, err)
		assert.Equal(t, []string{suggested.ID}, j.IDs(Suggested))
	})

	second := governanceOp(t, first.ID)
	t.Run("a suggestion moves no head", func(t *testing.T) {
		j, err := run(person, manager(), second)
		require.NoError(t, err)
		assert.Equal(t, []string{second.ID}, j.IDs(Admitted))
	})

	t.Run("two writes in one append chain over each other", func(t *testing.T) {
		a := governanceOp(t, second.ID)
		b := governanceOp(t, a.ID)
		j, err := run(person, manager(), a, b)
		require.NoError(t, err)
		assert.Equal(t, []string{a.ID, b.ID}, j.IDs(Admitted))
	})

	t.Run("a write over a head that moved is stale", func(t *testing.T) {
		_, err := run(person, manager(), governanceOp(t, second.ID))
		var ae *AdmitError
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, RefusedStale, ae.Reason)
	})

	t.Run("a venue that reads no base refuses it", func(t *testing.T) {
		_, err := Admit(t.Context(), &memTx{}, AdmitPrincipal{Actor: person, Authority: manager()},
			AdmitProject{Key: admitKey, Pushed: true}, []workspace.Op{governanceOp(t, "")})
		var ae *AdmitError
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, RefusedUnreadable, ae.Reason)
	})
}
