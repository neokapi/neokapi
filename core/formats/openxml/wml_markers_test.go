package openxml

import (
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A comment of a Word file can have the text of one of the comments the reader
// and the writer use as markers. It is a comment like any other.

// markerComments are comments of a file that say what a marker says.
var markerComments = []string{
	"<!--KAPI-PROP:tu1-->", "<!--KAPI-PARA:tu1-->", "<!--KAPI-PARA:tu2-->", "<!--KAPI-PARA:tu3-->", "<!--KAPI-TEXT:tu2-->",
	"<!--KAPI-FIELD-RPR-->", "<!--KAPI-FILE:KAPI-PARA:tu2-->", "<!--kapi-replay-0-->", "<!--kapi-empty-0-->",
}

func TestHideFileMarkers(t *testing.T) {
	for _, part := range []string{
		`<w:p><!-- a comment --><w:r/></w:p>`,
		`<w:p>` + strings.Join(markerComments, "<w:r/>") + `</w:p>`,
		`<w:p><?x <!--KAPI-PARA:tu2-->?><w:t><![CDATA[a <!--KAPI-PARA:tu2--> and <!--kapi-replay-0--> b]]></w:t><!--KAPI-PARA:tu2--></w:p>`,
		`<w:p><![CDATA[<?]]><!--KAPI-PARA:tu2--><![CDATA[<!--]]><!--kapi-empty-0--></w:p>`,
		`<w:p><!--KAPI-PARA:tu2`,
		`<w:p><![CDATA[<!--KAPI-PARA:tu2-->`,
	} {
		hidden := hideFileMarkers([]byte(part))
		assert.False(t, drawingMarkerRE.Match(hidden), "%s", hidden)
		assert.False(t, wmlReplayPlaceholderRE.Match(hidden), "%s", hidden)
		assert.False(t, wmlEmptyContainerPlaceholderRE.Match(hidden), "%s", hidden)
		assert.NotContains(t, string(hidden), fieldRPrKeepEmptyMarker)
		assert.Equal(t, part, string(showFileMarkers(hidden)))
	}
}

// drawingWith is a paragraph with a word before a drawing, which holds a text
// box and the extra markup after its name.
func drawingWith(word, extra string) string {
	return `<w:p><w:r><w:t>` + word + `</w:t></w:r><w:r><w:rPr></w:rPr><w:drawing><wp:inline><wp:docPr id="1" name="Shape"/>` + extra +
		`<a:graphic><a:graphicData uri="x"><wps:wsp><wps:txbx><w:txbxContent>` + extra +
		`<w:p><w:r><w:t>Inside ` + word + `</w:t></w:r></w:p></w:txbxContent></wps:txbx></wps:wsp></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`
}

func TestCommentInADrawingStaysAComment(t *testing.T) {
	all := strings.Join(markerComments, "")
	body := drawingWith("First", all) + all + drawingWith("Second", all) +
		`<w:p><w:pPr><w:rPr></w:rPr></w:pPr><w:r><w:t>Third</w:t></w:r></w:p>`
	pkg := replayDocx(t, body)

	t.Run("read and written", func(t *testing.T) {
		assert.Equal(t, replayDocHead+body+replayDocTail, string(zipPart(t, skeletonRoundtripBytes(t, pkg, "a.docx"), "word/document.xml")))
	})
	t.Run("edited", func(t *testing.T) {
		got := string(zipPart(t, editSourceInPlace(t, pkg, "a.docx", replaceInSource("t", "T")), "word/document.xml"))
		for _, c := range markerComments {
			assert.Equal(t, strings.Count(body, c), strings.Count(got, c), "%s", c)
		}
		for _, word := range []string{"FirsT", "Inside FirsT", "Second", "Inside Second", "Third"} {
			assert.Equal(t, 1, strings.Count(got, ">"+word+"<"), "%s in %s", word, got)
		}
	})
}

// The text of a CDATA section with the characters of a marker is text.
func TestMarkerCharactersInText(t *testing.T) {
	const text = "See <!--KAPI-PARA:tu1--> here"
	inCDATA := `<w:p><w:r><w:t><![CDATA[` + text + `]]></w:t></w:r></w:p>`
	body := inCDATA + `<w:p><w:r><w:drawing><wp:inline><wp:docPr id="1" name="N"/><w:txbxContent>` + inCDATA +
		`</w:txbxContent></wp:inline></w:drawing></w:r></w:p>`
	pkg := replayDocx(t, body)
	var texts []string
	for _, b := range readBlocksWith(t, pkg, "a.docx", nil) {
		texts = append(texts, model.RunsText(b.SourceRuns()))
	}
	assert.Equal(t, []string{text, "N", text}, texts)
	assert.Equal(t, replayDocHead+body+replayDocTail, string(zipPart(t, skeletonRoundtripBytes(t, pkg, "a.docx"), "word/document.xml")))
	edited := editSourceInPlace(t, pkg, "a.docx", replaceInSource("here", "there"))
	texts = nil
	for _, b := range readBlocksWith(t, edited, "a.docx", nil) {
		texts = append(texts, model.RunsText(b.SourceRuns()))
	}
	assert.Equal(t, []string{"See <!--KAPI-PARA:tu1--> there", "N", "See <!--KAPI-PARA:tu1--> there"}, texts)
}

// Symbol fonts put their characters in the private use area. A run of one
// such character is text.
func TestPrivateUseCharacterIsText(t *testing.T) {
	var body strings.Builder
	var want []string
	for c := '\uE0FE'; c <= '\uE112'; c++ {
		for _, text := range []string{string(c), string(c) + ":", string(c) + ":f:1"} {
			body.WriteString(`<w:p><w:r><w:t>` + text + `</w:t></w:r></w:p>`)
			want = append(want, text)
		}
	}
	pkg := replayDocx(t, body.String())
	texts := func(pkg []byte) (out []string) {
		for _, b := range readBlocksWith(t, pkg, "a.docx", nil) {
			assert.Len(t, b.SourceRuns(), 1)
			out = append(out, model.RunsText(b.SourceRuns()))
		}
		return out
	}
	assert.Equal(t, want, texts(pkg))
	for i, w := range want {
		want[i] = w + "!"
	}
	assert.Equal(t, want, texts(editSourceInPlace(t, pkg, "a.docx", func(b *model.Block) {
		b.EditSourceRuns([]model.Run{{Text: &model.TextRun{Text: b.SourceText() + "!"}}})
	})))
}

// The blocks a write gets need not come from the reader. Markers that name
// each other's blocks, or one block more than once, end.
func TestMarkersThatReferToEachOther(t *testing.T) {
	w := NewWriter()
	host := func(id, data string) *model.Block {
		b := model.NewRunsBlock(id, []model.Run{
			{Text: &model.TextRun{Text: "text of " + id}},
			{Ph: &model.PlaceholderRun{ID: "1", Type: TypeImage, Data: "<w:drawing>" + data + "</w:drawing>"}},
		})
		b.Type = "paragraph"
		return b
	}
	twice := func(id string) string { return strings.Repeat("<!--KAPI-PARA:"+id+"-->", 2) }
	w.setBlocks(map[string]*model.Block{
		"tu1": host("tu1", twice("tu1")),
		"tu2": host("tu2", twice("tu3")), "tu3": host("tu3", twice("tu2")),
		"tu4": host("tu4", twice("tu5")), "tu5": host("tu5", twice("tu6")), "tu6": host("tu6", twice("tu7")), "tu7": host("tu7", ""),
	})
	for id, most := range map[string]int{"tu1": 2, "tu2": 3, "tu3": 3, "tu4": 4} {
		got := w.renderBlock(w.blocks[id], docTypeDOCX)
		assert.LessOrEqual(t, strings.Count(got, "text of"), most, "%s: %s", id, got)
		require.Contains(t, got, "text of "+id)
	}
}

// A paragraph with no text to translate is written from its runs when a drawing
// in it has a translated name. Each element among the runs is written as the
// element it is.
func TestParagraphWithoutTextBesideATranslatedDrawing(t *testing.T) {
	const space = `<w:r><w:t xml:space="preserve"> </w:t></w:r>`
	for name, content := range map[string]string{
		"symbol":          `<w:r><w:sym w:font="Wingdings 2" w:char="F097"/></w:r>`,
		"carriage return": `<w:r><w:cr/></w:r>`,
		"tab":             `<w:r><w:tab/></w:r>`,
		"link":            `<w:hyperlink w:anchor="a">` + space + `</w:hyperlink>`,
		"smart tag":       `<w:smartTag w:uri="u" w:element="e">` + space + `</w:smartTag>`,
	} {
		t.Run(name, func(t *testing.T) {
			body := `<w:p>` + content + `<w:r><w:drawing><wp:inline><wp:docPr id="1" name="Shape"/></wp:inline></w:drawing></w:r></w:p>`
			out := translateKeepingCodes(t, replayDocx(t, body), "a.docx")
			got := string(zipPart(t, out, "word/document.xml"))
			assert.Contains(t, got, "[Shape]")
			selfClosed := strings.NewReplacer(`<w:tab></w:tab>`, `<w:tab/>`, `<w:cr></w:cr>`, `<w:cr/>`).Replace(got)
			assert.Contains(t, selfClosed, content)
			assertAllXMLWellFormed(t, out)
		})
	}
}
