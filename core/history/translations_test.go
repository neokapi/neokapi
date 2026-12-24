package history_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/history"
)

// What each block of one edition was last made from. A change that names no
// source is no translation, and one that removed the edition leaves none.
func TestTranslationsNameTheSourceOfEachBlock(t *testing.T) {
	ctx := t.Context()
	s := openStore(t)
	at := time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC)
	row := func(op, doc, block, edition, after, basis string) history.Row {
		return history.Row{Op: op, Address: "a-" + op + doc, Doc: doc, Block: block, Edition: edition, Before: "absent",
			After: after, Basis: basis, ContentHash: "h:" + basis, Actor: "tool", At: at}
	}
	require.NoError(t, s.Put(ctx, []history.Row{
		row("op-1", "d-1", "p", "fr", "r:1", "s:1"), row("op-1", "d-1", "q", "fr", "r:2", "s:2"),
		row("op-1", "d-1", "u", "fr", "r:3", "s:3"), row("op-1", "d-1", "v", "fr", "r:4", ""),
	}))
	require.NoError(t, s.Put(ctx, []history.Row{row("op-2", "d-1", "p", "fr", "r:5", "s:5"), row("op-2", "d-1", "u", "fr", "absent", "s:3")}))
	require.NoError(t, s.Put(ctx, []history.Row{row("op-3", "d-1", "p", "de", "r:6", "s:6")}))
	require.NoError(t, s.Put(ctx, []history.Row{row("op-4", "d-2", "p", "fr", "r:7", "s:7")}))

	got, err := s.Translations(ctx, "d-1", "fr")
	require.NoError(t, err)
	assert.ElementsMatch(t, []history.Translation{
		{Block: "p", Revision: "r:5", Basis: "s:5", ContentHash: "h:s:5"},
		{Block: "q", Revision: "r:2", Basis: "s:2", ContentHash: "h:s:2"},
	}, got)

	got, err = s.Translations(ctx, "d-1", "ja")
	require.NoError(t, err)
	assert.Empty(t, got)
}
