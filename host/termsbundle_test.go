package host

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Two bundles name different concepts c1 and relate it to another one. Both concepts and
// both relations are in the store after the import of the second.
func TestAddKTBFile_TwoBundlesWithOneID(t *testing.T) {
	bundle := func(first, second string) *bytes.Buffer {
		tb := terms.NewInMemoryStore()
		for id, text := range map[string]string{"c1": first, second: second} {
			require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: id, Terms: []termtypes.Term{{Text: text, Locale: "en", Status: model.TermApproved}}}))
		}
		require.NoError(t, tb.AddRelation(t.Context(), termtypes.ConceptRelation{ID: "r-" + first, SourceID: "c1", TargetID: second, RelationType: graph.LabelRelated}))
		var out bytes.Buffer
		require.NoError(t, ExportKTB(t.Context(), tb, &out))
		return &out
	}
	tb := terms.NewInMemoryStore()
	for _, file := range []*bytes.Buffer{bundle("pier", "mooring"), bundle("buoy", "channel")} {
		_, err := AddKTBFile(t.Context(), tb, file)
		require.NoError(t, err)
	}
	relations, err := tb.ListRelations(t.Context(), nil)
	require.NoError(t, err)
	got := map[string]string{}
	for _, r := range relations {
		c, ok, err := tb.GetConcept(t.Context(), r.SourceID)
		require.NoError(t, err)
		require.True(t, ok)
		got[c.Terms[0].Text] = r.TargetID
	}
	assert.Equal(t, map[string]string{"pier": "mooring", "buoy": "channel"}, got)
}
