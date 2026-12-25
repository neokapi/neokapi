package check

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pieces are what the random texts and terms are joined from: words with their
// forms, case and characters whose lower case has another length, identifiers,
// scripts without spaces, character references, placeholders and bytes that are
// no valid UTF-8.
var pieces = []string{
	"use", "Use", "USER", "uses", "utilize", "Utilizes", "content", "memory", "Memory",
	"løsning", "Løsningen", "über", "ÜBER", "Straße", "STRASSE", "ẞ", "İstanbul", "istanbul", "i̇stanbul", "K", "k",
	"é", "e\u0301", "\u0301", "a", "A", "_", "_id", "mooring", "mooring_id", "3", "3D", "٣",
	"C++", "C", "++", ".NET", "NET", "{count}", "count", "{", "&amp;", "amp", "&", "&#38;", "<b>", "\uE000", "\uE101",
	"日本", "日本語", "の", "カタカナ", "ไทย", "ລາວ", "ខ្មែរ", "မြန်မာ", "བོད", "한국어", "Привет", "привет",
	"\uFFFD", "\xff", "\xe6\x97", "\xa5", "\xc3",
}

var joints = []string{" ", " ", " ", "  ", "\n", "\t", "\u00a0", "\u3000", "\u200b", "-", "_", ".", ", ", "'", "", "", ""}

func randomPhrase(rnd *rand.Rand, most int) string {
	var b strings.Builder
	for n := 1 + rnd.IntN(most); n > 0; n-- {
		b.WriteString(pieces[rnd.IntN(len(pieces))])
		if n > 1 || rnd.IntN(8) == 0 {
			b.WriteString(joints[rnd.IntN(len(joints))])
		}
	}
	return b.String()
}

// The index names every term that occurs in a text, in the order of the terms,
// whatever the text and the terms are made of.
func TestFormIndex_NamesEveryTermThatOccurs(t *testing.T) {
	rnd := rand.New(rand.NewPCG(4989, 5420))
	found, scanned := 0, 0
	for range 400 {
		terms := make([][]string, 60)
		for i := range terms {
			for n := rnd.IntN(4); n >= 0; n-- {
				terms[i] = append(terms[i], randomPhrase(rnd, 3))
			}
		}
		terms[7], terms[8] = nil, []string{" ", ""}
		index := NewFormIndex(slices.Values(terms))
		for range 12 {
			p := PrepareText(randomPhrase(rnd, 14))
			candidates := index.Candidates(p)
			assert.True(t, slices.IsSorted(candidates))
			for _, cased := range []bool{false, true} {
				for i, forms := range terms {
					if len(FindTermFormsIn(p, forms, cased)) > 0 {
						found++
						require.Contains(t, candidates, i, "text %q, forms %q, cased %v", p.Text(), forms, cased)
					}
				}
			}
			scanned += len(candidates)
		}
	}
	assert.Greater(t, found, 10_000, "the texts hold the terms")
	assert.Less(t, scanned, 400*12*60/2, "most terms are left out")
}

func TestFormIndex_LeavesOutTermsThatCannotOccur(t *testing.T) {
	words := make([][]string, 500)
	for i := range words {
		words[i] = []string{strings.Repeat("a", i+1), strings.Repeat("a", i+1) + " b"}
	}
	index := NewFormIndex(slices.Values(words))
	assert.Empty(t, index.unanchored)
	assert.Equal(t, []int{2, 4}, index.Candidates(PrepareText("aaa, AAAAA")))
	assert.Empty(t, index.Candidates(PrepareText("bbb")))

	// Terms that begin with the same word are told apart by another.
	index = NewFormIndex(slices.Values([][]string{{"content memory"}, {"content model"}, {"content"}, {"C++ content"}}))
	assert.Equal(t, []int{1, 2}, index.Candidates(PrepareText("The content\nmodel")))
	assert.Equal(t, []int{2, 3}, index.Candidates(PrepareText("c++ content")))
	assert.Empty(t, index.Candidates(nil))
}

// anchorsOf rests on folding: it leaves a word character one, and white space white
// space.
func TestFolding_KeepsWordCharacters(t *testing.T) {
	first := rune(0)
	for r := rune(0); r <= unicode.MaxRune; r++ {
		lower := unicode.ToLower(r)
		if wordRune(r) != wordRune(lower) || unicode.IsSpace(r) != unicode.IsSpace(lower) {
			t.Errorf("%U folds to %U", r, lower)
		}
		if first == 0 && unicode.In(r, separatorless...) {
			first = r
		}
	}
	assert.EqualValues(t, firstSeparatorless, first)
}
