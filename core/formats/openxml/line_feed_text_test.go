package openxml

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A line break in WordprocessingML is the br element (ECMA-376-1 §17.3.3.1).
// A line feed inside <w:t> is a character of the text, whether it shares its
// <w:t> with other characters or stands alone (#3914, #3885).

// paragraphRuns reads a one-paragraph .docx and returns its block's runs.
func paragraphRuns(t *testing.T, body string) []model.Run {
	t.Helper()
	blocks := readBlocksWith(t, docxWith(t, body, ""), "test.docx", nil)
	require.Len(t, blocks, 1)
	return blocks[0].SourceRuns()
}

func breakCodes(runs []model.Run) int {
	n := 0
	for _, r := range runs {
		if r.Ph != nil && r.Ph.Type == TypeBreak {
			n++
		}
	}
	return n
}

func TestLineFeedTextRunReadsAsText(t *testing.T) {
	cases := map[string]string{
		"own run": `<w:p><w:r><w:t xml:space="preserve">Fresh daily.</w:t></w:r>` +
			"<w:r><w:t xml:space=\"preserve\">\n</w:t></w:r></w:p>",
		"inside the run": "<w:p><w:r><w:t xml:space=\"preserve\">Fresh daily.\n</w:t></w:r></w:p>",
		"own run, same envelope": `<w:p><w:r><w:t xml:space="preserve">Fresh daily.</w:t>` +
			"<w:t xml:space=\"preserve\">\n</w:t></w:r></w:p>",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			runs := paragraphRuns(t, body)
			assert.Zero(t, breakCodes(runs), "a line feed in <w:t> is text, not a break code")
			assert.Equal(t, "Fresh daily.\n", model.RunsText(runs))
		})
	}
}

func TestBreakElementStillReadsAsBreakCode(t *testing.T) {
	runs := paragraphRuns(t, `<w:p><w:r><w:t xml:space="preserve">Fresh daily.</w:t></w:r><w:r><w:br/></w:r></w:p>`)
	assert.Equal(t, 1, breakCodes(runs), "a <w:br/> is a break code")
}

// The unedited round trip of a paragraph holding a lone line-feed <w:t>
// writes the document part as it was read.
func TestLineFeedTextRunRoundTrip(t *testing.T) {
	body := `<w:p><w:r><w:t xml:space="preserve">Fresh daily.</w:t></w:r>` +
		"<w:r><w:t xml:space=\"preserve\">\n</w:t></w:r></w:p>" +
		`<w:p><w:r><w:t>Next</w:t></w:r><w:r><w:br/></w:r><w:r><w:t>line</w:t></w:r></w:p>`
	in := docxWith(t, body, "")
	out := roundTripDocxLang(t, in, model.LocaleEnglish, "")
	assert.Equal(t, string(zipPart(t, in, "word/document.xml")), string(zipPart(t, out, "word/document.xml")))
}
