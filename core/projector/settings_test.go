package projector_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A setting written through the projector is an operation, reads back from the
// store, folds out of the log, and survives a rebuild; a removal does too.
func TestSettingsAreAProjectionOfTheLog(t *testing.T) {
	p, ws, db := open(t)
	ctx := t.Context()

	require.NoError(t, p.Settings().Put(ctx, "saved-filters", `["a"]`))
	require.NoError(t, p.Settings().Write(ctx, map[string]string{"pinned.x": "{}", "pinned.y": "{}"}, nil))
	require.NoError(t, p.Settings().Delete(ctx, "pinned.y", "never-written"))

	ops, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: projector.KindSettings})
	require.NoError(t, err)
	assert.Len(t, ops, 3, "one operation per write")

	want := map[string]string{"saved-filters": `["a"]`, "pinned.x": "{}"}
	check := func() {
		t.Helper()
		got, err := db.Settings(ctx, "")
		require.NoError(t, err)
		assert.Equal(t, want, got)
		v, ok, err := db.Setting(ctx, "saved-filters")
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, `["a"]`, v)
	}
	check()
	_, err = p.Rebuild(ctx)
	require.NoError(t, err)
	check()

	folded, err := projector.SettingsAsOf(ctx, ws, key, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, want, folded)
	pinned, err := db.Settings(ctx, "pinned.")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"pinned.x": "{}"}, pinned)
}

// The operation a writer outside the checkout records carries what the
// checkout's own write records, and the checkout applies it.
func TestSettingsWriteCarriesWhatACheckoutRecords(t *testing.T) {
	p, ws, db := open(t)
	ctx := t.Context()
	require.NoError(t, p.Settings().Write(ctx, map[string]string{"a": "1"}, []string{"b"}))
	ops, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: projector.KindSettings})
	require.NoError(t, err)
	require.Len(t, ops, 1)
	op, err := projector.SettingsWrite(key, ops[0].At, projector.Origin{}, map[string]string{"a": "1"}, []string{"b"})
	require.NoError(t, err)
	// The checkout's log records who appended it beside what it writes.
	op, err = projector.Attribute(op, testPerson)
	require.NoError(t, err)
	assert.JSONEq(t, string(ops[0].Payload), string(op.Payload))

	outside, err := projector.SettingsWrite(key, time.Now(), projector.Origin{By: "server"}, map[string]string{"c": "3"}, []string{"a"})
	require.NoError(t, err)
	_, err = ws.Record(ctx, outside)
	require.NoError(t, err)
	require.NoError(t, p.CatchUp(ctx))
	got, err := db.Settings(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"c": "3"}, got)
}

// SettingNames reads what an operation writes; SettingsFirstWritten names the
// operation that created each setting as it stands, counting from its last
// removal.
func TestSettingNamesAndFirstWrites(t *testing.T) {
	p, ws, _ := open(t)
	ctx := t.Context()
	require.NoError(t, p.Settings().Put(ctx, "pinned.a", "1"))
	require.NoError(t, p.Settings().Write(ctx, map[string]string{"pinned.a": "2", "pinned.b": "1"}, []string{"gone"}))
	require.NoError(t, p.Settings().Delete(ctx, "pinned.b"))
	require.NoError(t, p.Settings().Put(ctx, "pinned.b", "again"))

	ops, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: projector.KindSettings})
	require.NoError(t, err)
	require.Len(t, ops, 4)
	workspace.SortOps(ops)
	names, err := projector.SettingNames(ctx, ws, ops[1])
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"pinned.a", "pinned.b", "gone"}, names)

	first, err := projector.SettingsFirstWritten(ctx, ws, key)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"pinned.a": ops[0].ID, "pinned.b": ops[3].ID}, first)
}

func TestSettingsWriteRefusesAnEmptyChange(t *testing.T) {
	_, err := projector.SettingsWrite(key, time.Now(), projector.Origin{}, nil, nil)
	require.Error(t, err)
	_, err = projector.SettingsWrite(key, time.Now(), projector.Origin{}, map[string]string{"": "x"}, nil)
	require.Error(t, err)
}
