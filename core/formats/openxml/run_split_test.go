package openxml

import (
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The reader reads adjacent runs with the same properties as one text run. An
// edit of that text keeps the source's runs where the edit leaves them, so an
// edit and its reversal give back the part as it was read (#3948).

// editText rewrites every text run of a block's source as an edit.
func editText(from, to string) func(*model.Block) {
	return func(b *model.Block) {
		runs := make([]model.Run, len(b.SourceRuns()))
		for i, r := range b.SourceRuns() {
			if r.Text != nil {
				text := *r.Text
				text.Text = strings.ReplaceAll(text.Text, from, to)
				r.Text = &text
			}
			runs[i] = r
		}
		b.EditSourceRuns(runs)
	}
}

func TestEditKeepsTheRunSplit(t *testing.T) {
	const (
		hello = `<w:r w:rsidR="001"><w:rPr><w:b/></w:rPr><w:t xml:space="preserve">Hello </w:t></w:r>`
		world = `<w:r w:rsidR="002"><w:rPr><w:b/></w:rPr><w:t>World</w:t></w:r>`
		tail  = `<w:r><w:t xml:space="preserve"> and more.</w:t></w:r>`
	)
	body := `<w:p><w:pPr><w:pStyle w:val="Normal"/></w:pPr>` + hello + world + tail + `</w:p>` +
		`<w:p><w:r><w:t>Other</w:t></w:r></w:p>`
	for _, tc := range []struct {
		name, from, to, want string
	}{
		{"second run", "World", "Xorld", hello + `<w:r w:rsidR="002"><w:rPr><w:b/></w:rPr><w:t>Xorld</w:t></w:r>` + tail},
		{"first run", "Hello", "Hi", `<w:r w:rsidR="001"><w:rPr><w:b/></w:rPr><w:t xml:space="preserve">Hi </w:t></w:r>` + world + tail},
		{"across the split", "o W", "o, w", `<w:r w:rsidR="001"><w:rPr><w:b/></w:rPr><w:t xml:space="preserve">Hello, </w:t></w:r>` + `<w:r w:rsidR="002"><w:rPr><w:b/></w:rPr><w:t>world</w:t></w:r>` + tail},
		{"white space between the runs", "World", "Xorld", hello + "\n  " + `<w:r w:rsidR="002"><w:rPr><w:b/></w:rPr><w:t>Xorld</w:t></w:r>` + tail},
		{"escaped", "World", "W&rld", hello + `<w:r w:rsidR="002"><w:rPr><w:b/></w:rPr><w:t>W&amp;rld</w:t></w:r>` + tail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := body
			if strings.Contains(tc.want, "\n  ") {
				body = strings.Replace(body, hello+world, hello+"\n  "+world, 1)
			}
			in := docxWith(t, body, "")
			edited := editSourceInPlace(t, in, "split.docx", editText(tc.from, tc.to))
			got := string(zipPart(t, edited, "word/document.xml"))
			assert.Contains(t, got, `<w:p><w:pPr><w:pStyle w:val="Normal"/></w:pPr>`+tc.want+`</w:p>`)
			assert.Contains(t, got, `<w:p><w:r><w:t>Other</w:t></w:r></w:p>`, "the unedited paragraph goes back as read")

			back := editSourceInPlace(t, edited, "split.docx", editText(tc.to, tc.from))
			require.Equal(t, string(zipPart(t, in, "word/document.xml")), string(zipPart(t, back, "word/document.xml")),
				"the edit and its reversal give back the part as read")
		})
	}
}

// An edit that removes a source run's whole text leaves the run out.
func TestEditThatEmptiesARunLeavesItOut(t *testing.T) {
	body := `<w:p><w:r><w:t xml:space="preserve">Hello </w:t></w:r><w:r><w:t>World</w:t></w:r></w:p>`
	edited := editSourceInPlace(t, docxWith(t, body, ""), "split.docx", editText("World", ""))
	got := string(zipPart(t, edited, "word/document.xml"))
	assert.Contains(t, got, `<w:p><w:r><w:t xml:space="preserve">Hello </w:t></w:r></w:p>`)
}

// The writer joins two runs that render the same, and the run behind them still
// takes its own properties: it is the third one, not the second.
func TestTranslationBehindJoinedRunsKeepsItsProperties(t *testing.T) {
	const red = `<w:color w:val="FF0000"/>`
	body := `<w:p>` +
		`<w:r><w:rPr>` + red + `<w:i/></w:rPr><w:t>One</w:t></w:r>` +
		`<w:r><w:rPr>` + red + `<w:i/><w:iCs/></w:rPr><w:t xml:space="preserve"> two</w:t></w:r>` +
		`<w:r><w:rPr><w:i/></w:rPr><w:t xml:space="preserve"> three</w:t></w:r></w:p>`
	got, err := tryWriteEdited(t, replayDocx(t, body), "a.docx", "nb", func(b *model.Block) {
		texts := []string{"En", " to", " tre"}
		var target []model.Run
		for _, r := range b.SourceRuns() {
			if r.Text != nil {
				r, texts = model.TextR(texts[0]), texts[1:]
			}
			target = append(target, r)
		}
		require.Empty(t, texts)
		b.SetTargetRuns("nb", target)
	})
	require.NoError(t, err)
	var colored strings.Builder
	for _, c := range formattedChars(t, zipPart(t, got, "word/document.xml")) {
		if strings.Contains(c.props, "FF0000") {
			colored.WriteRune(c.char)
		}
	}
	assert.Equal(t, "En to", colored.String())
}
