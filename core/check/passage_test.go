package check

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

func TestPassageMarks(t *testing.T) {
	at := change.Ref{Doc: "a.md", Block: "u-1", Edition: model.Variant("nb")}
	span := model.RangeAnchorForBytes([]model.Run{model.TextR("en case")}, 3, 7)
	find := "case"
	fix := &change.Op{Kind: change.KindReplaceText, At: at, IfMatch: "r:0123456789abcdef",
		Body: &change.ReplaceText{Edits: []change.TextEdit{{Find: &find, Text: "sak"}}}}
	got := PassageMarks(at, []Diagnostic{
		{Rule: "terms.vocabulary", Check: "terms", Fails: true, Message: `Forbidden term "case" found`, Suggestion: "sak",
			Location: Location{Anchor: &span}, Metadata: map[string]string{"concept_id": "c-case"}, Fix: fix},
		{Rule: "voice.tone", Check: "voice", Message: "Too formal", Suggested: true},
		{Rule: "placeholder.missing", Check: "placeholder", Fails: true, Message: "A placeholder is missing"},
	})
	ref := passage.Address{Ref: at}
	assert.Equal(t, []passage.Mark{
		{Kind: passage.MarkTerm, ID: "c-case", Ref: ref, Span: &span, State: "avoid", Fails: true, Title: `Forbidden term "case" found`, Suggestion: "sak", Fix: fix},
		{Kind: passage.MarkVoice, ID: "voice.tone", Ref: ref, Suggested: true, Title: "Too formal"},
		{Kind: passage.MarkFinding, ID: "placeholder.missing", Ref: ref, Fails: true, Title: "A placeholder is missing"},
	}, got)
}

// A finding's anchor covers the words of the document's own text, also for a
// finding on a translation, so one with an anchor is drawn there and one
// without on the translation as a whole.
func TestTranslationMarks(t *testing.T) {
	nb := model.Variant("nb")
	span := model.RangeAnchorForBytes([]model.Run{model.TextR("a case")}, 2, 6)
	got := TranslationMarks("u-1", nb, []Diagnostic{
		{Rule: "terms.vocabulary", Check: "terms", Message: `"case" is not rendered as "sak"`, Location: Location{Anchor: &span}},
		{Rule: "placeholder.missing", Check: "placeholder", Fails: true, Message: "A placeholder is missing"},
	})
	require.Len(t, got, 2)
	assert.Equal(t, passage.Address{Block: "u-1"}, got[0].Ref)
	assert.Equal(t, &span, got[0].Span)
	assert.Equal(t, passage.Address{Block: "u-1", Edition: nb}, got[1].Ref)
	assert.Nil(t, got[1].Span)
}

func TestPassageAddress(t *testing.T) {
	at := change.Ref{Doc: "a.md", Block: "u-1"}
	runs := []model.Run{model.TextR("a case, and a case")}
	second := model.RangeAnchorForBytes(runs, 14, 18)
	whole := model.Anchor{Kind: model.AnchorBlock}

	assert.Equal(t, passage.Address{Ref: at, Words: "case", Occurrence: 2},
		PassageAddress(at, runs, Diagnostic{Location: Location{Anchor: &second}}))
	assert.Equal(t, passage.Address{Ref: at}, PassageAddress(at, runs, Diagnostic{}))
	assert.Equal(t, passage.Address{Ref: at},
		PassageAddress(at, runs, Diagnostic{Location: Location{Anchor: &whole}}))
}
