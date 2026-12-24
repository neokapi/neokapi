package openxml

// okapi-filter: openxml

import (
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// crossedCode returns the type of the first code in runs that ends before a
// code opened inside it, or that ends a code of another type, and "" when every
// pair nests. An edit that removes a pair removes both halves by their id, so an
// id that names two different codes takes the end tag of a link away with the
// start of a bold.
func crossedCode(runs []model.Run) string {
	var open []*model.PcOpenRun
	for _, r := range runs {
		switch {
		case r.PcOpen != nil:
			open = append(open, r.PcOpen)
		case r.PcClose != nil:
			if len(open) == 0 {
				return r.PcClose.Type
			}
			last := open[len(open)-1]
			if last.ID != r.PcClose.ID || last.Type != r.PcClose.Type {
				return r.PcClose.Type
			}
			open = open[:len(open)-1]
		}
	}
	if len(open) > 0 {
		return open[0].Type
	}
	return ""
}

const linkedParagraph = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p>` +
	`<w:r><w:t xml:space="preserve">Read the </w:t></w:r>` +
	`<w:r><w:rPr><w:b/></w:rPr><w:t xml:space="preserve">whole </w:t></w:r>` +
	`<w:hyperlink w:anchor="a"><w:r><w:rPr><w:b/></w:rPr><w:t>guide</w:t></w:r></w:hyperlink>` +
	`<w:r><w:rPr><w:b/></w:rPr><w:t xml:space="preserve"> today</w:t></w:r>` +
	`</w:p></w:body></w:document>`

// TestFormattingAroundALinkNests reads a bold stretch that runs into a link and
// on past it: the bold ends where the link begins, and opens again inside it.
func TestFormattingAroundALinkNests(t *testing.T) {
	cfg := &Config{}
	cfg.Reset()
	blocks := parseDocXML(t, linkedParagraph, cfg)
	require.Len(t, blocks, 1)
	assert.Empty(t, crossedCode(blocks[0].SourceRuns()))

	var kinds []string
	for _, r := range blocks[0].SourceRuns() {
		switch {
		case r.Text != nil:
			kinds = append(kinds, r.Text.Text)
		case r.PcOpen != nil:
			kinds = append(kinds, "+"+r.PcOpen.SubType)
		case r.PcClose != nil:
			kinds = append(kinds, "-"+r.PcClose.SubType)
		}
	}
	assert.Equal(t, []string{
		"Read the ", "+" + SubTypeBold, "whole ", "-" + SubTypeBold,
		"+" + SubTypeHyperlink, "+" + SubTypeBold, "guide", "-" + SubTypeBold, "-" + SubTypeHyperlink,
		"+" + SubTypeBold, " today", "-" + SubTypeBold,
	}, kinds)
}

// TestEditBesideALinkIsWellFormed edits a word beside a link that follows
// formatted text and holds a footnote reference and no text of its own. The link
// keeps its start and its end.
func TestEditBesideALinkIsWellFormed(t *testing.T) {
	doc := strings.Replace(linkedParagraph, `<w:t>guide</w:t>`, `<w:footnoteReference w:id="1"/>`, 1)
	out := editSourceInPlace(t, docxWithDocumentXML(t, doc), "link.docx", func(b *model.Block) {
		if strings.HasPrefix(model.RunsText(b.SourceRuns()), "Read") {
			b.EditSourceRuns(model.ApplyTextEdits(b.SourceRuns(), []model.TextEdit{{Start: 0, End: 4, Replacement: "Open"}}))
		}
	})
	part := string(zipPart(t, out, "word/document.xml"))
	require.NoError(t, xmlError(part))
	assert.Contains(t, part, "Open the")
	assert.Contains(t, part, `<w:hyperlink w:anchor="a">`)
}

// TestEditKeepsACitation edits a word beside a citation. Word stores one as a
// content control around a field whose result is not text of the paragraph.
func TestEditKeepsACitation(t *testing.T) {
	const citation = `<w:sdt><w:sdtPr><w:id w:val="1"/><w:citation/></w:sdtPr><w:sdtContent>` +
		`<w:fldSimple w:instr=" CITATION Tol54 "><w:r><w:t>(Tolkien, 1954)</w:t></w:r></w:fldSimple></w:sdtContent></w:sdt>`
	doc := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p>` +
		`<w:r><w:t xml:space="preserve">Stand your ground </w:t></w:r>` + citation + `</w:p></w:body></w:document>`
	out := editSourceInPlace(t, docxWithDocumentXML(t, doc), "citation.docx", func(b *model.Block) {
		if strings.HasPrefix(model.RunsText(b.SourceRuns()), "Stand") {
			b.EditSourceRuns(model.ApplyTextEdits(b.SourceRuns(), []model.TextEdit{{Start: 0, End: 5, Replacement: "Hold"}}))
		}
	})
	part := string(zipPart(t, out, "word/document.xml"))
	require.NoError(t, xmlError(part))
	assert.Contains(t, part, "Hold your ground")
	assert.Contains(t, part, "(Tolkien, 1954)")
	assert.Contains(t, part, "<w:citation/>")
}

// xmlError reads a part to its end and returns what stops an XML parser.
func xmlError(part string) error {
	d := xml.NewDecoder(strings.NewReader(part))
	for {
		if _, err := d.Token(); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}
