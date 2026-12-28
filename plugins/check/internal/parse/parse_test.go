package parse

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/plugins/check/checkproto"
)

func forms(text string, spans []span) (out []string) {
	for _, s := range spans {
		out = append(out, text[s.start:s.end])
	}
	return out
}

func TestSentencesAndWords(t *testing.T) {
	text := `The café’s file is short, e.g. "a.b". It doesn't fail. (See kapi.yaml.)`
	var got [][]string
	for _, s := range sentences(text) {
		got = append(got, forms(text, words(text, s)))
	}
	assert.Equal(t, [][]string{
		{"The", "café", "’s", "file", "is", "short", ",", "e.g.", `"`, "a", ".", "b", `"`, "."},
		{"It", "does", "n't", "fail", "."},
		{"(", "See", "kapi", ".", "yaml", ".", ")"},
	}, got)
}

func TestSentencesAfterAnAbbreviation(t *testing.T) {
	text := "Ask Mrs. Lee, e.g. Monday. See No. 5 vs. No. 6. It is for ePMrs. Next. Mr. X says so."
	var got []string
	for _, s := range sentences(text) {
		got = append(got, text[s.start:s.end])
	}
	assert.Equal(t, []string{
		"Ask Mrs. Lee, e.g. Monday.", "See No. 5 vs. No. 6.", "It is for ePMrs.", "Next.", "Mr. X says so.",
	}, got)
}

func TestWindows(t *testing.T) {
	short := "One two three. "
	const sentencesInWindow = maxWindow / 4
	got := windows(strings.Repeat(short, 5*sentencesInWindow+1))
	assert.Len(t, got, 6)
	assert.Len(t, got[0], sentencesInWindow, "as many sentences as fit")
	assert.Len(t, got[5], 1)
	long := "Word" + strings.Repeat(" word", maxSentence) + ". "
	got = windows(short + long + short)
	assert.Len(t, got, 1)
	assert.Len(t, got[0], 2, "a sentence that is too long is left out")
	assert.Empty(t, windows("  \n "))
}

// A text without spaces is one word, and its number of tokens grows with its
// length in bytes.
func TestWindowsLeaveOutALongText(t *testing.T) {
	long := strings.Repeat("9f86d081884c7d65", 100<<10/16)
	for _, text := range []string{
		"The rule reads. " + long + ". The file ends.",
		"The rule reads. The key is " + long + " in full. The file ends.",
		"The rule reads. " + strings.Repeat("9f86d081884c7d65 ", 90) + "ends. The file ends.",
		"The rule reads. " + strings.Repeat("No. 1 ", 128<<10/6) + "ends. The file ends.",
	} {
		var got []string
		for _, w := range windows(text) {
			for _, s := range w {
				got = append(got, strings.Join(forms(text, s), " "))
			}
		}
		assert.Equal(t, []string{"The rule reads .", "The file ends ."}, got)
	}
}

func TestWindowsStayBelowTheLimitInBytes(t *testing.T) {
	word := strings.Repeat("9f86d081", maxBytes/80)
	text := strings.Repeat("The key is "+word+". ", 20)
	got := windows(text)
	sentences := 0
	for _, w := range got {
		size := 0
		for _, s := range w {
			sentences++
			size += len(strings.Join(forms(text, s), " ")) + 1
		}
		assert.LessOrEqual(t, size-1, maxBytes)
	}
	assert.Equal(t, 20, sentences)
	assert.Greater(t, len(got), 1)
}

func TestJoinMovesTheHeads(t *testing.T) {
	window := []checkproto.Word{{Head: 1}, {Head: -1}, {Head: 1}}
	got := join(join(nil, window), window)
	var heads []int
	for _, w := range got {
		heads = append(heads, w.Head)
	}
	assert.Equal(t, []int{1, -1, 1, 4, -1, 4}, heads)
}

func TestLemma(t *testing.T) {
	for _, c := range []struct{ word, rule, want string }{
		{"Files", "l|1|", "file"},
		{"written", "|3|e", "write"},
		{"is", "|2|be", "be"},
		{"é", "|3|", ""},
		{"odd", "nothing", "odd"},
	} {
		assert.Equal(t, c.want, lemma(c.word, c.rule), c.word)
	}
}

func TestTree(t *testing.T) {
	no := math.Inf(-1)
	// Each word prefers the other one, and both prefer the root next.
	assert.Equal(t, []int{-1, 0, 1}, tree([][]float64{{no, no, no}, {5, no, 9}, {4, 9, no}}), "a cycle is opened")
	// Both words prefer the root, and only one can have it.
	assert.Equal(t, []int{-1, 2, 0}, tree([][]float64{{no, no, no}, {9, no, 8}, {9, 1, no}}), "one root")
}
