package xliff_test

import (
	"bytes"
	"testing"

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
