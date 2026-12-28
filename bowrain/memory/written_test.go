package memory

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	fw "github.com/neokapi/neokapi/memory"
)

// Every write that changes what the recycle pass finds stamps an entry of the
// workspace with its transaction. An origin added alone changes nothing the
// pass finds, and neither does a read.
func TestWrittenXid_MovesWithWhatTheRecyclePassFinds(t *testing.T) {
	db := pgtest.NewTestDB(t)
	key := storekeytest.Key(t, "ws-written")
	tm, err := NewPostgresStoreFromDB(db, key)
	require.NoError(t, err)
	<-tm.cosmeticFilled
	ctx := t.Context()

	last := int64(0)
	stamped := func() bool {
		t.Helper()
		var now int64
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(written_xid::text::bigint), 0) FROM tm_entries WHERE workspace_id = 'ws-written'`).Scan(&now))
		moved := now > last
		last = now
		return moved
	}
	reopen := func() {
		t.Helper()
		opened, err := NewPostgresStoreFromDB(db, key)
		require.NoError(t, err)
		<-opened.cosmeticFilled
	}

	require.NoError(t, tm.Add(ctx, pair("e1", "Hello", "Hei")))
	assert.True(t, stamped(), "an entry is added")
	require.NoError(t, tm.Add(ctx, pair("e1", "Hello", "Hallo")))
	assert.True(t, stamped(), "an entry is written again")
	added, err := tm.AddIfAbsent(ctx, pair("e2", "Goodbye", "Ha det"))
	require.NoError(t, err)
	require.True(t, added)
	assert.True(t, stamped(), "an entry is added where there was none")
	_, err = tm.Update(ctx, pair("e1", "Hello", "Heisann"), revisionOf(t, tm, "e1"), fw.Origin{Key: "alice"})
	require.NoError(t, err)
	assert.True(t, stamped(), "a person edits an entry")

	_, err = tm.AddOrigin(ctx, "e1", fw.Origin{Source: "approval", Key: "u1"}, nil)
	require.NoError(t, err)
	assert.False(t, stamped(), "an origin is added")
	reopen()
	assert.False(t, stamped(), "a store opens that has every key")

	// The key of a variant is a part of what the pass finds, and is filled
	// after the entry was written.
	_, err = db.ExecContext(ctx, `UPDATE tm_variants SET cosmetic_key = NULL WHERE workspace_id = 'ws-written' AND entry_id = 'e2'`)
	require.NoError(t, err)
	reopen()
	assert.True(t, stamped(), "a cosmetic key is filled")
}
