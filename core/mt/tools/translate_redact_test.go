package tools_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/mt/tools"
	"github.com/neokapi/neokapi/core/redaction"
	coretools "github.com/neokapi/neokapi/core/tools"
	mtprovider "github.com/neokapi/neokapi/providers/mt"
)

// A machine-translation engine reads a redacted block with each withheld
// value as a placeholder element, never the value and never a gap. The engine
// keeps the element, it maps back to the placeholder by position, and
// unredact restores the value.
func TestMTTranslate_ReadsAWithheldValueAsAPlaceholderElement(t *testing.T) {
	redact, err := coretools.NewRedactTool(&coretools.RedactConfig{
		Detectors: []string{coretools.DetectRules},
		Rules:     []redaction.Rule{{Term: "Ada Lovelace", Category: redaction.CategoryPerson}},
	})
	require.NoError(t, err)
	unredact, err := coretools.NewUnredactTool(&coretools.UnredactConfig{})
	require.NoError(t, err)

	mock := newMock("mock")
	mock.translateFn = func(_ context.Context, req mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
		// An engine that keeps the markup and translates the words around it.
		return &mtprovider.TranslateResponse{Translation: "FR " + req.Source}, nil
	}
	tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{SourceLocale: model.LocaleEnglish, TargetLocale: model.LocaleFrench})

	b := model.NewBlock("b1", "Write to Ada Lovelace today.")
	b.SourceLocale = model.LocaleEnglish
	b.Translatable = true
	part := processPart(t, redact, &model.Part{Type: model.PartBlock, Resource: b})
	part = processPart(t, tl, part)
	assert.Equal(t, `Write to <span data-type="redaction:person" data-kid="prdx1"></span> today.`, mock.lastRequest.Source,
		"the engine reads a placeholder element where the value was")
	part = processPart(t, unredact, part)
	assert.Equal(t, "FR Write to Ada Lovelace today.", part.Resource.(*model.Block).TargetText(model.LocaleFrench))
}

// Nothing an engine is sent holds a withheld value: formatting inside the value
// splits it into placeholders, and a text that still shows the value, in what a
// nested text stands for, is not sent. The run names that text by its place.
func TestMTTranslate_SendsNoTextThatHoldsAWithheldValue(t *testing.T) {
	text := func(s string) model.Run { return model.TextR(s) }
	bold := func(s string) []model.Run {
		return []model.Run{
			{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold", Data: "<b>"}},
			text(s),
			{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold", Data: "</b>"}},
		}
	}
	link := []model.Run{
		{PcOpen: &model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: `<a title="Ada Lovelace">`, Attrs: map[string]string{"title": "Ada Lovelace"}}},
		text("her"),
		{PcClose: &model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "</a>"}},
	}
	nested := []model.Run{{Sub: &model.SubRun{ID: "s1", Ref: "b2", Equiv: "Ada Lovelace"}}}
	for name, tc := range map[string]struct {
		runs []model.Run
		held bool
	}{
		"plain":                       {runs: []model.Run{text("Write to Ada Lovelace today.")}},
		"formatting inside the value": {runs: append([]model.Run{text("Write to Ada ")}, bold("Lovelace")...)},
		"the title of a link":         {runs: append([]model.Run{text("Write to ")}, link...)},
		"a nested text":               {runs: append([]model.Run{text("Write to ")}, nested...), held: true},
		"a plural": {runs: []model.Run{{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
			model.PluralOne:   append([]model.Run{text("a letter to Ada ")}, bold("Lovelace")...),
			model.PluralOther: {text("letters to Ada Lovelace")},
		}}}}},
		"a plural with a nested text": {held: true, runs: []model.Run{{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
			model.PluralOne:   {text("one letter")},
			model.PluralOther: append([]model.Run{text("letters to ")}, nested...),
		}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			redact, err := coretools.NewRedactTool(&coretools.RedactConfig{
				Detectors: []string{coretools.DetectRules},
				Rules:     []redaction.Rule{{Term: "Ada Lovelace", Category: redaction.CategoryPerson}},
			})
			require.NoError(t, err)
			var sent []string
			mock := newMock("mock")
			mock.translateFn = func(_ context.Context, req mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
				sent = append(sent, req.Source)
				return &mtprovider.TranslateResponse{Translation: "FR " + req.Source}, nil
			}
			tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{SourceLocale: model.LocaleEnglish, TargetLocale: model.LocaleFrench})

			b := model.NewBlock("b1", "")
			b.SetSourceRuns(tc.runs)
			b.SourceLocale = model.LocaleEnglish
			b.Translatable = true
			part := processPart(t, redact, &model.Part{Type: model.PartBlock, Resource: b})
			processPart(t, tl, part)
			for _, s := range sent {
				assert.NotContains(t, s, "Lovelace")
			}
			if !tc.held {
				assert.NotEmpty(t, sent)
				assert.Empty(t, tl.LeftOut())
				return
			}
			require.Len(t, tl.LeftOut(), 1)
			assert.Equal(t, "block 1: the request still contains a value a redaction rule withholds, so kapi did not send it", tl.LeftOut()[0].Error())
			assert.False(t, b.HasTarget(model.LocaleFrench), "the text stays owed")
		})
	}
}
