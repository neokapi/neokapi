package json_test

import (
	"bytes"
	"strings"
	"testing"

	jsonfmt "github.com/neokapi/neokapi/core/formats/json"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A value the code finder splits into text and a placeholder is written whole,
// in the source and in a translation: the placeholder's data goes back between
// the text runs. A qpa draft of "Hello {name}" was written as "Ḥẹḷḷọ ", and the
// source written back with no target lost "{name}" the same way.
func TestWriterWritesTheCodesAValueWasSplitInto(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	input := `{"greet": "Hello {name}!", "bye": "Goodbye"}`
	qpa := model.LocaleID("qpa")

	read := func() []*model.Part {
		reader := jsonfmt.NewReader()
		cfg := reader.Config().(*jsonfmt.Config)
		cfg.UseCodeFinder = true
		cfg.CodeFinderRules = []string{`\{[a-z]+\}`}
		require.NoError(t, reader.Open(ctx, testutil.RawDocFromString(input, model.LocaleEnglish)))
		defer reader.Close()
		return testutil.CollectParts(t, reader.Read(ctx))
	}
	write := func(parts []*model.Part, locale model.LocaleID) string {
		var buf bytes.Buffer
		writer := jsonfmt.NewWriter()
		require.NoError(t, writer.SetOutputWriter(&buf))
		writer.SetLocale(locale)
		require.NoError(t, writer.Write(ctx, testutil.PartsToChannel(parts)))
		writer.Close()
		return buf.String()
	}

	parts := read()
	greet := testutil.FilterBlocks(parts)[0]
	require.True(t, model.RunsHaveInlineCodes(greet.SourceRuns()), "the code finder made {name} a code")

	assert.Equal(t, input, write(parts, model.LocaleEnglish), "the source is written as read")

	var target []model.Run
	for _, r := range greet.SourceRuns() {
		if r.Text != nil {
			r = model.TextR(strings.Replace(r.Text.Text, "Hello", "Ḥẹḷḷọ", 1))
		}
		target = append(target, r)
	}
	greet.SetTargetRuns(qpa, target)
	assert.Equal(t, `{"greet": "Ḥẹḷḷọ {name}!", "bye": "Goodbye"}`, write(parts, qpa))
}
