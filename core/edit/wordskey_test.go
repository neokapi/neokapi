package edit_test

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/edit"
	"github.com/stretchr/testify/assert"
)

// WordsKey is the collected Words joined by spaces, and two texts share a key
// exactly when Classify finds no substantive change between them.
func TestWordsKeyMatchesTheClassifier(t *testing.T) {
	t.Parallel()
	pieces := []string{"Get", "get", "GET", "started", "set", "up", "-", "—", "'", "’", " ", "  ", ".", ",", "!",
		"“", "”", "\"", "é", "é", "Ünïcode", "42", "x", "not", "able", "notable", "\t", "\n"}
	r := rand.New(rand.NewPCG(1, 2))
	text := func() string {
		var b strings.Builder
		for range r.IntN(7) {
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
		return b.String()
	}
	for range 20000 {
		a, b := text(), text()
		assert.Equal(t, strings.Join(slices.Collect(edit.Words(a)), " "), edit.WordsKey(a), "%q", a)
		assert.Equal(t, edit.Classify(a, b) != edit.Substantive, edit.WordsKey(a) == edit.WordsKey(b), "%q / %q", a, b)
	}
}
