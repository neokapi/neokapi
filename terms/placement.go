package terms

import (
	"maps"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Placement is a term decision with where and when it holds.
type Placement struct {
	Decision
	// Profile and Coordinates are the point a concept the decision opens holds
	// at. A term that joins a concept keeps that concept's point, unless Move
	// is set.
	Profile     string
	Coordinates map[string]string
	// Move moves the concept the term joins to Profile and Coordinates.
	Move bool
	// AllProfiles makes the concept the term joins hold under every profile.
	AllProfiles bool
	// Validity bounds the term's lifetime. Nil leaves what the term has.
	Validity *graph.Validity
}

// Place lands a placed decision in the concept set (UpsertDecision). It
// returns the indexes of the concepts that changed, in the order to write
// them, and none for a decision the set already holds.
func Place(concepts []termtypes.Concept, p Placement) (out []termtypes.Concept, changed []int) {
	held := len(concepts)
	concepts, target, left, moved := UpsertDecision(concepts, p.Decision)
	c := &concepts[target]
	if p.AllProfiles && target < held && c.Profile() != "" {
		c.Unscope()
		moved = true
	}
	if p.Move && target < held && !sameScope(*c, p.Profile, p.Coordinates) {
		c.ScopeToPoint(p.Profile, p.Coordinates)
		moved = true
	}
	if p.Validity != nil {
		if i := TermIndex(c, p.Text, model.NormalizeLocale(p.Locale)); i >= 0 && !sameValidity(c.Terms[i].Validity, p.Validity) {
			v := *p.Validity
			c.Terms[i].Validity = &v
			moved = true
		}
	}
	if !moved {
		return concepts, nil
	}
	// A term that moved out of a concept keeps the point it held at.
	if target >= held && left < 0 {
		c.ScopeToPoint(p.Profile, p.Coordinates)
	}
	if left >= 0 {
		changed = append(changed, left)
	}
	return concepts, append(changed, target)
}

// sameScope reports whether a concept holds at exactly this profile and these
// coordinates.
func sameScope(c termtypes.Concept, profile string, coordinates map[string]string) bool {
	return c.Profile() == profile && maps.Equal(c.Coordinates(), coordinates)
}
