package admission

import (
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// ofConcept is the rules c puts in force in project p.
func ofConcept(t *testing.T, c termtypes.Concept) InForce {
	t.Helper()
	out := InForce{}
	require.NoError(t, out.addConcept(WorkspaceConcept{Concept: c, Projects: []string{"p"}}))
	return out
}

// A push and a direct edit ask the same of a concept that holds a rule: whether
// the rule is another one afterwards. Each field of a concept is either part of
// its rules or ordinary, one that a later version adds included.
func TestInForce_EveryFieldOfAConcept(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	forbidden := []termtypes.Term{{Text: "utilise", Locale: "en", Status: model.TermForbidden}}
	// changes are the other values of a field, each with whether it changes a
	// rule. The id and the terms are the rule's own.
	changes := map[string]map[string]struct {
		edit    func(*termtypes.Concept)
		governs bool
	}{
		"ID":             nil,
		"Terms":          nil,
		"ProjectID":      {"": {func(c *termtypes.Concept) { c.ProjectID = "p2" }, false}},
		"Domain":         {"": {func(c *termtypes.Concept) { c.Domain = "signals" }, false}},
		"Definition":     {"": {func(c *termtypes.Concept) { c.Definition = "to use" }, false}},
		"Source":         {"": {func(c *termtypes.Concept) { c.Source = "other" }, false}},
		"CreatedAt":      {"": {func(c *termtypes.Concept) { c.CreatedAt = at }, false}},
		"UpdatedAt":      {"": {func(c *termtypes.Concept) { c.UpdatedAt = at }, false}},
		"Advisory":       {"": {func(c *termtypes.Concept) { c.Advisory = true }, true}},
		"DoNotTranslate": {"": {func(c *termtypes.Concept) { c.DoNotTranslate = !c.DoNotTranslate }, true}},
		"Properties": {
			"a brand":        {func(c *termtypes.Concept) { c.ScopeToPoint("", map[string]string{"brand": "acme"}) }, true},
			"a profile":      {func(c *termtypes.Concept) { c.ScopeToProfile("harbour") }, true},
			"a kind of text": {func(c *termtypes.Concept) { c.SetTextScope("prose") }, true},
			"another one":    {func(c *termtypes.Concept) { c.Properties = map[string]string{"owner": "ada"} }, false},
		},
	}
	var names []string
	for field := range reflect.TypeFor[termtypes.Concept]().Fields() {
		names = append(names, field.Name)
	}
	require.ElementsMatch(t, names, slices.Collect(maps.Keys(changes)), "say of each field whether it is part of a rule")

	for held, c := range map[string]termtypes.Concept{
		"a word to avoid":     {ID: "c", Terms: forbidden},
		"a name that is kept": {ID: "c", DoNotTranslate: true, Terms: []termtypes.Term{{Text: "Quay", Locale: "en", Status: model.TermApproved}}},
	} {
		for field, others := range changes {
			for value, change := range others {
				t.Run(held+"/"+field+" "+value, func(t *testing.T) {
					next := c
					change.edit(&next)
					for _, way := range [][2]termtypes.Concept{{c, next}, {next, c}} {
						assert.Equal(t, change.governs, len(Differ(ofConcept(t, way[0]), ofConcept(t, way[1]))) > 0, "a push")
						assert.Equal(t, change.governs, terms.GovernedEdit(way[0], way[1]) != "", "a direct edit")
					}
				})
			}
		}
	}

	ordinary := termtypes.Concept{ID: "c", Terms: []termtypes.Term{{Text: "use", Locale: "en", Status: model.TermApproved}}}
	moved := ordinary
	moved.ScopeToPoint("", map[string]string{"brand": "acme"})
	assert.Empty(t, Differ(ofConcept(t, ordinary), ofConcept(t, moved)), "a word in use governs nothing")
	assert.Empty(t, terms.GovernedEdit(ordinary, moved))
}
