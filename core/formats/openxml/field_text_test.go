package openxml

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// What a page shows for a field is read from its codes when the page is drawn.
// The block stays what the file holds: every other value here is one a sync, a
// content memory or a decision has kept for these texts, so none of them may
// move.
func TestFieldTextIsOnThePageAndNotInTheBlock(t *testing.T) {
	doc := wmlDoc(`<w:p><w:bookmarkStart w:id="1" w:name="_Ref1"/><w:r><w:t xml:space="preserve">Figure </w:t></w:r>` +
		`<w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText xml:space="preserve"> SEQ Figure </w:instrText></w:r>` +
		`<w:r><w:fldChar w:fldCharType="separate"/></w:r><w:r><w:t>1</w:t></w:r><w:r><w:fldChar w:fldCharType="end"/></w:r>` +
		`<w:bookmarkEnd w:id="1"/><w:r><w:t>: Costs per month</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t xml:space="preserve">Simple </w:t></w:r><w:fldSimple w:instr=" SEQ Table "><w:r><w:t>7</w:t></w:r></w:fldSimple>` +
		`<w:r><w:t xml:space="preserve"> of many</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>Post 01</w:t></w:r><w:r><w:br/></w:r></w:p>`)

	type kept struct{ page, text, hash, flat, shape, revision string }
	var got []kept
	for _, b := range readDocxBlocks(t, doc) {
		runs := b.SourceRuns()
		got = append(got, kept{
			page:     model.RunsDisplayText(runs),
			text:     b.SourceText(),
			hash:     model.ComputeContentHash(b.SourceText())[:16],
			flat:     model.FlattenRuns(runs),
			shape:    model.RunsStructuralText(runs),
			revision: model.EditionRevision(b, model.EditionKey{}),
		})
	}
	assert.Equal(t, []kept{
		{
			page:     "Figure 1: Costs per month",
			text:     "Figure : Costs per month",
			hash:     "35c86b0cfcc49d34",
			flat:     "{}Figure {}{}{}{}{}{}: Costs per month",
			shape:    "{c1/}Figure {c2/}{c3/}{c4/}{c5/}{c6/}{c7/}: Costs per month",
			revision: "r:17bc01e063414f39",
		},
		{
			page:     "Simple 7 of many",
			text:     "Simple  of many",
			hash:     "ae8e983567179709",
			flat:     "Simple {} of many",
			shape:    "Simple {c1/} of many",
			revision: "r:751642c979b5c96d",
		},
		{
			page:     "Post 01",
			text:     "Post 01",
			hash:     "705108ae46e1ba68",
			flat:     "Post 01{\n}",
			shape:    "Post 01{c1/}",
			revision: "r:e15ebeace97dc69e",
		},
	}, got)

	docx := docxWithDocumentXML(t, doc)
	written := roundtripUntranslatedConfig(t, docx, "fields.docx", nil)
	require.Equal(t, docxDocumentXML(t, docx), docxDocumentXML(t, written))
}
