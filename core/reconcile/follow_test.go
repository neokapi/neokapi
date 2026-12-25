package reconcile_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/reconcile"
)

// read is a document whose keys count its blocks, as a reader that finds no
// key in the file names them. Each text is "source=translation", or a source
// alone.
func read(texts ...string) []reconcile.Text {
	out := make([]reconcile.Text, len(texts))
	for i, t := range texts {
		source, target, translated := strings.Cut(t, "=")
		out[i] = reconcile.Text{Key: fmt.Sprintf("p#%d", i+1), Source: []string{source}, Targets: []string{""}}
		if translated {
			out[i].Targets = []string{target}
		}
	}
	return out
}

// recorded is what a project recorded of the blocks of read(texts...). An
// empty text has no record.
func recorded(texts ...string) []reconcile.Record {
	var out []reconcile.Record
	for i, t := range texts {
		if t == "" {
			continue
		}
		source, target, _ := strings.Cut(t, "=")
		out = append(out, reconcile.Record{Key: fmt.Sprintf("p#%d", i+1), Source: source, Target: target})
	}
	return out
}

// at is where each match is.
func at(matches []reconcile.Match) []int {
	out := make([]int, len(matches))
	for i, m := range matches {
		out[i] = m.At
	}
	return out
}

// guesses is the number of each match's guess.
func guesses(matches []reconcile.Match) []int {
	out := make([]int, len(matches))
	for i, m := range matches {
		out[i] = m.Guess
	}
	return out
}

func TestFollow(t *testing.T) {
	const lost = reconcile.Lost
	tests := []struct {
		name    string
		records []reconcile.Record
		doc     []reconcile.Text
		want    []int
	}{
		{"nothing moved", recorded("a=A", "b=B", "c=C"), read("a=A", "b=B", "c=C"), []int{0, 1, 2}},
		{"a text added above gives every record its neighbor's name", recorded("a=A", "b=B", "c=C"), read("n", "a=A", "b=B", "c=C"), []int{1, 2, 3}},
		{"a text added in the middle", recorded("a=A", "b=B", "c=C"), read("a=A", "n=N", "b=B", "c=C"), []int{0, 2, 3}},
		{"a text removed above", recorded("a=A", "b=B", "c=C"), read("b=B", "c=C"), []int{lost, 0, 1}},
		{"a text removed at the end", recorded("a=A", "b=B", "c=C"), read("a=A", "b=B"), []int{0, 1, lost}},
		{"two texts change places", recorded("a=A", "b=B", "c=C"), read("a=A", "c=C", "b=B"), []int{0, 2, 1}},
		{"a text moves to the end", recorded("a=A", "b=B", "c=C"), read("b=B", "c=C", "a=A"), []int{2, 0, 1}},

		{"the source of a text changes in place", recorded("a=A", "b=B", "c=C"), read("a=A", "b2=B", "c=C"), []int{0, 1, 2}},
		{"the translation of a text changes in place", recorded("a=A", "b=B", "c=C"), read("a=A", "b=B2", "c=C"), []int{0, 1, 2}},
		{"both change in place", recorded("a=A", "b=B", "c=C"), read("a=A", "b2=B2", "c=C"), []int{0, 1, 2}},
		{"a source changes below an added text", recorded("a=A", "b=B", "c=C"), read("n=N", "a=A", "b2=B", "c=C"), []int{1, 2, 3}},
		{"a translation changes below an added text", recorded("a=A", "b=B", "c=C"), read("n=N", "a=A", "b=B2", "c=C"), []int{1, 2, 3}},
		{"both change below an added text", recorded("a=A", "b=B", "c=C"), read("n=N", "a=A", "b2=B2", "c=C"), []int{1, lost, 3}},

		{"equal pairs keep their order", recorded("a=A", "x=X", "x=X", "b=B"), read("n", "a=A", "x=X", "x=X", "b=B"), []int{1, 2, 3, 4}},
		{"one of two equal pairs has a record", recorded("a=A", "x=X", "", "b=B"), read("n", "a=A", "x=X", "x=X", "b=B"), []int{1, 2, 4}},
		{"equal pairs in two sections stay in their section", recorded("a=A", "x=X", "b=B", "x=X"), read("a=A", "x=X", "b=B", "n", "x=X"), []int{0, 1, 2, 4}},
		{"an equal pair elsewhere does not take the record of a changed text", recorded("x=X", "", "b=B"), read("x2=X", "x=X", "b=B"), []int{0, 2}},
		{"a neighbor that shares the translation", recorded("a=X", "b=X"), read("n", "a=X", "b=X"), []int{1, 2}},
		{"a neighbor that shares the source", recorded("x=A", "x=B"), read("n", "x=A", "x=B"), []int{1, 2}},

		{"a removed text leaves no record on the one that took its place", recorded("a=A", "b=B", "", "c=C"), read("a=A", "u=U", "c=C"), []int{0, lost, 2}},
		{"a translation shared with another text says nothing", recorded("a=A", "b=X", "c=C"), read("a=A", "c=C", "d=X"), []int{0, lost, 1}},

		{"a record without a source stays", []reconcile.Record{{Key: "p#1", Target: "A"}}, read("a=A", "b=B"), []int{0}},
		{"a record without a source is not guessed at", []reconcile.Record{{Key: "p#1", Target: "A"}}, read("n", "a=A"), []int{0}},
		{"a record without a source goes with its neighbors", append(recorded("a=A", "", "c=C"), reconcile.Record{Key: "p#2", Target: "B"}), read("n", "a=A", "b=B", "c=C"), []int{1, 3, 2}},

		{"a record of nothing stays", append(recorded("a=A", "", "c=C"), reconcile.Record{Key: "p#2"}), read("a=A", "b=B", "c=C"), []int{0, 2, 1}},
		{"a record of nothing goes as far as the records around it", append(recorded("a=A", "", "c=C"), reconcile.Record{Key: "p#2"}), read("n", "a=A", "b=B", "c=C"), []int{1, 3, 2}},
		{"a record of nothing at the end", append(recorded("a=A"), reconcile.Record{Key: "p#2"}), read("n", "a=A", "b=B"), []int{1, 2}},
		{"a record of nothing whose text was the last", append(recorded("a=A"), reconcile.Record{Key: "p#2"}), read("n", "a=A"), []int{1, lost}},
		{"a record of nothing at the start", append(recorded("", "b=B"), reconcile.Record{Key: "p#1"}), read("n", "a=A", "b=B"), []int{2, 1}},
		{"a record of nothing where the records around it parted", append(recorded("a=A", "", "c=C"), reconcile.Record{Key: "p#2"}), read("n", "a=A", "m", "b=B", "c=C"), []int{1, 4, lost}},
		{"a record of nothing whose text is gone", append(recorded("a=A", "", "c=C"), reconcile.Record{Key: "p#2"}), read("n", "a=A", "c=C"), []int{1, 2, lost}},

		{"a source alone", recorded("a", "b", "c"), read("n", "a", "b", "c"), []int{1, 2, 3}},
		{"a source alone, one of them rewritten in place", recorded("a", "b", "c"), read("a", "b2", "c"), []int{0, 1, 2}},
		{"a source alone, one rewritten below an added text", recorded("a", "b", "c"), read("n", "a", "b2", "c"), []int{1, 2, 3}},
		{"a source alone, two rewritten below an added text", recorded("a", "b", "c", "d"), read("n", "a", "b2", "c2", "d"), []int{1, 2, 3, 4}},
		{"a source alone, removed", recorded("a", "b", "c"), read("a", "c"), []int{0, lost, 1}},

		{"another document altogether", recorded("a=A", "b=B"), read("x=X", "y=Y"), []int{0, 1}},
		{"an empty document", recorded("a=A"), nil, []int{lost}},
		{"no records", nil, read("a=A"), []int{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, at(reconcile.Follow(tt.records, tt.doc, nil)))
		})
	}
}

// Keys that name a section and count inside it, as Markdown and HTML have.
func TestFollowRenamedSection(t *testing.T) {
	records := []reconcile.Record{
		{Key: "harbor", Source: "Harbor", Target: "Havn"},
		{Key: "harbor/p", Source: "a", Target: "A"},
		{Key: "harbor/p#2", Source: "b", Target: "B"},
		{Key: "harbor/p#10", Source: "b", Target: "B"},
	}
	doc := []reconcile.Text{
		{Key: "port", Source: []string{"Port"}, Targets: []string{"Havn"}},
		{Key: "port/p", Source: []string{"a"}, Targets: []string{"A"}},
		{Key: "port/p#2", Source: []string{"b"}, Targets: []string{"B"}},
		{Key: "port/p#10", Source: []string{"b"}, Targets: []string{"B"}},
	}
	assert.Equal(t, []int{0, 1, 2, 3}, at(reconcile.Follow(records, doc, nil)))
}

// A Word file counts its paragraphs and its pictures apart, and an HTML page its
// headings by level, so a paragraph added at the top moves the names of the
// paragraphs and of no picture. Equal texts still go together in order.
func TestFollowKeysCountedApart(t *testing.T) {
	for _, kinds := range [][2]string{{"p", "alt"}, {"h2", "h3"}} {
		t.Run(kinds[0], func(t *testing.T) {
			key := func(name string) string {
				return strings.NewReplacer("p", kinds[0], "alt", kinds[1]).Replace(name)
			}
			text := func(name, source, target string) reconcile.Text {
				return reconcile.Text{Key: key(name), Source: []string{source}, Targets: []string{target}}
			}
			record := func(name, source, target string) reconcile.Record {
				return reconcile.Record{Key: key(name), Source: source, Target: target}
			}
			doc := []reconcile.Text{
				text("p#1", "n", "N"), text("p#2", "a", "A"), text("alt#1", "x", "X"), text("p#3", "x", "X"),
				text("alt#2", "x", "X"), text("p#4", "x", "X"), text("p#5", "b", "B"),
			}
			records := []reconcile.Record{
				record("p#1", "a", "A"), record("alt#1", "x", "X"), record("p#2", "x", "X"),
				record("alt#2", "x", "X"), record("p#3", "x", "X"), record("p#4", "b", "B"),
			}
			assert.Equal(t, []int{1, 2, 3, 4, 5, 6}, at(reconcile.Follow(records, doc, nil)))
		})
	}
}

// However a format writes the number in a name, equal texts stay in order below
// an added one.
func TestFollowNumbersInKeys(t *testing.T) {
	for _, key := range []string{"p#%d", "para%d", "xl/worksheets/sheet1.xml/B%d", "status/row%d", "steps[%d].title", "cue-id.%d", "table/row#%d/cell#2/p"} {
		t.Run(key, func(t *testing.T) {
			numbered := func(texts []reconcile.Text) []reconcile.Text {
				for i := range texts {
					texts[i].Key = fmt.Sprintf(key, i+1)
				}
				return texts
			}
			records := recorded("x=X", "x=X", "x=X", "a=A")
			for i := range records {
				records[i].Key = fmt.Sprintf(key, i+1)
			}
			doc := numbered(read("n", "x=X", "x=X", "x=X", "a=A"))
			assert.Equal(t, []int{1, 2, 3, 4}, at(reconcile.Follow(records, doc, nil)))
		})
	}
}

// Where the document holds more or fewer texts with one pair than there are
// records of it, nothing says which record is whose, and the records of that
// part of the document share a guess. A text without a record that was there all
// along moves none, so before names it, or nobody knows of it.
func TestFollowGuesses(t *testing.T) {
	unsure := func(i int, doc []reconcile.Text) []reconcile.Text {
		doc[i].Unsure = true
		return doc
	}
	sources := func(records ...reconcile.Record) map[string]string {
		out := map[string]string{}
		for _, r := range records {
			out[r.Key] = r.Source
		}
		return out
	}
	tests := []struct {
		name    string
		records []reconcile.Record
		doc     []reconcile.Text
		before  map[string]string
		want    []int
	}{
		{"as many as there were", recorded("a=A", "x=X", "x=X"), read("n", "a=A", "x=X", "x=X"), nil, []int{0, 0, 0}},
		{"one more", recorded("x=X", "x=X"), read("x=X", "x=X", "x=X"), sources(recorded("x=X", "x=X")...), []int{1, 1}},
		{"one more, in the place of another", recorded("x=X", "x=X"), read("x=X", "x=X", "x=X"), sources(recorded("x=X", "x=X", "a=A")...), []int{1, 1}},
		{"one more that was there", recorded("x=X", "x=X"), read("x=X", "x=X", "x=X"), sources(recorded("x=X", "x=X", "x=X")...), []int{0, 0}},
		{"one more, and nobody knows since when", recorded("x=X", "x=X"), read("x=X", "x=X", "x=X"), nil, []int{0, 0}},
		{"one more behind an added text", recorded("x=X", "x=X"), read("n", "x=X", "x=X", "x=X"), nil, []int{1, 1}},
		{"one more before a text in its place", recorded("x=X", "", "a=A"), read("x=X", "x=X", "a=A"), nil, []int{0, 0}},
		{"one less", recorded("x=X", "x=X", "a=A"), read("x=X", "a=A"), nil, []int{1, 1, 0}},
		{"one more behind an anchor", recorded("x=X", "a=A", "x=X"), read("x=X", "a=A", "x=X", "x=X"), sources(recorded("x=X", "a=A", "x=X")...), []int{0, 0, 1}},
		{"each part for itself", recorded("x=X", "a=A", "x=X"), read("x=X", "x=X", "a=A", "x=X", "x=X"), nil, []int{1, 0, 2}},
		{"one that left its part", recorded("x=X", "x=X", "a=A", "x=X"), read("x=X", "a=A", "x=X", "x=X"), nil, []int{3, 3, 0, 3}},
		{"both moved", recorded("x=X", "a=A", "x=X", "b=B"), read("a=A", "b=B", "x=X", "x=X"), nil, []int{0, 0, 0, 0}},
		{"one has another translation", recorded("a=A", "x=X", "x=X"), read("a=A", "x=Y", "x=X"), nil, []int{0, 0, 0}},
		{"one has another translation and all moved", recorded("a=A", "x=X", "x=X"), read("n", "a=A", "x=Y", "x=X"), nil, []int{0, 1, 1}},
		{"the same behind an anchor", recorded("x=X", "a=A", "x=X", "x=X"), read("x=X", "n", "a=A", "x=X", "x=Y"), nil, []int{0, 0, 1, 1}},
		{"one translation is unsure", recorded("a=A", "x=X", "x=X"), unsure(2, read("a=A", "x=X", "x=X")), nil, []int{0, 1, 1}},
		{"one is unsure in another part", recorded("x=X", "x=X", "a=A", "x=X"), unsure(3, read("x=X", "x=X", "a=A", "x=X")), nil, []int{0, 0, 0, 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := guesses(reconcile.Follow(tt.records, tt.doc, tt.before))
			assert.Equal(t, tt.want, got)
		})
	}
}

// Pair says which source block each block of a translated file was made from.
func TestPair(t *testing.T) {
	const lost = reconcile.Lost
	// file is a translated file by the source each of its blocks was made
	// from, "" where nothing says. Its blocks pair with the source by place.
	file := func(source []reconcile.Text, from ...string) []reconcile.Translation {
		out := make([]reconcile.Translation, len(from))
		for i, f := range from {
			out[i] = reconcile.Translation{Key: fmt.Sprintf("p#%d", i+1), Paired: lost, Source: f}
			if i < len(source) {
				out[i].Paired = i
			}
		}
		return out
	}
	tests := []struct {
		name   string
		source []reconcile.Text
		from   []string
		want   []int
	}{
		{"nothing moved", read("a", "b", "c"), []string{"a", "b", "c"}, []int{0, 1, 2}},
		{"a text added above", read("n", "a", "b", "c"), []string{"a", "b", "c"}, []int{1, 2, 3}},
		{"a text removed", read("a", "c"), []string{"a", "b", "c"}, []int{0, lost, 1}},
		{"a text rewritten below an added one", read("n", "a", "b2", "c"), []string{"a", "b", "c"}, []int{1, 2, 3}},
		{"a block nothing is recorded of keeps its place between the others", read("n", "a", "b", "c"), []string{"a", "", "c"}, []int{1, 2, 3}},
		{"equal texts go in order", read("n", "x", "x", "c"), []string{"x", "x", "c"}, []int{1, 2, 3}},
		{"nothing is recorded", read("a", "b"), []string{"", ""}, []int{0, 1}},
		{"nothing is recorded, and the source holds one more", read("n", "a", "b"), []string{"", ""}, []int{0, 1}},
		{"a block nothing is recorded of beside an added text", read("n", "a", "m", "b", "c"), []string{"a", "", "c"}, []int{1, lost, 4}},
		{"a block nothing is recorded of below the last that is", read("a", "n", "b"), []string{"a", ""}, []int{0, 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, reconcile.Pair(tt.source, file(tt.source, tt.from...)))
		})
	}
}

// A block names its content in several forms, and a record uses one of them.
func TestFollowForms(t *testing.T) {
	doc := []reconcile.Text{
		{Key: "p#1", Source: []string{"r:new"}, Targets: []string{"r:n", "h:n"}},
		{Key: "p#2", Source: []string{"r:a", "r:a-US", "h:a"}, Targets: []string{"r:A", "h:A"}},
		{Key: "p#3", Source: []string{"r:b", "h:b"}, Targets: []string{"r:B", "h:B"}},
	}
	records := []reconcile.Record{{Key: "p#1", Source: "r:a-US", Target: "r:A"}, {Key: "p#2", Source: "h:b", Target: "h:B"}}
	assert.Equal(t, []int{1, 2}, at(reconcile.Follow(records, doc, nil)))
}

// Texts added and removed anywhere in a document take no record from a text
// that is still there, and no block answers to two.
func TestFollowEveryTextStillThere(t *testing.T) {
	for seed := range uint64(400) {
		rnd := rand.New(rand.NewPCG(seed, 1))
		var before []string
		for i := range 2 + rnd.IntN(30) {
			before = append(before, fmt.Sprintf("s%d=t%d", i, i))
		}
		records := recorded(before...)
		var after []string
		for i, text := range before {
			for range rnd.IntN(3) / 2 {
				after = append(after, fmt.Sprintf("n%d-%d", i, len(after)))
			}
			if rnd.IntN(5) > 0 {
				after = append(after, text)
			}
		}
		at := at(reconcile.Follow(records, read(after...), nil))
		require.Len(t, at, len(records))
		taken := map[int]bool{}
		for r, i := range at {
			if want := slices.Index(after, before[r]); want >= 0 {
				require.Equal(t, want, i, "seed %d: %v -> %v, record %d", seed, before, after, r)
			}
			if i != reconcile.Lost {
				require.False(t, taken[i], "seed %d: block %d answers twice", seed, i)
				taken[i] = true
			}
		}
	}
}

// A long table of a few answers, all of them recorded, is matched without
// comparing every row with every other.
func BenchmarkFollowAnswers(b *testing.B) {
	rows := func(n int, yes string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = "No=Nei"
			if i%3 == 0 {
				out[i] = yes
			}
		}
		return out
	}
	before := rows(20000, "Yes=Ja")
	for _, tc := range []struct {
		name  string
		after []string
	}{
		{"rows deleted", slices.Delete(slices.Clone(before), 9000, 10000)},
		{"one translation changed", rows(20000, "Yes=Jo")},
		{"rows added", slices.Insert(slices.Clone(before), 9000, rows(1000, "Yes=Ja")...)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			records, doc := recorded(before...), read(tc.after...)
			for b.Loop() {
				reconcile.Follow(records, doc, nil)
			}
		})
	}
}

func BenchmarkFollow(b *testing.B) {
	for _, tc := range []struct {
		name string
		doc  func(i int) string
	}{
		{"shifted", func(i int) string { return fmt.Sprintf("s%d=t%d", i, i) }},
		{"replaced", func(i int) string { return fmt.Sprintf("x%d=y%d", i, i) }},
		{"repeated", func(int) string { return "s=t" }},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var before, after []string
			after = append(after, "n")
			for i := range 20000 {
				if tc.name == "repeated" {
					before = append(before, "s=t")
				} else {
					before = append(before, fmt.Sprintf("s%d=t%d", i, i))
				}
				after = append(after, tc.doc(i))
			}
			records, doc := recorded(before...), read(after...)
			b.ResetTimer()
			for range b.N {
				reconcile.Follow(records, doc, nil)
			}
		})
	}
}
