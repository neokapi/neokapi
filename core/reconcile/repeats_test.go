package reconcile_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
)

// paragraphs names each text by its place, as a reader of prose does.
func paragraphs(texts string) []*model.Block {
	var out []*model.Block
	for i, text := range strings.Fields(texts) {
		out = append(out, blk(fmt.Sprintf("para%d", i+1), text))
	}
	return out
}

// placed are the priors of blocks in document order with the keys k1, k2 and so
// on, each with the verdict of the same place in verdicts and none for a dash.
func placed(blocks []*model.Block, verdicts string) []reconcile.Prior {
	var out []reconcile.Prior
	for i, b := range blocks {
		p := priorOf(fmt.Sprintf("k%d", i+1), b)
		p.Place = i + 1
		if v := verdicts[i : i+1]; v != "-" {
			p.Decided = v
		}
		out = append(out, p)
	}
	return out
}

// keysOf lists the key of each block, with a dash for a new one and an x for one
// whose decision was dropped.
func keysOf(rs []reconcile.Result) string {
	var out []string
	for _, r := range rs {
		switch {
		case r.Unsettled:
			out = append(out, "x")
		case r.Kind == reconcile.New:
			out = append(out, "-")
		default:
			out = append(out, r.Key)
		}
	}
	return strings.Join(out, " ")
}

// Texts a document holds more than once keep their keys in document order while
// there are as many of them between the texts around them. Where there are more or
// fewer, they keep them only when the same was decided about all.
func TestResolve_EqualTexts(t *testing.T) {
	tests := []struct {
		name, before, verdicts, after, want string
	}{
		{"a paragraph above", "moor yes yes sign", "-RA-", "vest moor yes yes sign", "- k1 k2 k3 k4"},
		{"a paragraph above, one undecided", "moor yes yes sign", "--A-", "vest moor yes yes sign", "- k1 k2 k3 k4"},
		{"a paragraph above, nothing decided", "moor yes yes sign", "----", "vest moor yes yes sign", "- k1 k2 k3 k4"},
		{"a paragraph removed above", "vest moor yes yes sign", "--RA-", "moor yes yes sign", "k2 k3 k4 k5"},
		{"a paragraph between them", "yes yes yes", "RAR", "yes moor yes yes", "k1 - k2 k3"},
		{"two of each", "yes no yes no", "RAAR", "moor yes no yes no", "- k1 k2 k3 k4"},
		{"one more between other texts", "moor yes yes sign", "-RA-", "yes moor yes yes sign", "- k1 k2 k3 k4"},
		{"one more behind other texts", "moor yes yes sign", "-RA-", "moor yes yes sign yes", "k1 k2 k3 k4 -"},
		{"one more, different", "moor yes yes sign", "-RA-", "moor yes yes yes sign", "k1 x x x k4"},
		{"one more, one undecided", "moor yes yes sign", "--A-", "moor yes yes yes sign", "k1 x x x k4"},
		{"one more, alike", "moor yes yes sign", "-AA-", "moor yes yes yes sign", "k1 k2 k3 - k4"},
		{"one more, nothing decided", "moor yes yes sign", "----", "moor yes yes yes sign", "k1 k2 k3 - k4"},
		{"one fewer, different", "moor yes yes yes sign", "-RAA-", "moor yes yes sign", "k1 x x k5"},
		{"one fewer, alike", "moor yes yes yes sign", "-AAA-", "vest moor yes yes sign", "- k1 k3 k4 k5"},
		{"one left, different", "yes yes", "RA", "yes", "x"},
		{"one more of a text that occurred once", "moor yes sign", "-A-", "moor yes yes sign", "k1 k2 - k3"},
		{"exchanged with another text", "moor yes yes sign", "-RA-", "sign yes yes moor", "k4 k2 k3 k1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			prior := placed(paragraphs(tc.before), tc.verdicts)
			got := reconcile.Document{Path: doc, Blocks: paragraphs(tc.after)}.Resolve(doc, prior)
			assert.Equal(t, tc.want, keysOf(got))
			held := map[string]bool{}
			for _, p := range prior {
				held[p.Key] = true
			}
			seen := map[string]bool{}
			for _, r := range got {
				assert.False(t, seen[r.Key], "%s twice", r.Key)
				seen[r.Key] = true
				if r.Kind == reconcile.New {
					assert.False(t, held[r.Key], "a new text has no key of an earlier one")
				}
			}

			slices.Reverse(prior)
			assert.Equal(t, tc.want, keysOf(reconcile.Document{Path: doc, Blocks: paragraphs(tc.after)}.Resolve(doc, prior)),
				"whatever order the priors come in")
		})
	}
}

// Without the place of every prior nothing says which of two equal texts was the
// first, and the names decide.
func TestResolve_EqualTextsWithoutTheirOrder(t *testing.T) {
	prior := placed(paragraphs("moor yes yes sign"), "-RA-")
	prior[3].Place = 0
	got := reconcile.Document{Path: doc, Blocks: paragraphs("vest moor yes yes sign")}.Resolve(doc, prior)
	assert.Equal(t, "- k1 k3 k2 k4", keysOf(got))
}

// A venue lists a key twice when somebody changed the text there: as it is, and as
// its file last had it. The one the file holds counts.
func TestResolve_EqualTextsChangedOnTheVenue(t *testing.T) {
	was := paragraphs("moor yes yes sign")
	var prior []reconcile.Prior
	for i, p := range placed(was, "-RA-") {
		p.Place = 2*i + 1
		if i == 1 {
			venue := priorOf(p.Key, blk("para2", "aye"))
			venue.Place, venue.Decided = p.Place, p.Decided
			prior = append(prior, venue)
			p.Place++
		}
		prior = append(prior, p)
	}
	got := reconcile.Document{Path: doc, Blocks: paragraphs("vest moor yes yes sign")}.Resolve(doc, prior)
	assert.Equal(t, "- k1 k2 k3 k4", keysOf(got))
}

// In a file that names its texts by key, a text with its own key and words is the
// one it was, whatever was added between two equal ones.
func TestResolve_EqualTextsWithKeysOfTheirOwn(t *testing.T) {
	named := func(names string) []*model.Block {
		var out []*model.Block
		for name := range strings.FieldsSeq(names) {
			out = append(out, blk(name, "yes"))
		}
		return out
	}
	prior := placed(named("ok accept"), "RA")
	d := reconcile.Document{Path: doc, Blocks: named("ok agree accept"), Keyed: true}
	assert.Equal(t, "k1 - k2", keysOf(d.Resolve(doc, prior)))
	d.Blocks = named("accept ok")
	assert.Equal(t, "k2 k1", keysOf(d.Resolve(doc, prior)), "in another order")

	// The items of a list are counted, whatever the format.
	prior = placed(named("steps[0].text steps[1].text"), "RA")
	d.Blocks = named("steps[0].text steps[1].text steps[2].text")
	assert.Equal(t, "x x x", keysOf(d.Resolve(doc, prior)))
}

// One change anywhere in a document of repeated texts turns no verdict into another
// one, and no words have a verdict more often than before. Texts that occur once
// are matched as if no order were known.
func TestResolve_RandomChanges(t *testing.T) {
	words := []string{"yes", "no", "on"}
	kept := 0
	for seed := range uint64(3000) {
		rnd := rand.New(rand.NewPCG(seed, 7))
		word := func() string {
			if rnd.IntN(4) == 0 {
				return fmt.Sprintf("text%d", rnd.IntN(1000))
			}
			return words[rnd.IntN(len(words))]
		}
		var texts, verdicts []string
		var from []int
		for i := range 2 + rnd.IntN(9) {
			texts, verdicts, from = append(texts, word()), append(verdicts, []string{"A", "R", "-", "A"}[rnd.IntN(4)]), append(from, i)
		}
		before, prior := slices.Clone(texts), placed(paragraphs(strings.Join(texts, " ")), strings.Join(verdicts, ""))
		at := rnd.IntN(len(texts))
		switch rnd.IntN(3) {
		case 0:
			texts, from = slices.Insert(texts, at, word()), slices.Insert(from, at, -1)
		case 1:
			texts, from = slices.Delete(texts, at, at+1), slices.Delete(from, at, at+1)
		case 2:
			if w := word(); w != texts[at] {
				texts[at], from[at] = w, -1
			}
		}
		blocks := paragraphs(strings.Join(texts, " "))
		got := reconcile.Document{Path: doc, Blocks: blocks}.Resolve(doc, prior)
		unplaced := slices.Clone(prior)
		for i := range unplaced {
			unplaced[i].Place = 0
		}
		today := reconcile.Document{Path: doc, Blocks: blocks}.Resolve(doc, unplaced)

		type said struct{ text, verdict string }
		decided, had, times := map[string]string{}, map[said]int{}, map[string]int{}
		for i, p := range prior {
			decided[p.Key] = p.Decided
			had[said{before[i], p.Decided}]++
			times[before[i]]++
		}
		now := map[string]int{}
		for _, text := range texts {
			now[text]++
		}
		for i, r := range got {
			is, was := decided[r.Key], ""
			if from[i] >= 0 {
				was = prior[from[i]].Decided
			}
			if r.Kind != reconcile.Edited && is != "" {
				at := said{texts[i], is}
				had[at]--
				require.GreaterOrEqual(t, had[at], 0, "seed %d: %v with %v became %v: %q has the verdict %s once more", seed, before, verdicts, texts, texts[i], is)
				require.Contains(t, []string{"", is}, was, "seed %d: %v with %v became %v, and %q at %d has the verdict %s", seed, before, verdicts, texts, texts[i], i, is)
				if is == was {
					kept++
				}
			}
			if times[texts[i]] == 1 && now[texts[i]] == 1 {
				require.Equal(t, today[i].Key, r.Key, "seed %d: %q occurs once", seed, texts[i])
			}
		}
	}
	assert.Greater(t, kept, 8000, "nearly every verdict stays with its text")
}

// Matching a document of equal texts whose names moved takes about as much for
// each of them however many there are.
func TestResolve_ManyEqualTexts(t *testing.T) {
	cost := func(n int) float64 {
		texts := "moor " + strings.Repeat("yes ", n) + "sign"
		prior := placed(paragraphs(texts), strings.Repeat("RA", n/2+1))
		blocks := paragraphs("vest " + texts)
		return testing.AllocsPerRun(1, func() {
			reconcile.Document{Path: doc, Blocks: blocks}.Resolve(doc, prior)
		})
	}
	small, large := cost(500), cost(2000)
	assert.Less(t, large, 6*small, "%.0f allocations for 500 equal texts, %.0f for 2,000", small, large)
}
