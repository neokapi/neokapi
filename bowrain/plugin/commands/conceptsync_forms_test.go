package commands

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/terms/termtypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A local edit that only declares forms is an ordinary change the push sends
// up, and a term whose forms match its baseline is not a change at all.
func TestOrdinaryChanges_SeeFormsEdits(t *testing.T) {
	pulled := termtypes.Concept{
		ID:     "alert",
		Domain: "ui",
		Terms:  []termtypes.Term{{Text: "varsel", Locale: "nb", Status: model.TermApproved}},
	}
	base := buildBaseline([]termtypes.Concept{pulled}, nil).Concepts["alert"]
	assert.Empty(t, ordinary(t, pulled, base, pulled.Terms))

	edited := pulled
	edited.Terms = []termtypes.Term{{Text: "varsel", Locale: "nb", Status: model.TermApproved, Forms: []string{"varsler"}}}
	assert.Len(t, ordinary(t, edited, base, edited.Terms), 1)

	rebased := buildBaseline([]termtypes.Concept{edited}, nil).Concepts["alert"]
	assert.Empty(t, ordinary(t, edited, rebased, edited.Terms), "forms survive the baseline snapshot")
	assert.Equal(t, []string{"varsler"}, baselineTermToTerm(rebased.Terms[0]).Forms)
	assert.Equal(t, []string{"varsler"}, venue.TermInfos(edited.Terms)[0].Forms)
}

func ordinary(t *testing.T, local termtypes.Concept, base bproject.BaselineConcept, terms []termtypes.Term) []venue.FieldChange {
	t.Helper()
	changes, err := ordinaryChanges(local, base, terms)
	require.NoError(t, err)
	return changes
}
