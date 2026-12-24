package memory_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/memory/memorytest"
)

// A bulk load writes entries through statements of its own, and an origin keeps
// everything it records there too.
func TestBulkAddKeepsEverythingAnOriginRecords(t *testing.T) {
	tm, err := memory.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = tm.Close() })
	full := memorytest.FullOrigin(t)
	require.NoError(t, tm.BulkAddWithStream(t.Context(), []memory.Entry{{
		ID: "e", HintSrcLang: "en", Origins: []memory.Origin{full},
		Variants: map[model.LocaleID][]model.Run{"en": {model.TextR("Save")}, "nb": {model.TextR("Lagre")}},
	}}, ""))
	got, ok, err := tm.GetEntry(t.Context(), "e")
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, got.Origins, 1)
	got.Origins[0].AddedAt = got.Origins[0].AddedAt.UTC()
	assert.Equal(t, full, got.Origins[0])
}
