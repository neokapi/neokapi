package check

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

func TestPassageMarks(t *testing.T) {
	at := change.Ref{Doc: "a.md", Block: "u-1", Edition: model.Variant("nb")}
	span := model.RangeAnchorForBytes([]model.Run{model.TextR("en case")}, 3, 7)
	got := PassageMarks(at, []Diagnostic{
		{Rule: "terms.vocabulary", Check: "terms", Fails: true, Message: `Forbidden term "case" found`, Suggestion: "sak",
			Location: Location{Anchor: &span}, Metadata: map[string]string{"concept_id": "c-case"}},
		{Rule: "voice.tone", Check: "voice", Message: "Too formal", Suggested: true},
		{Rule: "placeholder.missing", Check: "placeholder", Fails: true, Message: "A placeholder is missing"},
	})
	ref := passage.Address{Ref: at}
	assert.Equal(t, []passage.Mark{
		{Kind: passage.MarkTerm, ID: "c-case", Ref: ref, Span: &span, State: "avoid", Fails: true, Title: `Forbidden term "case" found`, Suggestion: "sak"},
		{Kind: passage.MarkVoice, ID: "voice.tone", Ref: ref, Suggested: true, Title: "Too formal"},
		{Kind: passage.MarkFinding, ID: "placeholder.missing", Ref: ref, Fails: true, Title: "A placeholder is missing"},
	}, got)
}
