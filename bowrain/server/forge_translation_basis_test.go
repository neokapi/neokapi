package server

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// The record of a push names the source a translation was made from under no
// language, and most formats declare none for their texts. The revision is
// taken under the project's language, so a delivery reads it as made for the
// text it was made for, and for no other.
func TestTranslationOf_ABasisAPushRecorded(t *testing.T) {
	link := func(text, url string) []model.Run {
		return []model.Run{
			{PcOpen: &model.PcOpenRun{ID: "1", Type: "link", Data: "[", Attrs: map[string]string{"href": url}}},
			{Text: &model.TextRun{Text: text}},
			{PcClose: &model.PcCloseRun{ID: "1", Type: "link", Data: "](" + url + ")"}},
		}
	}
	text := func(runs []model.Run) *model.Block {
		b := &model.Block{ID: "b", Translatable: true}
		b.SetSourceRuns(runs)
		return b
	}
	present := link("Read on", "https://acme.example/b")
	french := link("Lire la suite", "https://acme.example/a")
	for name, tc := range map[string]struct {
		madeFor []model.Run
		want    []model.Run
		current bool
	}{
		"the present text":                 {madeFor: present, want: french, current: true},
		"the same words with another link": {madeFor: link("Read on", "https://acme.example/a"), want: link("Lire la suite", "https://acme.example/b"), current: true},
		"other words":                      {madeFor: link("Read more", "https://acme.example/a")},
	} {
		t.Run(name, func(t *testing.T) {
			b := text(present)
			b.SetTargetEdition(model.Variant("fr"), model.Edition{
				Runs: french, Derived: &model.Derivation{Rev: venue.SourceRevision(text(tc.madeFor), "en")},
			})
			sb := &venue.StoredBlock{Block: b, SourceRevision: venue.SourceRevision(b, "en")}
			runs, current := translationOf(sb, "fr", "en", venue.UnitDecision{})
			assert.Equal(t, tc.want, runs)
			assert.Equal(t, tc.current, current)
		})
	}
}
