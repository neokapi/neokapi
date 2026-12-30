package billing

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The trial of an account is for the first workspace that it creates. When that one is
// deleted before the trial starts, the next one has it. After the start no other one does.
func TestOfferTrial_OneForAnAccount(t *testing.T) {
	store := newClosedStore(t)
	ctx := t.Context()
	offer := func(user, ws string) bool {
		seedWorkspace(t, store, ws, "free")
		OfferTrial(ctx, store, user, ws)
		assert.Zero(t, credits(t, store, ws), "the balance of a workspace before its trial")
		sub, err := store.GetSubscription(ctx, ws)
		if err != nil {
			return false
		}
		assert.Equal(t, PlanNone, sub.Plan)
		return sub.Status == StatusTrialOffered
	}
	assert.True(t, offer("kari", "first"))
	assert.False(t, offer("kari", "second"))
	assert.False(t, offer("", "without an owner"))
	assert.True(t, offer("ola", "of another account"))

	_, err := store.db.ExecContext(ctx, `DELETE FROM workspaces WHERE id = 'first'`)
	require.NoError(t, err)
	assert.True(t, offer("kari", "third"))

	for range 2 {
		credited, err := store.TakeTrialOffer(ctx, "third", "a card", FreeTrialGrantCredits)
		require.NoError(t, err)
		assert.True(t, credited)
		assert.Equal(t, int64(FreeTrialGrantCredits), credits(t, store, "third"))
	}
	_, err = store.db.ExecContext(ctx, `DELETE FROM workspaces WHERE id = 'third'`)
	require.NoError(t, err)
	assert.False(t, offer("kari", "fourth"))
}

func TestOfferTrial_AtTheSameTime(t *testing.T) {
	store := newClosedStore(t)
	workspaces := []string{"a", "b", "c", "d", "e", "f"}
	for _, ws := range workspaces {
		seedWorkspace(t, store, ws, "free")
	}
	var offers atomic.Int32
	var wg sync.WaitGroup
	for _, ws := range workspaces {
		wg.Go(func() {
			if offered, err := store.OfferTrial(t.Context(), "kari", ws); assert.NoError(t, err) && offered {
				offers.Add(1)
			}
		})
	}
	wg.Wait()
	assert.Equal(t, int32(1), offers.Load())
}
