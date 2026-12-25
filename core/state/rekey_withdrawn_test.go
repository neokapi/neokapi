package state_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/state"
)

// A record held under a document's path meets a withdrawal under the document's key.
// The later of the two stands, whether this checkout still has a row under the key or
// not, and a record that is not in force never keeps a live one away.
func TestRekeyAddresses_AWithdrawal(t *testing.T) {
	const path = "docs/intro.md"
	key := reconcile.DocumentKeyFor(path)
	for _, tc := range []struct {
		name, verdict string
		// after is how long after the withdrawal the record under the path was made.
		after time.Duration
		// row leaves this checkout's row under the key.
		row  bool
		want string
	}{
		{name: "a later rejection, with a row", verdict: "rejected", after: time.Hour, row: true, want: "rejected"},
		{name: "a later rejection, no row", verdict: "rejected", after: time.Hour, want: "rejected"},
		{name: "a later approval, with a row", verdict: "approved", after: time.Hour, row: true, want: "approved"},
		{name: "an older approval, with a row", verdict: "approved", after: -time.Hour, row: true},
		{name: "an older approval, no row", verdict: "approved", after: -time.Hour},
		{name: "an older rejection, with a row", verdict: "rejected", after: -time.Hour, row: true},
		{name: "a rejection in the same second", verdict: "rejected", row: true, want: "rejected"},
		{name: "an approval in the same second", verdict: "approved", row: true},
	} {
		for name, shared := range ledgers(t) {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				ctx, now := t.Context(), time.Date(2026, 3, 1, 10, 0, 0, int(time.Second/2), time.UTC)
				here, there := shared.checkout("here"), shared.checkout("there")
				there.SetClock(func() time.Time { return now })
				here.SetClock(func() time.Time { return now.Add(-24 * time.Hour) })
				first := unit("u1", key, "Alpha")
				first.Updated = now.Add(-48 * time.Hour).Format(time.RFC3339)
				require.NoError(t, there.Put(ctx, first))
				if tc.row {
					require.NoError(t, here.Put(ctx, first))
				}
				require.NoError(t, there.Delete(ctx, first.Key()))

				record := unit("u1", path, "Alpha")
				record.Decision.ReviewState = tc.verdict
				record.Updated = now.Add(tc.after).Format(time.RFC3339)
				record.Decision.At = record.Updated
				require.NoError(t, here.Put(ctx, record))
				here.SetClock(func() time.Time { return now.Add(2 * time.Hour) })
				require.NoError(t, here.RekeyAddresses(ctx, func(string) string { return key }))

				got, ok := here.Get(ctx, first.Key())
				assert.Equal(t, tc.want != "", ok)
				assert.Equal(t, tc.want, got.Decision.ReviewState)
				_, ok = here.Get(ctx, record.Key())
				assert.False(t, ok, "nothing stays under the path")
			})
		}
	}
}

// An entry that cannot be read is an error, and the record under the path stays.
func TestRekeyAddresses_AnEntryThatCannotBeRead(t *testing.T) {
	const path = "docs/intro.md"
	key := reconcile.DocumentKeyFor(path)
	shared := newSharedProject(t)
	w := shared.checkout("here")
	held, record := unit("u1", key, "Alpha"), unit("u1", path, "Alpha")
	held.Updated, record.Updated = "2026-12-01T10:00:00Z", "2026-12-02T10:00:00Z"
	for _, u := range []state.UnitState{held, record} {
		require.NoError(t, w.Put(t.Context(), u))
	}
	_, err := shared.db.ExecContext(t.Context(), `UPDATE unit_decision SET payload = '{' WHERE scope = ?`, key)
	require.NoError(t, err)
	require.Error(t, w.RekeyAddresses(t.Context(), func(string) string { return key }))
	_, ok := w.Get(t.Context(), record.Key())
	assert.True(t, ok)
}

// A row under the key whose entry the ledger no longer has keeps nothing away.
func TestRekeyAddresses_AMissingEntry(t *testing.T) {
	const path = "docs/intro.md"
	key := reconcile.DocumentKeyFor(path)
	shared := newSharedProject(t)
	w := shared.checkout("here")
	held, record := unit("u1", key, "Alpha"), unit("u1", path, "Alpha")
	held.Updated, record.Updated = "2026-12-02T10:00:00Z", "2026-12-01T10:00:00Z"
	record.Decision.ReviewState = "rejected"
	for _, u := range []state.UnitState{held, record} {
		require.NoError(t, w.Put(t.Context(), u))
	}
	_, err := shared.db.ExecContext(t.Context(), `DELETE FROM unit_decision WHERE scope = ?`, key)
	require.NoError(t, err)
	require.NoError(t, w.RekeyAddresses(t.Context(), func(string) string { return key }))
	got, ok := w.Get(t.Context(), held.Key())
	require.True(t, ok)
	assert.Equal(t, "rejected", got.Decision.ReviewState)
}

// The withdrawal stands beside the decision on an equal text, which has the key.
func TestRekeyAddresses_AWithdrawalBesideAnotherText(t *testing.T) {
	const path = "docs/intro.md"
	key := reconcile.DocumentKeyFor(path)
	for name, shared := range ledgers(t) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			doc := document(texts("Open", "Åpen"), texts("Open", "Åpen"))
			made := func(scope, verdict, by, when string) state.UnitState {
				u := at(decided(doc, 1, verdict), verdict, when)
				u.Scope, u.Decision.By = scope, by
				return u
			}
			other, here, there := shared.checkout("other"), shared.checkout("here"), shared.checkout("there")
			require.NoError(t, other.Put(ctx, made(key, "rejected", "bo", "2026-03-01T10:00:00Z")))
			require.NoError(t, here.NoteEqualTexts(ctx, key, model.Variant("nb"), doc))
			approval := made(key, "approved", "ada", "2026-03-02T10:00:00Z")
			require.NoError(t, here.Put(ctx, approval))
			require.NoError(t, here.Commit(ctx))
			lines, err := state.ReadCommitted(shared.committed("here"))
			require.NoError(t, err)
			require.NoError(t, state.WriteCommitted(shared.committed("there"), lines))
			require.NoError(t, there.Import(ctx))
			got, _ := there.Get(ctx, approval.Key())
			require.Equal(t, "approved", got.Decision.ReviewState)
			require.NoError(t, here.Delete(ctx, approval.Key()))

			require.NoError(t, there.Put(ctx, made(path, "approved", "ada", "2026-03-01T09:00:00Z")))
			require.NoError(t, there.RekeyAddresses(ctx, func(string) string { return key }))
			got, _ = there.Get(ctx, approval.Key())
			assert.Empty(t, got.Decision.ReviewState)
			got, _ = other.Get(ctx, approval.Key())
			assert.Equal(t, "rejected", got.Decision.ReviewState)
		})
	}
}
