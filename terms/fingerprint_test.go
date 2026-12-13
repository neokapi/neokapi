package terms_test

import (
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
)

// The fingerprint moves with what a term matches and how it stands, and with
// nothing else.
func TestSQLiteTerms_Fingerprint(t *testing.T) {
	ctx := t.Context()
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	defer tb.Close()

	sum := func() string {
		t.Helper()
		fp, err := tb.Fingerprint(ctx)
		require.NoError(t, err)
		return fp
	}
	empty := sum()

	concept := termtypes.Concept{ID: "c1", Definition: "a store", Terms: []termtypes.Term{
		{Text: "content memory", Locale: "en", Status: model.TermApproved},
	}}
	require.NoError(t, tb.AddConcept(ctx, concept))
	added := sum()
	assert.NotEqual(t, empty, added, "a new term changes it")

	require.NoError(t, tb.AddConcept(ctx, concept))
	assert.Equal(t, added, sum(), "putting the same concept again leaves it")

	concept.Definition = "the store of reused pairs"
	require.NoError(t, tb.AddConcept(ctx, concept))
	assert.Equal(t, added, sum(), "a definition matches no text")

	concept.Terms[0].Status = model.TermDeprecated
	require.NoError(t, tb.AddConcept(ctx, concept))
	assert.NotEqual(t, added, sum(), "a term's standing is part of it")

	require.NoError(t, tb.DeleteConcept(ctx, "c1"))
	assert.Equal(t, empty, sum(), "removing the term restores the empty store's")
}
