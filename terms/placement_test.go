package terms_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A decision opens a concept at its point. A term that joins a concept keeps
// the concept's, unless the decision moves it, and what the set holds already
// changes nothing.
func TestPlace(t *testing.T) {
	acme, globex := map[string]string{"brand": "acme"}, map[string]string{"brand": "globex"}
	year := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	held := func() []termtypes.Concept {
		c := termtypes.Concept{ID: "use", Terms: []termtypes.Term{{Text: "use", Locale: "en", Status: model.TermPreferred}}}
		c.ScopeToPoint("docs", acme)
		return []termtypes.Concept{c}
	}
	avoid := func(word string) terms.Decision {
		return terms.Decision{Text: word, Locale: "en", Status: model.TermForbidden, Replacement: "use"}
	}
	for _, tt := range []struct {
		name string
		from []termtypes.Concept
		p    terms.Placement
		// changed are the concepts written, and the rest is the last of them.
		changed     []int
		profile     string
		coordinates map[string]string
		validity    *graph.Validity
	}{
		{name: "a word nobody holds opens a concept at the point", p: terms.Placement{Decision: avoid("utilise"), Profile: "docs", Coordinates: globex},
			changed: []int{0}, profile: "docs", coordinates: globex},
		{name: "a word beside one that is held keeps the point of that", from: held(), p: terms.Placement{Decision: avoid("utilise"), Coordinates: globex},
			changed: []int{0}, profile: "docs", coordinates: acme},
		{name: "a decision that moves takes the concept along", from: held(), p: terms.Placement{Decision: avoid("utilise"), Coordinates: globex, Move: true},
			changed: []int{0}, coordinates: globex},
		{name: "a rule for every profile", from: held(), p: terms.Placement{Decision: avoid("utilise"), AllProfiles: true},
			changed: []int{0}},
		{name: "a rule with an end", from: held(), p: terms.Placement{Decision: avoid("utilise"), Validity: &graph.Validity{ValidTo: &year}},
			changed: []int{0}, profile: "docs", coordinates: acme, validity: &graph.Validity{ValidTo: &year}},
		{name: "what is held changes nothing", from: held(), p: terms.Placement{Decision: terms.Decision{Text: "use", Locale: "en", Status: model.TermPreferred}, Coordinates: globex}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, changed := terms.Place(tt.from, tt.p)
			assert.Equal(t, tt.changed, changed)
			if len(changed) == 0 {
				return
			}
			c := out[changed[len(changed)-1]]
			assert.Equal(t, tt.profile, c.Profile())
			assert.Equal(t, tt.coordinates, c.Coordinates())
			i := terms.TermIndex(&c, "utilise", "en")
			if assert.GreaterOrEqual(t, i, 0) {
				assert.Equal(t, tt.validity, c.Terms[i].Validity)
			}
			_, again := terms.Place(out, tt.p)
			assert.Empty(t, again, "the same decision a second time")
		})
	}
}
