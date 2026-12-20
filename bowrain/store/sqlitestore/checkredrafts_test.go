package sqlitestore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// The ledger keeps one row per translation and source revision: recording a
// row again replaces it, recording one of another source revision removes the
// old one, an item name lists that item's rows, and one project's rows never
// show in another.
func TestCheckRedrafts_SQLite(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	other := createTestProject(t, s)

	drafted := platstore.CheckRedraft{
		ItemName: "en.json", Unit: "greeting", Variant: "nb", Basis: "s1",
		State: platstore.CheckRedraftDrafted, Check: "the placeholder check", Message: "{name} is missing",
	}
	require.NoError(t, s.RecordCheckRedrafts(ctx, p.ID, "main", []platstore.CheckRedraft{drafted}))
	got, err := s.ListCheckRedrafts(ctx, p.ID, "main", "")
	require.NoError(t, err)
	assert.Equal(t, []platstore.CheckRedraft{drafted}, got)

	held := drafted
	held.State, held.Message = platstore.CheckRedraftHeld, "{name} is still missing"
	require.NoError(t, s.RecordCheckRedrafts(ctx, p.ID, "main", []platstore.CheckRedraft{held}))
	got, err = s.ListCheckRedrafts(ctx, p.ID, "main", "")
	require.NoError(t, err)
	assert.Equal(t, []platstore.CheckRedraft{held}, got, "the same translation and source revision has one row")

	changed := drafted
	changed.Basis = "s2"
	require.NoError(t, s.RecordCheckRedrafts(ctx, p.ID, "main", []platstore.CheckRedraft{changed}))
	got, err = s.ListCheckRedrafts(ctx, p.ID, "main", "")
	require.NoError(t, err)
	assert.Equal(t, []platstore.CheckRedraft{changed}, got, "a changed source removes the row of the old one")

	another := changed
	another.ItemName = "fr.json"
	require.NoError(t, s.RecordCheckRedrafts(ctx, p.ID, "main", []platstore.CheckRedraft{another}))
	got, err = s.ListCheckRedrafts(ctx, p.ID, "main", "en.json")
	require.NoError(t, err)
	assert.Equal(t, []platstore.CheckRedraft{changed}, got, "an item name lists that item's rows")

	got, err = s.ListCheckRedrafts(ctx, other.ID, "main", "")
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = s.ListCheckRedrafts(ctx, p.ID, "feature", "")
	require.NoError(t, err)
	assert.Empty(t, got)
}
