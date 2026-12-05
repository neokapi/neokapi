package edit_test

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/edit"
	"github.com/stretchr/testify/assert"
)

// Two texts share a WordsKey exactly when Classify finds no substantive change
// between them, over random texts built from words, punctuation and
// placeholders.
func TestWordsKeyMatchesTheClassifier(t *testing.T) {
	t.Parallel()
	pieces := []string{"Get", "get", "GET", "started", "set", "up", "-", "—", "'", "’", " ", "  ", ".", ",", "!",
		"“", "”", "\"", "é", "é", "Ünïcode", "42", "x", "not", "able", "notable", "\t", "\n",
		"{{name}}", "{{ name }}", "{name}", "{0}", "%s", "%d", "%1$s", "${x}", "$x", "/", ":id", "<b>", "</b>",
		"{", "}", "%", "$", "<", ">", "name", "0", "s", "d", "b"}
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
		assert.Equal(t, edit.Classify(a, b) != edit.Substantive, edit.WordsKey(a) == edit.WordsKey(b), "%q / %q", a, b)
	}
}

// A placeholder written as text is a token of its own. It never folds into a
// word, so a variable appearing, vanishing or changing is a substantive edit.
func TestPlaceholdersAreNotWords(t *testing.T) {
	t.Parallel()
	substantive := [][2]string{
		{"Project: {{name}}", "Project name"},
		{"Hello {name}", "Hello name"},
		{"Hello {name}", "Hello {user}"},
		{"Item {0} of {1}", "Item 0 of 1"},
		{"Saved %s", "Saved s"},
		{"Saved %d files", "Saved d files"},
		{"Moved %1$s", "Moved 1 s"},
		{"Total ${amount}", "Total amount"},
		{"Total $amount", "Total amount"},
		{"See /users/:id", "See /users/id"},
		{"Click <b>Save</b>", "Click b Save b"},
		{"Click <b>Save</b>", "Click Save"},
	}
	for _, c := range substantive {
		assert.Equal(t, edit.Substantive, edit.Classify(c[0], c[1]), "%q / %q", c[0], c[1])
		assert.NotEqual(t, edit.WordsKey(c[0]), edit.WordsKey(c[1]), "%q / %q", c[0], c[1])
	}
	cosmetic := [][2]string{
		{"Project: {{name}}", "Project {{ name }}."},
		{"Hello {name}", "hello {name}!"},
		{"Click <b>Save</b>", "Click <b class=\"x\">save</b>"},
		{"100% done", "100 % done"},
		{"20%off now", "20% off now"},
	}
	for _, c := range cosmetic {
		assert.NotEqual(t, edit.Substantive, edit.Classify(c[0], c[1]), "%q / %q", c[0], c[1])
		assert.Equal(t, edit.WordsKey(c[0]), edit.WordsKey(c[1]), "%q / %q", c[0], c[1])
	}
	assert.Equal(t, []string{"{{name}}", "%1$s", "<b>", "</b>"}, edit.Placeholders("{{ name }} moved %1$s to <b>x</b>"))
	// Braces around words hold text to translate: an ICU plural branch is not
	// a placeholder, and neither is its argument list.
	assert.Empty(t, edit.Placeholders("{count, plural, one {# berth} other {# berths}} at this terminal."))
	assert.Equal(t, []string{"{vessel}", "{until}"}, edit.Placeholders("{vessel} is alongside until {until}."))
	assert.Equal(t, []string{"get", "started"}, slicesCollect(edit.Words("Get {{x}} started")))
}

func slicesCollect(seq func(func(string) bool)) []string {
	var out []string
	seq(func(s string) bool { out = append(out, s); return true })
	return out
}
