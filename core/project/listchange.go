package project

import (
	"cmp"
	"slices"
)

// ListChange is what a list somebody else changed gained and lost, for a
// kapi.yaml two people edit at once: each may add a target language of their
// own, and both belong in the file.
type ListChange struct {
	// Added and Removed are the entries the change brought and took, in the
	// order of the list that has them.
	Added, Removed []string
	// Order is the changed list when the change only put the same entries in
	// another order.
	Order []string
}

// ListChangeOf returns what turned the list was into now. Both hold each
// entry once.
func ListChangeOf(was, now []string) ListChange {
	c := ListChange{Added: without(now, was), Removed: without(was, now)}
	if len(c.Added) == 0 && len(c.Removed) == 0 && !slices.Equal(was, now) {
		c.Order = slices.Clone(now)
	}
	return c
}

// Missing returns the part of c that mine does not hold: an entry c added that
// is not in mine, one c removed that still is, and the order of c when mine
// has the entries they share in another.
func (c ListChange) Missing(mine []string) ListChange {
	out := ListChange{Added: without(c.Added, mine), Removed: shared(c.Removed, mine)}
	if !slices.Equal(shared(mine, c.Order), shared(c.Order, mine)) {
		out.Order = c.Order
	}
	return out
}

// Empty reports that nothing changed.
func (c ListChange) Empty() bool {
	return len(c.Added) == 0 && len(c.Removed) == 0 && len(c.Order) == 0
}

// Apply returns mine with c in it. Entries that only mine has stay where they
// are, and entries c added stand at the end.
func (c ListChange) Apply(mine []string) []string {
	out := append(without(mine, c.Removed), without(c.Added, mine)...)
	if len(c.Order) == 0 {
		return out
	}
	places := shared(out, c.Order)
	slices.SortFunc(places, func(a, b string) int {
		return cmp.Compare(slices.Index(c.Order, a), slices.Index(c.Order, b))
	})
	for i, v := range out {
		if slices.Contains(c.Order, v) {
			out[i], places = places[0], places[1:]
		}
	}
	return out
}

// without returns the entries of list that are not in other.
func without(list, other []string) []string {
	return keep(list, func(v string) bool { return !slices.Contains(other, v) })
}

// shared returns the entries of list that are in other.
func shared(list, other []string) []string {
	return keep(list, func(v string) bool { return slices.Contains(other, v) })
}

// keep returns the entries of list that want answers for, nil for none.
func keep(list []string, want func(string) bool) []string {
	var out []string
	for _, v := range list {
		if want(v) {
			out = append(out, v)
		}
	}
	return out
}
