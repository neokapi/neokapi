package tools_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/redaction/redactiontest"
	"github.com/neokapi/neokapi/core/tools"
)

// Redact replaces a value in every form a text can write it, as plain text and
// in a text that is JSON, and unredact puts back what stood there.
func TestRedact_ReplacesAValueInEveryWrittenForm(t *testing.T) {
	for _, f := range redactiontest.Forms {
		payload, err := json.Marshal(map[string]string{"text": f.Sentence()})
		require.NoError(t, err)
		for name, text := range map[string]string{f.Name: f.Sentence(), f.Name + ", in JSON": string(payload)} {
			t.Run(name, func(t *testing.T) {
				redact, err := tools.NewRedactTool(&tools.RedactConfig{Detectors: []string{tools.DetectRules}, Rules: redactiontest.Rules(), SourceLocale: "en", WholeBlock: true})
				require.NoError(t, err)
				unredact, err := tools.NewUnredactTool(&tools.UnredactConfig{})
				require.NoError(t, err)

				b := model.NewBlock("b1", text)
				b.SourceLocale = "en"
				b.SetTargetText("fr", "Voir "+text)
				b = processPart(t, redact, &model.Part{Type: model.PartBlock, Resource: b}).Resource.(*model.Block)
				for _, runs := range [][]model.Run{b.SourceRuns(), b.TargetRuns("fr")} {
					shown, tokens := redaction.VisibleText(runs)
					assert.False(t, redactiontest.Shows(shown), "%q", shown)
					assert.Len(t, tokens, 1, "one token stands for all of the value")
				}
				b = processPart(t, unredact, &model.Part{Type: model.PartBlock, Resource: b}).Resource.(*model.Block)
				assert.Equal(t, text, b.SourceText())
				assert.Equal(t, "Voir "+text, model.RunsText(b.TargetRuns("fr")))
			})
		}
	}
}

// An extractor names a value with a plain space where the text breaks the line
// or has a no-break space.
func TestRedact_WithholdsAnEntityTheTextWritesAnotherWay(t *testing.T) {
	for _, text := range []string{"See Jane\nQuimby today", "See Jane\u00a0Quim\u00adby today"} {
		redact, err := tools.NewRedactTool(&tools.RedactConfig{Detectors: []string{tools.DetectEntities}})
		require.NoError(t, err)
		b := model.NewBlock("b1", text)
		b.AddOverlaySpan(model.OverlayEntity, model.Span{
			ID: "e0", Range: model.RangeAnchorForBytes(b.SourceRuns(), 4, 15),
			Value: &model.EntityAnnotation{Text: "Jane Quimby", Type: model.EntityPerson},
		})
		b = processPart(t, redact, &model.Part{Type: model.PartBlock, Resource: b}).Resource.(*model.Block)
		shown, _ := redaction.VisibleText(b.SourceRuns())
		assert.Equal(t, "See [REDACTED:Person] today", shown)
	}
}
