package xliff_test

import (
	"bytes"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/xliff"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A block written with no skeleton, as one converted from another format is,
// keeps its inline codes in the source and the target, and they read back as
// codes. The fresh emission wrote text runs only, so "Hello {name}!" became
// "Hello !".
func TestWriter_FreshEmissionWritesInlineCodes(t *testing.T) {
	ctx := t.Context()
	ph := model.PhR(model.PlaceholderRun{ID: "1", Type: "code", Data: "{name}"})
	b := model.NewRunsBlock("greet", []model.Run{model.TextR("Hello "), ph, model.TextR("!")})
	b.SourceLocale = model.LocaleEnglish
	b.SetTargetRuns("fr", []model.Run{model.TextR("Bonjour "), ph, model.TextR(" !")})

	writer := xliff.NewWriter()
	writer.SetLocale("fr")
	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))
	require.NoError(t, writer.Write(ctx, testutil.PartsToChannel([]*model.Part{{Type: model.PartBlock, Resource: b}})))
	require.NoError(t, writer.Close())
	out := buf.String()
	assert.Contains(t, out, `<source>Hello <ph id="1">{name}</ph>!</source>`)
	assert.Contains(t, out, `<target>Bonjour <ph id="1">{name}</ph> !</target>`)

	back := readBlocks(t, out)
	require.Len(t, back, 1)
	assert.Equal(t, "Hello {name}!", model.RenderRunsWithData(back[0].SourceRuns()))
	assert.Equal(t, "Bonjour {name} !", model.RenderRunsWithData(back[0].TargetRuns("fr")))
}

// Written with no skeleton, a sub-block reference is an <x> whose xid names
// the unit holding the sub-flow, and reads back as one; a plural is refused
// with the reason rather than written as one of its forms.
func TestWriter_FreshEmissionAnswersEveryRunKind(t *testing.T) {
	ctx := t.Context()
	write := func(b *model.Block) (string, error) {
		writer := xliff.NewWriter()
		writer.SetLocale("fr")
		var buf bytes.Buffer
		require.NoError(t, writer.SetOutputWriter(&buf))
		err := writer.Write(ctx, testutil.PartsToChannel([]*model.Part{{Type: model.PartBlock, Resource: b}}))
		require.NoError(t, writer.Close())
		return buf.String(), err
	}

	sub := model.Run{Sub: &model.SubRun{ID: "1", Ref: "img-alt", Equiv: "image"}}
	b := model.NewRunsBlock("para", []model.Run{model.TextR("See "), sub, model.TextR(".")})
	b.SourceLocale = model.LocaleEnglish
	out, err := write(b)
	require.NoError(t, err)
	assert.Contains(t, out, `<source>See <x id="1" xid="img-alt" equiv-text="image"/>.</source>`)
	back := readBlocks(t, out)
	require.Len(t, back, 1)
	assert.Equal(t, []model.Run{model.TextR("See "), sub, model.TextR(".")}, back[0].SourceRuns())

	plural := model.NewRunsBlock("count", []model.Run{{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
		model.PluralOne:   {model.TextR("one file")},
		model.PluralOther: {model.TextR("many files")},
	}}}})
	plural.SourceLocale = model.LocaleEnglish
	_, err = write(plural)
	var refused *format.BlockRefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "count", refused.BlockID)
}
