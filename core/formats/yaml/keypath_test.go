package yaml

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// matchesByDefinition is the meaning of a key path pattern, written as the
// definition reads: `**` stands for any number of segments, `*` for one.
func matchesByDefinition(pat, path []string) bool {
	switch {
	case len(pat) == 0:
		return len(path) == 0
	case pat[0] == "**":
		return matchesByDefinition(pat[1:], path) || len(path) > 0 && matchesByDefinition(pat, path[1:])
	case len(path) == 0:
		return false
	}
	return (pat[0] == "*" || pat[0] == path[0]) && matchesByDefinition(pat[1:], path[1:])
}

func TestMatchGlobPath(t *testing.T) {
	// Every pattern and path of up to four segments.
	sequences := func(of ...string) [][]string {
		out := [][]string{nil}
		for start, n := 0, 0; n < 4; n++ {
			end := len(out)
			for _, prefix := range out[start:end] {
				for _, s := range of {
					out = append(out, append(slices.Clone(prefix), s))
				}
			}
			start = end
		}
		return out[1:]
	}
	for _, pat := range sequences("a", "b", "*", "**") {
		for _, path := range sequences("a", "b") {
			if want, got := matchesByDefinition(pat, path), matchGlobPath(strings.Join(pat, "."), strings.Join(path, ".")); want != got {
				t.Fatalf("pattern %q, path %q: got %v, want %v", strings.Join(pat, "."), strings.Join(path, "."), got, want)
			}
		}
	}
}

// The time a match takes does not multiply with each `**` of the pattern.
func TestMatchGlobPath_ManyStars(t *testing.T) {
	deep := strings.Repeat("a.", 2000) + "text"
	assert.False(t, matchGlobPath(strings.Repeat("**.a.", 200)+"none", deep))
	assert.True(t, matchGlobPath(strings.Repeat("**.a.", 200)+"**.text", deep))
}
