package openxml

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// A symbol, a character of a symbol font, is a code in the text and never
// words. LibreOffice wrote testdata/symbols.docx, with a check mark and a red
// smiley from Wingdings.
func TestSymbol_StaysInAChangedParagraph(t *testing.T) {
	const (
		check  = `<w:r><w:rPr><w:rFonts w:ascii="Wingdings" w:hAnsi="Wingdings"/></w:rPr><w:sym w:font="Wingdings" w:char="f0fc"/></w:r>`
		smiley = `<w:r><w:rPr><w:rFonts w:ascii="Wingdings" w:hAnsi="Wingdings"/><w:color w:val="FF0000"/></w:rPr><w:sym w:font="Wingdings" w:char="f04a"/></w:r>`
	)
	pkg, err := os.ReadFile(filepath.Join("testdata", "symbols.docx"))
	require.NoError(t, err)
	before := string(zipPartBytes(t, pkg, "word/document.xml"))
	require.Contains(t, before, check)
	require.Contains(t, before, smiley)

	var texts []string
	for _, b := range translatableBlocks(readDocx(t, filepath.Join("testdata", "symbols.docx"))) {
		texts = append(texts, b.SourceText())
	}
	assert.Equal(t, []string{"The seller signs  and pays.", " A seller smiles.", "A seller with no symbol."}, texts)

	got := string(zipPartBytes(t, translateKeepingCodes(t, pkg, "symbols.docx"), "word/document.xml"))
	assert.Contains(t, got, `[The seller signs ]</w:t></w:r>`+check+`<w:r><w:t xml:space="preserve">[ and pays.]`)
	assert.Contains(t, got, smiley+`<w:r><w:rPr></w:rPr><w:t xml:space="preserve">[ A ]`)
	assert.NotContains(t, got, "[sym")
}

func TestSymbol_InItsRun(t *testing.T) {
	const sym = `<w:sym w:font="Script MT" w:char="F0FC"/>`
	cases := []struct {
		name, body, want string
	}{
		{
			"between words of one run",
			`<w:r><w:rPr><w:sz w:val="40"/></w:rPr><w:t>Press</w:t>` + sym + `<w:t>now</w:t></w:r>`,
			`<w:t xml:space="preserve">[Press]</w:t></w:r><w:r><w:rPr><w:sz w:val="40"/></w:rPr>` + sym + `</w:r><w:r><w:rPr><w:sz w:val="40"/></w:rPr><w:t xml:space="preserve">[now]`,
		},
		{
			"with no formatting among formatted words",
			`<w:r><w:rPr><w:sz w:val="40"/></w:rPr><w:t>Press</w:t></w:r><w:r>` + sym + `</w:r>`,
			`[Press]</w:t></w:r><w:r>` + sym + `</w:r>`,
		},
		{
			"bold, after a line break in its run",
			`<w:r><w:t>Press</w:t></w:r><w:r><w:rPr><w:b/></w:rPr><w:br/>` + sym + `</w:r>`,
			`<w:r><w:rPr><w:b/></w:rPr>` + sym + `</w:r>`,
		},
		{
			"in a run with a field marker",
			`<w:r><w:t>Page </w:t></w:r><w:r><w:fldChar w:fldCharType="begin"/>` + sym + `</w:r><w:r><w:instrText>PAGE</w:instrText></w:r><w:r><w:fldChar w:fldCharType="end"/></w:r>`,
			sym,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pkg := replayDocx(t, `<w:p>`+tc.body+`</w:p>`)
			got := string(zipPartBytes(t, translateKeepingCodes(t, pkg, "symbol.docx"), "word/document.xml"))
			assert.Contains(t, got, tc.want)
			assert.Equal(t, 1, strings.Count(got, "<w:sym"), got)
		})
	}
}

// A person reads a symbol's code as "symbol".
func TestSymbol_HasAName(t *testing.T) {
	blocks := translatableBlocks(readDocx(t, filepath.Join("testdata", "symbols.docx")))
	require.NotEmpty(t, blocks)
	var names []string
	for _, r := range blocks[0].SourceRuns() {
		if r.Ph != nil {
			assert.Equal(t, SubTypeSymbol, r.Ph.SubType)
			names = append(names, model.PlaceholderWord(r.Ph))
		}
	}
	assert.Equal(t, []string{"symbol"}, names)
}
