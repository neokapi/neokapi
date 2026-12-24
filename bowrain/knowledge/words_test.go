package knowledge

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// wordsConcept is a concept with an English term in use and a proposed
// Norwegian one.
func wordsConcept() termtypes.Concept {
	return termtypes.Concept{
		ID: "c", Definition: "a place ships tie up",
		Terms: []termtypes.Term{
			{Text: "wharf", Locale: "en", Status: model.TermApproved, Forms: []string{"wharves"}},
			{Text: "brygge", Locale: "nb", Status: model.TermProposed},
		},
	}
}

func TestSameWords(t *testing.T) {
	tests := []struct {
		name string
		edit func(*termtypes.Concept)
		same bool
	}{
		{"nothing", func(*termtypes.Concept) {}, true},
		{"the order of terms", func(c *termtypes.Concept) { c.Terms[0], c.Terms[1] = c.Terms[1], c.Terms[0] }, true},
		{"a note", func(c *termtypes.Concept) { c.Terms[0].Note = "singular" }, true},
		{"the domain", func(c *termtypes.Concept) { c.Domain = "harbours" }, true},
		{"the advisory mark", func(c *termtypes.Concept) { c.Advisory = true }, true},
		{"the scope", func(c *termtypes.Concept) { c.ProjectID, c.Properties = "p", map[string]string{"k": "v"} }, true},
		{"a proposed term comes into use", func(c *termtypes.Concept) { c.Terms[1].Status = model.TermPreferred }, true},
		{"a proposed term is declined", func(c *termtypes.Concept) { c.Terms = c.Terms[:1] }, true},

		{"the definition", func(c *termtypes.Concept) { c.Definition = "a landing" }, false},
		{"a term's text", func(c *termtypes.Concept) { c.Terms[0].Text = "quay" }, false},
		{"a term's language", func(c *termtypes.Concept) { c.Terms[0].Locale = "en-GB" }, false},
		{"a form", func(c *termtypes.Concept) { c.Terms[0].Forms = []string{"wharfs"} }, false},
		{"a new term", func(c *termtypes.Concept) {
			c.Terms = append(c.Terms, termtypes.Term{Text: "Kai", Locale: "de", Status: model.TermProposed})
		}, false},
		{"a term in use is removed", func(c *termtypes.Concept) { c.Terms = c.Terms[1:] }, false},
		{"a term in use is forbidden", func(c *termtypes.Concept) { c.Terms[0].Status = model.TermForbidden }, false},
		{"a proposed term is forbidden", func(c *termtypes.Concept) { c.Terms[1].Status = model.TermForbidden }, false},
		{"a competitor's name", func(c *termtypes.Concept) { c.Terms[0].CompetitorTerm = true }, false},
		{"do not translate", func(c *termtypes.Concept) { c.DoNotTranslate = true }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			edited := wordsConcept()
			tt.edit(&edited)
			assert.Equal(t, tt.same, SameWords(wordsConcept(), edited))
		})
	}
}

func TestWordsOp(t *testing.T) {
	op := func(seq int64, by string, kind OpType, payload any) *ChangeSetOp {
		t.Helper()
		body, err := json.Marshal(payload)
		require.NoError(t, err)
		return &ChangeSetOp{Seq: seq, Op: kind, Payload: body, CreatedBy: by}
	}
	update := func(seq int64, by string, term termtypes.Term) *ChangeSetOp {
		return op(seq, by, OpTermUpdate, TermUpdatePayload{ConceptID: "c", Locale: "en", Text: "wharf", Term: term})
	}
	held := wordsConcept()
	noted := held.Terms[0]
	noted.Note = "singular"
	formed := held.Terms[0]
	formed.Forms = []string{"wharfs"}
	formedNoted := formed
	formedNoted.Note = "singular"
	status := func(seq int64, by string, locale model.LocaleID, text string, from, to model.TermStatus) *ChangeSetOp {
		return op(seq, by, OpTermStatus, TermStatusPayload{ConceptID: "c", Locale: locale, Text: text, From: from, To: to})
	}
	quay := termtypes.Term{Text: "quay", Locale: "en", Status: model.TermProposed}
	definition, domain := "a landing", "harbours"
	tests := []struct {
		name   string
		ops    []*ChangeSetOp
		before *termtypes.Concept
		want   string
	}{
		{"no ops", nil, &held, ""},
		{"another concept's op", []*ChangeSetOp{op(1, "ann", OpTermAdd, TermAddPayload{ConceptID: "other"})}, &held, ""},
		{"the last op of two, in any order", []*ChangeSetOp{
			op(2, "bo", OpTermAdd, TermAddPayload{ConceptID: "c", Term: quay}),
			op(1, "ann", OpConceptCreate, ConceptCreatePayload{Concept: held}),
		}, &held, "bo"},
		{"a definition", []*ChangeSetOp{op(1, "ann", OpConceptUpdate, ConceptUpdatePayload{ConceptID: "c", Definition: &definition})}, &held, "ann"},
		{"a domain", []*ChangeSetOp{op(1, "ann", OpConceptUpdate, ConceptUpdatePayload{ConceptID: "c", Domain: &domain})}, &held, ""},
		{"a proposed term preferred", []*ChangeSetOp{status(1, "ann", "nb", "brygge", model.TermProposed, model.TermPreferred)}, &held, ""},
		{"a proposed term of the same change preferred", []*ChangeSetOp{
			op(1, "ann", OpTermAdd, TermAddPayload{ConceptID: "c", Term: quay}),
			status(2, "bo", "en", "quay", model.TermProposed, model.TermPreferred),
		}, &held, "ann"},
		{"a proposed term preferred, with nothing recorded before", []*ChangeSetOp{status(1, "ann", "nb", "brygge", model.TermProposed, model.TermPreferred)}, nil, ""},
		{"a term forbidden", []*ChangeSetOp{status(1, "ann", "en", "wharf", model.TermApproved, model.TermForbidden)}, &held, "ann"},
		{"a note, after the words", []*ChangeSetOp{update(1, "ann", formed), update(2, "bo", formedNoted)}, &held, "ann"},
		{"forms put back as they were", []*ChangeSetOp{update(1, "ann", formed), update(2, "bo", noted)}, &held, "bo"},
		{"a note alone", []*ChangeSetOp{update(1, "ann", noted)}, &held, ""},
		{"a note on a term named in another case", []*ChangeSetOp{
			op(1, "ann", OpTermUpdate, TermUpdatePayload{ConceptID: "c", Locale: "en", Text: "WHARF", Term: noted}),
		}, &held, ""},
		{"a note on a term the same change made", []*ChangeSetOp{
			op(1, "ann", OpConceptCreate, ConceptCreatePayload{Concept: held}), update(2, "bo", noted),
		}, &termtypes.Concept{}, "ann"},
		{"a note, where the concept did not exist before its words", []*ChangeSetOp{update(1, "ann", noted)}, &termtypes.Concept{}, ""},
		{"a term the concept did not hold", []*ChangeSetOp{
			op(1, "ann", OpTermUpdate, TermUpdatePayload{ConceptID: "c", Locale: "en", Text: "quay", Term: quay}),
		}, &held, "ann"},
		{"a note on a term nothing recorded before", []*ChangeSetOp{update(1, "ann", noted)}, nil, "ann"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := WordsOp(t.Context(), OpsByConcept(tt.ops)["c"], "c", tt.before)
			if tt.want == "" {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tt.want, got.CreatedBy)
		})
	}
}
