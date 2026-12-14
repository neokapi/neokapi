package contextop

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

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
	run := func(by optypes.Actor, g Authority, ops ...workspace.Op) (Judged, error) {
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

// A held suggestion of a governance write is reinstated only over the head
// it was written over: one written over governance replaced since stays a
// suggestion, and one reinstated becomes the head the next write goes over.
func TestAdmit_GovernanceSuggestionsReinstateOnlyOverTheirHead(t *testing.T) {
	tx := &memTx{}
	run := func(g Authority, ops ...workspace.Op) (Judged, error) {
		return Admit(t.Context(), tx, AdmitPrincipal{Actor: person, Authority: g},
			AdmitProject{Key: admitKey, Pushed: true, Base: baseOf}, ops)
	}
	first := governanceOp(t, "")
	_, err := run(manager(), first)
	require.NoError(t, err)

	fresh := governanceOp(t, first.ID)
	j, err := run(translator(), fresh)
	require.NoError(t, err)
	require.Equal(t, []string{fresh.ID}, j.IDs(Suggested))
	j, err = run(manager(), fresh)
	require.NoError(t, err)
	assert.Equal(t, []string{fresh.ID}, j.Reinstated, "a suggestion over the head is reinstated")
	_, err = run(manager(), governanceOp(t, first.ID))
	var ae *AdmitError
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, RefusedStale, ae.Reason, "and is the head the next write goes over")
	assert.Equal(t, fresh.ID, ae.Head)

	stale := governanceOp(t, fresh.ID)
	_, err = run(translator(), stale)
	require.NoError(t, err)
	replaced := governanceOp(t, fresh.ID)
	_, err = run(manager(), replaced)
	require.NoError(t, err)
	j, err = run(manager(), stale)
	require.NoError(t, err)
	assert.Empty(t, j.Reinstated, "a suggestion over governance replaced since stays a suggestion")
	_, err = run(manager(), governanceOp(t, replaced.ID))
	require.NoError(t, err, "the head is still the write that replaced it")
}

// A governance write's id must sort after its base and the head, and may not
// name an instant far past the venue's clock: a chain's ids rise with the
// order the venue admits it in.
func TestAdmit_GovernanceWriteIDsFollowTheHead(t *testing.T) {
	tx := &memTx{}
	now := opSeq.Add(time.Hour)
	run := func(ops ...workspace.Op) error {
		_, err := Admit(t.Context(), tx, AdmitPrincipal{Actor: person, Authority: manager()},
			AdmitProject{Key: admitKey, Pushed: true, Base: baseOf, Now: func() time.Time { return now }}, ops)
		return err
	}
	head := governanceOp(t, "")
	require.NoError(t, run(head))

	reason := func(err error) RefusalReason {
		var ae *AdmitError
		require.ErrorAs(t, err, &ae)
		return ae.Reason
	}
	t.Run("an id before the head", func(t *testing.T) {
		op := governanceOp(t, head.ID)
		op.ID = workspace.NewOpID(head.At.Add(-time.Minute), "")
		assert.Equal(t, RefusedOrder, reason(run(op)))
	})
	t.Run("an id far past the venue's clock", func(t *testing.T) {
		op := governanceOp(t, head.ID)
		op.ID = workspace.NewOpID(now.Add(MaxChainedAhead+time.Minute), "")
		assert.Equal(t, RefusedOrder, reason(run(op)))
	})
	t.Run("an id after the head, within the clock", func(t *testing.T) {
		require.NoError(t, run(governanceOp(t, head.ID)))
	})
}
