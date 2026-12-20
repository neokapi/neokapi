package csv_test

import (
	"bytes"
	"strings"
	"testing"

	csvfmt "github.com/neokapi/neokapi/core/formats/csv"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A cell the code finder splits into text and a placeholder is written whole,
// in the source and in a translation: the placeholder's data goes back between
// the text runs.
func TestCSV_WritesTheCodesACellWasSplitInto(t *testing.T) {
	t.Parallel()
	input := "key,text\ngreet,Hello {name}!\n"
	codes := func(c *csvfmt.Config) {
		c.UseCodeFinder = true
		c.CodeFinderRules = []string{`\{[a-z]+\}`}
	}

	assert.Equal(t, input, roundTrip(t, input, codes), "the source is written as read")

	parts := readCSVWithConfig(t, input, codes)
	var greet *model.Block
	for _, b := range collectBlocks(parts) {
		if model.RunsHaveInlineCodes(b.SourceRuns()) {
			greet = b
		}
	}
	require.NotNil(t, greet, "the code finder made {name} a code")
	var target []model.Run
	for _, r := range greet.SourceRuns() {
		if r.Text != nil {
			r = model.TextR(strings.Replace(r.Text.Text, "Hello", "Ḥẹḷḷọ", 1))
		}
		target = append(target, r)
	}
	qpa := model.LocaleID("qpa")
	greet.SetTargetRuns(qpa, target)

	var buf bytes.Buffer
	writer := csvfmt.NewWriter()
	require.NoError(t, writer.SetOutputWriter(&buf))
	writer.SetLocale(qpa)
	require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel(parts)))
	writer.Close()
	assert.Equal(t, "key,text\ngreet,Ḥẹḷḷọ {name}!\n", buf.String())
}
