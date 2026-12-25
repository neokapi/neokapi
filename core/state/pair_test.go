package state_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/state"
)

// recorded is a project that recorded records, and nothing before them.
func recorded(records []state.UnitState) state.Records {
	return state.Records{
		Latest:  func() []state.UnitState { return records },
		Earlier: func() []state.UnitState { return nil },
	}
}

// PairTranslations puts each translation of a file that kapi wrote beside the
// text it was made from, wherever that text stands now, and leaves a file it
// has no record of as its places pair it.
func TestPairTranslations(t *testing.T) {
	// The document kapi translated, and the record it kept of each text.
	then := document(
		texts("Call the office.", "Ring kontoret."),
		texts("Sign the list.", "Signer listen."),
		texts("Moor the boat.", "Fortøy båten."),
		texts("Open.", "Åpne."),
		texts("Open.", "Åpen."),
	)
	var records []state.UnitState
	for i := range then.Units {
		r := then.Read(i)
		records = append(records, state.UnitState{Unit: then.Units[i], Basis: r.Basis, ContentHash: r.ContentHash, Revision: r.Revision})
	}
	written := []string{"Ring kontoret.", "Signer listen.", "Fortøy båten.", "Åpne.", "Åpen."}

	tests := []struct {
		name string
		// source is the document's text now, and file what the translated file
		// holds.
		source, file []string
		records      []state.UnitState
		// want is the text each block of the file belongs to, with "?" behind
		// a guess, or "-" for none.
		want []string
		// outdated says the file has another shape than its source.
		outdated bool
	}{
		{
			name:    "nothing changed",
			source:  []string{"Call the office.", "Sign the list.", "Moor the boat.", "Open.", "Open."},
			file:    written,
			records: records,
			want:    []string{"0", "1", "2", "3", "4"},
		},
		{
			name:    "a paragraph added at the top",
			source:  []string{"Welcome.", "Call the office.", "Sign the list.", "Moor the boat.", "Open.", "Open."},
			file:    written,
			records: records,
			want:    []string{"1", "2", "3", "4", "5"},
		},
		{
			name:    "a paragraph removed from the top",
			source:  []string{"Sign the list.", "Moor the boat.", "Open.", "Open."},
			file:    written,
			records: records,
			want:    []string{"-", "0", "1", "2", "3"}, outdated: true,
		},
		{
			name:    "one added and another removed, so the counts agree",
			source:  []string{"Welcome.", "Call the office.", "Sign the list.", "Open.", "Open."},
			file:    written,
			records: records,
			want:    []string{"1", "2", "-", "3", "4"}, outdated: true,
		},
		{
			name:    "a text rewritten in place below a new paragraph",
			source:  []string{"Welcome.", "Call the office.", "Sign the new list.", "Moor the boat.", "Open.", "Open."},
			file:    written,
			records: records,
			want:    []string{"1", "2", "3", "4", "5"},
		},
		{
			name:    "a translation somebody changed by hand since",
			source:  []string{"Welcome.", "Call the office.", "Sign the list.", "Moor the boat.", "Open.", "Open."},
			file:    []string{"Ring kontoret.", "Skriv under på listen.", "Fortøy båten.", "Åpne.", "Åpen."},
			records: records,
			want:    []string{"1", "2", "3", "4", "5"},
		},
		{
			name:   "a file nobody recorded",
			source: []string{"Welcome.", "Call the office.", "Sign the list.", "Moor the boat.", "Open.", "Open."},
			file:   written,
			want:   []string{"0?", "1?", "2?", "3?", "4?"},
		},
		{
			name:   "a file nobody recorded, with as many texts",
			source: []string{"Call the office.", "Sign the list.", "Moor the boat.", "Open.", "Close."},
			file:   written,
			want:   []string{"0", "1", "2", "3", "4"},
		},
		{
			name:    "the last paragraph removed",
			source:  []string{"Call the office.", "Sign the list.", "Moor the boat.", "Open."},
			file:    written,
			records: records,
			want:    []string{"0", "1", "2", "3", "-"}, outdated: true,
		},
		{
			name:    "a paragraph added at the end",
			source:  []string{"Call the office.", "Sign the list.", "Moor the boat.", "Open.", "Open.", "Welcome."},
			file:    written,
			records: records,
			want:    []string{"0", "1", "2", "3", "4"},
		},
		{
			name:    "two paragraphs in another order",
			source:  []string{"Moor the boat.", "Call the office.", "Sign the list.", "Open.", "Open."},
			file:    written,
			records: records,
			want:    []string{"1", "2", "0", "3", "4"}, outdated: true,
		},
		{
			name:    "a translation somebody added beside a new paragraph",
			source:  []string{"Welcome.", "Call the office.", "Read this.", "And this.", "Sign the list.", "Moor the boat.", "Open.", "Open."},
			file:    []string{"Ring kontoret.", "Signer listen.", "Les dette.", "Fortøy båten.", "Åpne.", "Åpen."},
			records: records,
			want:    []string{"1", "4", "-?", "5", "6", "7"},
		},
		{
			name:    "a translation that reads as two paragraphs",
			source:  []string{"Call the office.", "Sign the list.", "Moor the boat.", "Open.", "Open."},
			file:    []string{"Ring kontoret.", "Signer", "listen.", "Fortøy båten.", "Åpne.", "Åpen."},
			records: records,
			want:    []string{"0", "1?", "-?", "2", "3", "4"},
		},
		{
			name:    "a file written again by hand",
			source:  []string{"Welcome.", "Call the office."},
			file:    []string{"Velkommen.", "Kontakt kontoret."},
			records: records,
			want:    []string{"0", "1"},
		},
		{
			name:    "a text rewritten in place",
			source:  []string{"Call us.", "Sign the list.", "Moor the boat.", "Open.", "Open."},
			file:    written,
			records: records,
			want:    []string{"0", "1", "2", "3", "4"},
		},
		{
			name:    "a block nobody recorded, in a file that translates every text",
			source:  []string{"Call the office.", "Sign the list."},
			file:    []string{"Ring kontoret.", "Bind fast båten.", "Signer listen."},
			records: records,
			want:    []string{"0", "-", "1"}, outdated: true,
		},
		{
			name:    "a block nobody recorded, and a text without a translation elsewhere",
			source:  []string{"Call the office.", "Sign the list.", "Welcome."},
			file:    []string{"Ring kontoret.", "Bind fast båten.", "Signer listen."},
			records: records,
			want:    []string{"0", "-?", "1"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var blocks []*model.Block
			for _, s := range tc.source {
				blocks = append(blocks, texts(s, ""))
			}
			now := document(blocks...)
			paired := make([]int, len(tc.file))
			for i := range paired {
				paired[i] = reconcile.Lost
				if i < len(blocks) {
					paired[i] = i
				}
			}
			units := make([]string, len(tc.file))
			for i := range units {
				units[i] = fmt.Sprintf("p#%d", i+1)
			}
			got := state.PairTranslations(recorded(tc.records), now, state.Translated{
				Units: units, Paired: paired,
				Revision: func(i int) string { return model.RunsRevision(model.Variant("nb"), text(tc.file[i])) },
			})
			var places []string
			for i, at := range got.At {
				switch {
				case at == reconcile.Lost && got.Guess[i]:
					places = append(places, "-?")
				case at == reconcile.Lost:
					places = append(places, "-")
				case got.Guess[i]:
					places = append(places, fmt.Sprintf("%d?", at))
				default:
					places = append(places, strconv.Itoa(at))
				}
			}
			assert.Equal(t, tc.want, places)
			assert.Equal(t, tc.outdated, got.Outdated, "outdated")
		})
	}
}

// A file that holds its source beside each translation, such as a .kbf.json,
// says itself what each was made from, also where the project has no record.
func TestPairTranslations_AFileWithItsSource(t *testing.T) {
	type entry struct{ key, source string }
	list := func(entries ...entry) state.Document {
		doc := state.Document{Read: func(i int) state.Reading { return state.ReadSource(texts(entries[i].source, ""), "en") }}
		for _, e := range entries {
			doc.Units = append(doc.Units, e.key)
		}
		return doc
	}
	const lost = reconcile.Lost
	office, sign, moor := entry{"k1", "Call the office."}, entry{"k2", "Sign the list."}, entry{"k3", "Moor the boat."}
	tests := []struct {
		name         string
		source, file []entry
		paired       []int
		want         []int
		outdated     bool
	}{
		{"nothing changed", []entry{office, sign, moor}, []entry{office, sign, moor}, []int{0, 1, 2}, []int{0, 1, 2}, false},
		{"a text added", []entry{office, {"k4", "Welcome."}, sign, moor}, []entry{office, sign, moor}, []int{0, 2, 3}, []int{0, 2, 3}, false},
		{"a text removed", []entry{office, moor}, []entry{office, sign, moor}, []int{0, lost, 1}, []int{0, lost, 1}, true},
		{"a text rewritten under a key of its own", []entry{office, {"k4", "Read the list."}, moor}, []entry{office, sign, moor}, []int{0, 1, 2}, []int{0, lost, 2}, true},
		{"a text rewritten under its key", []entry{office, {"k2", "Read the list."}, moor}, []entry{office, sign, moor}, []int{0, 1, 2}, []int{0, 1, 2}, false},
		{"keys that count the texts", []entry{{"p1", "Welcome."}, {"p2", "Sign the list."}, {"p3", "Moor the boat."}}, []entry{{"p1", "Sign the list."}, {"p2", "Moor the boat."}}, []int{0, 1}, []int{1, 2}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			file := list(tc.file...)
			got := state.PairTranslations(recorded(nil), list(tc.source...), state.Translated{
				Units: file.Units, Paired: tc.paired,
				Revision: func(int) string { return "" },
				Source:   file.Read,
			})
			assert.Equal(t, tc.want, got.At)
			assert.NotContains(t, got.Guess, true)
			assert.Equal(t, tc.outdated, got.Outdated)
		})
	}
}

// In a format that names each text by a key, two texts with one key belong
// together, a file that lacks a key is no guess, and the translation of a
// renamed key goes with its text.
func TestPairTranslations_Keys(t *testing.T) {
	list := func(entries ...string) state.Document {
		doc := state.Document{Read: func(i int) state.Reading {
			_, text, _ := strings.Cut(entries[i], "=")
			return state.ReadSource(texts(text, ""), "en")
		}}
		for _, e := range entries {
			key, _, _ := strings.Cut(e, "=")
			doc.Units = append(doc.Units, key)
		}
		return doc
	}
	revision := func(s string) string { return model.RunsRevision(model.Variant("nb"), text(s)) }
	// made is the record of a file with a translation of each text.
	made := func(entries ...string) []state.UnitState {
		var out []state.UnitState
		doc := list(entries...)
		for i, unit := range doc.Units {
			_, source, _ := strings.Cut(entries[i], "=")
			out = append(out, state.UnitState{Unit: unit, Basis: doc.Read(i).Basis, Revision: revision("nb " + source)})
		}
		return out
	}
	const lost = reconcile.Lost
	tests := []struct {
		name     string
		source   []string
		file     []string
		records  []state.UnitState
		want     []int
		outdated bool
		guess    bool
	}{
		{"nothing is recorded, and the source has one more", []string{"a=A", "n=N", "b=B"}, []string{"a=nb A", "b=nb B"}, nil, []int{0, 2}, false, false},
		{"nothing is recorded, and the file has one more", []string{"a=A"}, []string{"a=nb A", "a_few=nb As"}, nil, []int{0, lost}, false, false},
		{"a key renamed", []string{"a=A", "c=B"}, []string{"a=nb A", "b=nb B"}, made("a=A", "b=B"), []int{0, 1}, true, false},
		{"a key renamed and another removed", []string{"c=B", "d=D"}, []string{"a=nb A", "b=nb B", "d=nb D"}, made("a=A", "b=B", "d=D"), []int{lost, 0, 1}, true, false},
		{"a key removed and another added in its place", []string{"a=A", "c=C"}, []string{"a=nb A", "b=nb B"}, made("a=A", "b=B"), []int{0, lost}, true, false},
		{"two keys with one text, one of them renamed", []string{"a=Open", "c=Open"}, []string{"a=nb Open", "b=nb Open"}, made("a=Open", "b=Open"), []int{0, 1}, true, false},
		{"two texts that changed keys stay with their keys", []string{"a=B", "b=A"}, []string{"a=nb A", "b=nb B"}, made("a=A", "b=B"), []int{0, 1}, false, false},
		{"an item added to a list", []string{"title=T", "steps[0]=N", "steps[1]=A", "steps[2]=B"}, []string{"title=nb T", "steps[0]=nb A", "steps[1]=nb B"}, made("title=T", "steps[0]=A", "steps[1]=B"), []int{0, 2, 3}, false, false},
		{"an item removed from a list", []string{"steps[0].name=B", "title=T"}, []string{"steps[0].name=nb A", "steps[1].name=nb B", "title=nb T"}, made("steps[0].name=A", "steps[1].name=B", "title=T"), []int{lost, 0, 1}, true, false},
		{"an item added to a list nothing is recorded of", []string{"title=T", "steps[0]=N", "steps[1]=A"}, []string{"title=nb T", "steps[0]=nb A"}, nil, []int{0, 1}, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			source, file := list(tc.source...), list(tc.file...)
			at := map[string]int{}
			for i, unit := range source.Units {
				at[unit] = i
			}
			paired := make([]int, len(file.Units))
			for i, unit := range file.Units {
				paired[i] = lost
				if place, ok := at[unit]; ok {
					paired[i] = place
				}
			}
			got := state.PairTranslations(recorded(tc.records), source, state.Translated{
				Units: file.Units, Paired: paired, Keyed: true,
				Revision: func(i int) string {
					_, target, _ := strings.Cut(tc.file[i], "=")
					return revision(target)
				},
			})
			assert.Equal(t, tc.want, got.At)
			assert.Equal(t, tc.guess, slices.Contains(got.Guess, true))
			assert.Equal(t, tc.outdated, got.Outdated)
		})
	}
}

// MadeHere takes from somebody else's translations the ones a file holds, of the
// texts the document holds.
func TestMadeHere(t *testing.T) {
	source := document(texts("Call the office.", ""), texts("Sign the list.", ""), texts("Open.", ""), texts("Open", ""))
	theirs := func(source string, target []model.Run) state.UnitState {
		r := state.ReadSource(texts(source, ""), "en")
		return state.UnitState{Unit: "p#9", Basis: r.Basis, ContentHash: r.ContentHash,
			Revision: model.RunsRevision(model.Variant("nb"), target), TargetHash: state.TargetHash(model.RunsText(target))}
	}
	of := func(source string) string { return state.ReadSource(texts(source, ""), "en").Basis }
	tests := []struct {
		name string
		made []state.UnitState
		held []model.Run
		want []string
	}{
		{"nothing is known", nil, text("Ring kontoret."), nil},
		{"a translation the file holds", []state.UnitState{theirs("Sign the list.", text("Signer listen."))}, text("Signer listen."), []string{of("Sign the list.")}},
		{"a translation the file does not hold", []state.UnitState{theirs("Sign the list.", text("Signer listen."))}, text("Skriv under."), nil},
		{"a translation of a text the document does not hold", []state.UnitState{theirs("Moor the boat.", text("Fortøy båten."))}, text("Fortøy båten."), nil},
		{"the same words with a code of another name", []state.UnitState{theirs("Sign the list.", linked("Signer ", "listen", "https://a.example"))},
			linked("Signer ", "listen", "https://b.example"), []string{of("Sign the list.")}},
		{"the same words for two texts, with codes of other names", []state.UnitState{
			theirs("Open.", linked("Åpne ", "nå", "https://a.example")), theirs("Open", linked("Åpne ", "nå", "https://c.example")),
		}, linked("Åpne ", "nå", "https://b.example"), nil},
		{"one translation of two texts", []state.UnitState{theirs("Open.", text("Åpne")), theirs("Open", text("Åpne"))}, text("Åpne"), []string{of("Open."), of("Open")}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			revision := model.RunsRevision(model.Variant("nb"), tc.held)
			got := state.MadeHere(tc.made, source, state.Translated{Units: []string{"p#1"}, Paired: []int{0},
				Revision: func(int) string { return revision },
			}, func(int) string { return state.TargetHash(model.RunsText(tc.held)) })
			var bases []string
			for _, u := range got {
				assert.Equal(t, revision, u.Revision)
				assert.Empty(t, u.Unit, "it says nothing of the shape the file has")
				bases = append(bases, u.Basis)
			}
			assert.Equal(t, tc.want, bases)
		})
	}
}

// A translation of a text whose only change is an inline code belongs to that
// text still, though a decision on it no longer holds.
func TestPairTranslations_ALinkThatMoved(t *testing.T) {
	was := document(pair(linked("Read the ", "guide", "https://a.example"), linked("Les ", "guiden", "https://a.example")))
	r := was.Read(0)
	records := []state.UnitState{{Unit: "p#1", Basis: r.Basis, ContentHash: r.ContentHash, Revision: r.Revision}}
	now := document(texts("Welcome.", ""), pair(linked("Read the ", "guide", "https://b.example"), nil))

	got := state.PairTranslations(recorded(records), now, state.Translated{Units: []string{"p#1"}, Paired: []int{0}, Revision: func(int) string { return r.Revision }})
	assert.Equal(t, []int{1}, got.At)
}

// BenchmarkPairTranslations pairs the translation of a sheet of answers with a
// source that lost some of its rows: few texts, each of them many times.
func BenchmarkPairTranslations(b *testing.B) {
	const rows, gone = 20_000, 1_000
	answers := []string{"Yes", "No", "No"}
	var source state.Document
	var file state.Translated
	var records []state.UnitState
	readings := map[string]state.Reading{}
	for _, a := range answers {
		readings[a] = state.ReadSource(texts(a, "nb "+a), "en")
	}
	var kept, held []string
	for i := range rows {
		answer, key := answers[i%len(answers)], "B"+strconv.Itoa(i+1)
		r := readings[answer]
		target := model.RunsRevision(model.Variant("nb"), text("nb "+answer))
		records = append(records, state.UnitState{Unit: key, Basis: r.Basis, ContentHash: r.ContentHash, Revision: target})
		file.Units, held = append(file.Units, key), append(held, target)
		if i < rows/2 || i >= rows/2+gone {
			source.Units, kept = append(source.Units, "B"+strconv.Itoa(len(kept)+1)), append(kept, answer)
		}
		file.Paired = append(file.Paired, i)
		if i >= rows-gone {
			file.Paired[i] = reconcile.Lost
		}
	}
	source.Read = func(i int) state.Reading { return readings[kept[i]] }
	file.Revision = func(i int) string { return held[i] }
	for b.Loop() {
		state.PairTranslations(recorded(records), source, file)
	}
}

// A record written since under the key a text had hides what was recorded of the
// text. The writes before it still say where its translation belongs, and are
// read only when the latest ones do not settle the pairs.
func TestPairTranslations_AnEarlierWrite(t *testing.T) {
	document := func(sources ...string) state.Document {
		doc := state.Document{Read: func(i int) state.Reading { return state.ReadSource(texts(sources[i], ""), "en") }}
		for i := range sources {
			doc.Units = append(doc.Units, fmt.Sprintf("p#%d", i+1))
		}
		return doc
	}
	wrote := func(unit, source, translation string) state.UnitState {
		r := state.ReadSource(texts(source, ""), "en")
		return state.UnitState{Unit: unit, Basis: r.Basis, ContentHash: r.ContentHash,
			Revision: model.RunsRevision(model.Variant("nb"), text(translation))}
	}
	pair := func(source state.Document, held ...string) (got state.Paired, earlier int) {
		file := state.Translated{Revision: func(i int) string { return model.RunsRevision(model.Variant("nb"), text(held[i])) }}
		for i := range held {
			file.Units, file.Paired = append(file.Units, fmt.Sprintf("p#%d", i+1)), append(file.Paired, i)
		}
		got = state.PairTranslations(state.Records{
			Latest: func() []state.UnitState {
				return []state.UnitState{wrote("p#1", "Wear a vest.", "Ta på vest."), wrote("p#2", "Sign the list.", "Signer listen.")}
			},
			Earlier: func() []state.UnitState {
				earlier++
				return []state.UnitState{wrote("p#1", "Moor the boat.", "Fortøy båten.")}
			},
		}, source, file)
		return got, earlier
	}

	got, earlier := pair(document("Wear a vest.", "Moor the boat.", "Sign the list."), "Fortøy båten.", "Signer listen.")
	assert.Equal(t, []int{1, 2}, got.At)
	assert.Equal(t, []bool{false, false}, got.Guess)
	assert.Equal(t, 1, earlier)

	got, earlier = pair(document("Wear a vest.", "Sign the list."), "Ta på vest.", "Signer listen.")
	assert.Equal(t, []int{0, 1}, got.At)
	assert.Zero(t, earlier, "the latest records settle it")
}
