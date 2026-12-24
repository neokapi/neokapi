package state_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/state"
)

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
		// want is the text each block of the file belongs to.
		want []string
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
			want:    []string{"-", "0", "1", "2", "3"},
		},
		{
			name:    "one added and another removed, so the counts agree",
			source:  []string{"Welcome.", "Call the office.", "Sign the list.", "Open.", "Open."},
			file:    written,
			records: records,
			want:    []string{"1", "2", "-", "3", "4"},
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
			want:   []string{"0", "1", "2", "3", "4"},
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
			got := state.PairTranslations(tc.records, now, state.Translated{
				Units: units, Paired: paired,
				Revision: func(i int) string { return model.RunsRevision(model.Variant("nb"), text(tc.file[i])) },
			})
			var places []string
			for _, i := range got {
				if i == reconcile.Lost {
					places = append(places, "-")
					continue
				}
				places = append(places, string(rune('0'+i)))
			}
			assert.Equal(t, tc.want, places)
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

	got := state.PairTranslations(records, now, state.Translated{Units: []string{"p#1"}, Paired: []int{0}, Revision: func(int) string { return r.Revision }})
	assert.Equal(t, []int{1}, got)
}
