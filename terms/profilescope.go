package terms

import (
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/graph"
)

// AtProfile keeps the concepts that hold where a profile governs: the ones
// scoped to no profile, and the ones scoped to that profile. An empty profile
// is the project's default point, where only unscoped concepts hold.
func AtProfile(concepts []termtypes.Concept, profile string) []termtypes.Concept {
	out := make([]termtypes.Concept, 0, len(concepts))
	for _, c := range concepts {
		if p := c.Profile(); p == "" || p == profile {
			out = append(out, c)
		}
	}
	return out
}

// AtPoint keeps the concepts that hold at a point: the ones AtProfile keeps
// for the profile governing there, less the ones scoped to coordinates the
// point does not sit at. Every axis a concept names must have the same value
// at the point; an axis it leaves out is one it holds across.
func AtPoint(concepts []termtypes.Concept, profile string, coordinates map[string]string) []termtypes.Concept {
	return AtPointIn(concepts, profile, coordinates, axis.Space{})
}

// AtPointIn is AtPoint reading each axis the way a project's axis space types
// it: the point's value must sit within the concept's (axis.Space.Contains),
// so a concept scoped to a market of nordics holds at no. An axis the space
// does not type compares by equality.
func AtPointIn(concepts []termtypes.Concept, profile string, coordinates map[string]string, space axis.Space) []termtypes.Concept {
	out := make([]termtypes.Concept, 0, len(concepts))
	for _, c := range AtProfile(concepts, profile) {
		if coversPoint(space, c.Coordinates(), coordinates) {
			out = append(out, c)
		}
	}
	return out
}

// InForceAt keeps, of each concept, the terms whose validity window holds at
// an instant, and drops a concept none of whose terms do. A term past its
// valid_to stops answering, as a profile outside its window stops governing.
// The zero instant keeps everything.
func InForceAt(concepts []termtypes.Concept, at time.Time) []termtypes.Concept {
	if at.IsZero() {
		return concepts
	}
	scope := graph.ScopeAt(at)
	out := make([]termtypes.Concept, 0, len(concepts))
	for _, c := range concepts {
		held := c.Terms[:0:0]
		for _, t := range c.Terms {
			if t.Validity.Matches(scope) {
				held = append(held, t)
			}
		}
		if len(held) == 0 && len(c.Terms) > 0 {
			continue
		}
		if len(held) != len(c.Terms) {
			c.Terms = held
		}
		out = append(out, c)
	}
	return out
}

// coversPoint reports whether a scope's coordinates all hold at a point.
func coversPoint(space axis.Space, scope, point map[string]string) bool {
	for name, want := range scope {
		got := point[name]
		if got == want {
			continue
		}
		if got == "" || !space.Contains(name, want, got) {
			return false
		}
	}
	return true
}
