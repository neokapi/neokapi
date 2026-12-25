package reconcile_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/reconcile"
)

// A block of a translated file pairs by the strongest name it shares with a
// block of the source, and by its place only where the caller allows it and
// both files hold as many blocks.
func TestPlace(t *testing.T) {
	const lost = reconcile.Lost
	tests := []struct {
		name         string
		source, file reconcile.Named
		positional   bool
		want         []int
	}{
		{"keys", reconcile.Named{Keys: []string{"a", "b"}}, reconcile.Named{Keys: []string{"b", "c", "a"}}, true, []int{1, lost, 0}},
		{"a key that repeats", reconcile.Named{Keys: []string{"a", "a", "b"}}, reconcile.Named{Keys: []string{"a", "b"}}, false, []int{0, 2}},
		{
			"addresses", reconcile.Named{Keys: []string{"boats/p", "crew/p"}, Addresses: []string{"h/p", "h#2/p"}},
			reconcile.Named{Keys: []string{"mannskap/p"}, Addresses: []string{"h#2/p"}}, true, []int{1},
		},
		{
			"keys below the language", reconcile.Named{Keys: []string{"en.a", "en.b"}, Locale: "en"},
			reconcile.Named{Keys: []string{"nb.b"}, Locale: "nb"}, false, []int{1},
		},
		{
			"a root that names no language", reconcile.Named{Keys: []string{"menu.a", "menu.b"}, Locale: "en"},
			reconcile.Named{Keys: []string{"nb.b"}, Locale: "nb"}, false, []int{lost},
		},
		{"the place", reconcile.Named{Keys: []string{"a", "b"}}, reconcile.Named{Keys: []string{"a", "c"}}, true, []int{0, 1}},
		{"the place of another block's key", reconcile.Named{Keys: []string{"a", "b"}}, reconcile.Named{Keys: []string{"b", "c"}}, true, []int{1, lost}},
		{"no place in a file of another length", reconcile.Named{Keys: []string{"a", "b", "d"}}, reconcile.Named{Keys: []string{"a", "c"}}, true, []int{0, lost}},
		{"no place for a format with keys", reconcile.Named{Keys: []string{"a", "b"}}, reconcile.Named{Keys: []string{"a", "c"}}, false, []int{0, lost}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, reconcile.Place(tc.source, tc.file, tc.positional))
		})
	}
}
