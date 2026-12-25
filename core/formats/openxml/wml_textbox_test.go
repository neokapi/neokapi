package openxml

import (
	"encoding/xml"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// A paragraph holds words in runs, and in elements around runs: a control, a
// link, a field, an insertion, a formula. They can stand in one another, and in
// a paragraph of a text box as in one of the body. A write of the paragraph
// keeps the words of each, where they were.

func oldTextBox(content string) string {
	return `<w:p><w:r><w:pict><v:shape xmlns:v="urn:schemas-microsoft-com:vml"><v:textbox><w:txbxContent>` + content + `</w:txbxContent></v:textbox></v:shape></w:pict></w:r></w:p>`
}

func plainRun(text string) string {
	return `<w:r><w:t xml:space="preserve">` + text + `</w:t></w:r>`
}

func inElement(tag, content string) string {
	name, _, _ := strings.Cut(tag, " ")
	return `<w:` + tag + `>` + content + `</w:` + name + `>`
}

const (
	revisedBy = ` w:id="9" w:author="Ada" w:date="2026-01-01T00:00:00Z"`
	linkTo    = `hyperlink w:anchor="here" w:history="1"`
	pageField = `fldSimple w:instr=" PAGE "`
	placeTag  = `smartTag w:uri="urn:a" w:element="place"`
	formula   = `<m:oMath><m:r><m:t>x+1</m:t></m:r></m:oMath>`
)

// wordHolders holds one paragraph for each element that can hold words, alone
// and in another.
var wordHolders = []struct{ name, content string }{
	{"a control", inControl(plainRun("two "))},
	{"a control in a control", inControl(plainRun("two ") + inControl(plainRun("three ")) + plainRun("four"))},
	{"a field in a control", inControl(plainRun("two ") + inElement(pageField, plainRun("7")))},
	{"a link in a control", inControl(plainRun("two ") + inElement(linkTo, plainRun("three ")) + plainRun("four"))},
	{"an insertion in a control", inControl(plainRun("two ") + inElement("ins"+revisedBy, plainRun("three ")) + plainRun("four"))},
	{"a link", inElement(linkTo, plainRun("two "))},
	{"a control in a link", inElement(linkTo, plainRun("two ")+inControl(plainRun("three "))+plainRun("four"))},
	{"an insertion in a link", inElement(linkTo, plainRun("two ")+inElement("ins"+revisedBy, plainRun("three "))+plainRun("four"))},
	{"a formula in a link", inElement(linkTo, plainRun("two ")+formula+plainRun("four"))},
	{"a field", inElement(pageField, plainRun("7"))},
	{"a field in a link", inElement(linkTo, plainRun("two ")+inElement(pageField, plainRun("7"))+plainRun("four"))},
	{"an insertion", inElement("ins"+revisedBy, plainRun("two "))},
	{"a link in an insertion", inElement("ins"+revisedBy, plainRun("two ")+inElement(linkTo, plainRun("three "))+plainRun("four"))},
	{"a control in an insertion", inElement("ins"+revisedBy, plainRun("two ")+inControl(plainRun("three "))+plainRun("four"))},
	{"moved text", inElement("moveTo"+revisedBy, plainRun("two "))},
	{"a smart tag", inElement(placeTag, plainRun("two "))},
	{"a link in a smart tag", inElement(placeTag, plainRun("two ")+inElement(linkTo, plainRun("three "))+plainRun("four"))},
	{"a formula", formula},
}

// wordsIn lists the words of a part in order, each with the elements around it.
// An insertion is not among them, because a write accepts it.
func wordsIn(t *testing.T, part string) []string {
	t.Helper()
	around := map[string]bool{"txbxContent": true, "sdt": true, "hyperlink": true, "smartTag": true, "fldSimple": true, "oMath": true}
	d := xml.NewDecoder(strings.NewReader(part))
	var path, out []string
	text := false
	for {
		tok, err := d.Token()
		if tok == nil {
			return out
		}
		require.NoError(t, err)
		switch e := tok.(type) {
		case xml.StartElement:
			text = e.Name.Local == "t"
			if around[e.Name.Local] {
				path = append(path, e.Name.Local)
			}
		case xml.EndElement:
			text = false
			if around[e.Name.Local] {
				path = path[:len(path)-1]
			}
		case xml.CharData:
			if text {
				for word := range strings.FieldsSeq(string(e)) {
					out = append(out, strings.Join(append(slices.Clone(path), word), " > "))
				}
			}
		}
	}
}

func TestEveryWordOfAParagraphIsReadAndKept(t *testing.T) {
	for where, in := range map[string]func(string) string{
		"in the body":   func(p string) string { return p },
		"in a text box": oldTextBox,
	} {
		for _, tc := range wordHolders {
			t.Run(where+"/"+tc.name, func(t *testing.T) {
				body := in(`<w:p>` + plainRun("one ") + tc.content + plainRun(" last") + `</w:p>`)
				pkg := replayDocx(t, body)
				was := wordsIn(t, replayDocHead+body+replayDocTail)

				translated := string(zipPart(t, translateKeepingCodes(t, pkg, "a.docx"), "word/document.xml"))
				assert.Equal(t, was, wordsIn(t, strings.NewReplacer("[", "", "]", "").Replace(translated)), "in a translation")
				// The words of a field and of a formula are no text to translate.
				for _, word := range []string{"one", "two", "three", "four", "last"} {
					if strings.Contains(body, ">"+word) {
						assert.Regexp(t, `>\[[^]<]*\b`+word+`\b[^]<]*\]<`, translated)
					}
				}

				edited := editedBody(t, body, "last", "end")
				for i, w := range was {
					was[i] = strings.Replace(w, "last", "end", 1)
				}
				assert.Equal(t, was, wordsIn(t, replayDocHead+edited+replayDocTail), "in an edit")
			})
		}
	}
}

// Each link has its own codes around its runs, however deep it stands, and a link
// without a run has none.
func TestLinksInLinksKeepTheirRuns(t *testing.T) {
	const depth = 200
	content, want := "", ""
	for i := depth; i > 0; i-- {
		n := strconv.Itoa(i)
		content = inElement(linkTo, plainRun("in"+n+" ")+content+inElement(linkTo, inElement(linkTo, ""))+plainRun("out"+n+" "))
		want = "<in" + n + " " + want + "out" + n + " >"
	}
	for where, in := range map[string]func(string) string{
		"in the body":   func(p string) string { return p },
		"in a text box": oldTextBox,
	} {
		t.Run(where, func(t *testing.T) {
			body := in(`<w:p>` + plainRun("one ") + content + inElement(linkTo, "") + plainRun("last") + `</w:p>`)
			var got []string
			for _, b := range readBlocksWith(t, replayDocx(t, body), "a.docx", nil) {
				if b.Type == "property" {
					continue
				}
				var out strings.Builder
				for _, r := range b.SourceRuns() {
					switch {
					case r.Text != nil:
						out.WriteString(r.Text.Text)
					case r.PcOpen != nil:
						out.WriteString("<")
					case r.PcClose != nil:
						out.WriteString(">")
					}
				}
				got = append(got, out.String())
			}
			assert.Contains(t, got, "one "+want+"last")
		})
	}
}

// Controls, tables and custom XML hold the paragraphs of a text box, and each
// paragraph is a text of its own.
func TestTextBox_ParagraphsInAnotherElement(t *testing.T) {
	for _, tc := range controlBodies {
		t.Run(tc.name, func(t *testing.T) {
			body := oldTextBox(tc.body)
			var texts []string
			for _, b := range readBlocksWith(t, replayDocx(t, body), "a.docx", nil) {
				if b.Translatable && b.Type != "property" {
					texts = append(texts, b.SourceText())
				}
			}
			assert.Equal(t, []string{"One", "Two"}, texts)

			assert.Equal(t, strings.Replace(body, "Two", "Second", 1), editedBody(t, body, "Two", "Second"), "an edit changes one text")

			got := string(zipPart(t, skeletonWriteBack(t, replayDocx(t, body), "nb", func(b *model.Block) string { return b.SourceText() + " nb" }), "word/document.xml"))
			// A translated paragraph of a text box does not repeat the revision
			// ids, and the rest is written from the parsed XML.
			want := strings.NewReplacer("One", "One nb", "Two", "Two nb", ` w:rsidR="00A1"`, "",
				"\r\n", "\n", "<w:sdtContent/>", "<w:sdtContent></w:sdtContent>").Replace(body)
			assert.Equal(t, replayDocHead+want+replayDocTail, got, "a translation")
		})
	}
}
