package openxml

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// A run switches off what its style gives it, such as bold in a word of a
// heading, and a translation keeps it so.

// strongStyles has a heading style that gives its text each property the tests
// switch off.
const strongStyles = `<w:styles ` + wmlNS + `><w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:rPr>` +
	`<w:b/><w:bCs/><w:i/><w:caps/><w:strike/><w:color w:val="2E74B5"/><w:position w:val="6"/><w:highlight w:val="yellow"/><w:u w:val="single"/><w:vertAlign w:val="superscript"/>` +
	`</w:rPr></w:style></w:styles>`

func heading(runs string) string {
	return `<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr>` + runs + `</w:p>`
}

func runWith(props, text string) string {
	if props != "" {
		props = `<w:rPr>` + props + `</w:rPr>`
	}
	return `<w:r>` + props + `<w:t xml:space="preserve">` + text + `</w:t></w:r>`
}

func strongDocx(t *testing.T, body string) []byte {
	t.Helper()
	return docxWithParts(t, map[string]string{
		"word/document.xml": `<w:document ` + wmlNS + `><w:body>` + body + `</w:body></w:document>`,
		"word/styles.xml":   strongStyles,
	})
}

// translatedBody returns the body of a document after translate has made the
// target of every block from its source runs.
func translatedBody(t *testing.T, body string, translate func([]model.Run) []model.Run) string {
	t.Helper()
	out := string(zipPart(t, skeletonWriteBackRuns(t, strongDocx(t, body), "nb", translate), "word/document.xml"))
	_, out, _ = strings.Cut(out, `<w:body>`)
	out, _, _ = strings.Cut(out, `</w:body>`)
	return out
}

// upperRuns translates each text of a block and leaves its codes in place.
func upperRuns(src []model.Run) []model.Run {
	out := make([]model.Run, len(src))
	for i, r := range src {
		out[i] = r
		if r.Text != nil {
			out[i] = model.TextR(strings.ToUpper(r.Text.Text))
		}
	}
	return out
}

func TestTranslationKeepsWhatATextSwitchesOff(t *testing.T) {
	const off = `<w:b w:val="0"/>`
	for name, body := range map[string]string{
		"bold":              heading(runWith(off, "one")),
		"bold as false":     heading(runWith(`<w:b w:val="false"/>`, "one")),
		"italic":            heading(runWith(`<w:i w:val="0"/>`, "one")),
		"capitals":          heading(runWith(`<w:caps w:val="0"/>`, "one")),
		"strikethrough":     heading(runWith(`<w:strike w:val="0"/>`, "one")),
		"superscript":       heading(runWith(`<w:vertAlign w:val="baseline"/>`, "one")),
		"underline":         heading(runWith(`<w:u w:val="none"/>`, "one")),
		"highlight":         heading(runWith(`<w:highlight w:val="none"/>`, "one")),
		"color":             heading(runWith(`<w:color w:val="000000"/>`, "one")),
		"position":          heading(runWith(`<w:position w:val="0"/>`, "one")),
		"beside a size":     heading(runWith(`<w:sz w:val="20"/>`+off, "one")),
		"in one of the two": heading(runWith(off, "one ") + runWith(`<w:sz w:val="40"/>`, "two")),
		"beside bold":       heading(runWith(off, "one ") + runWith(`<w:b/>`, "two")),
		"in both, with a tab": heading(runWith(`<w:sz w:val="20"/>`+off, "one") +
			`<w:r><w:rPr><w:sz w:val="20"/>` + off + `</w:rPr><w:tab/><w:t xml:space="preserve">two</w:t></w:r>`),
	} {
		t.Run(name, func(t *testing.T) {
			want := strings.NewReplacer(">one", ">ONE", ">two", ">TWO").Replace(body)
			if name == "in both, with a tab" {
				want = heading(`<w:r><w:rPr><w:sz w:val="20"/>` + off + `</w:rPr><w:t xml:space="preserve">ONE</w:t><w:tab/><w:t xml:space="preserve">TWO</w:t></w:r>`)
			}
			assert.Equal(t, want, translatedBody(t, body, upperRuns))
		})
	}
}

// The parts of a document keep it alike, and so does a text box.
func TestTranslationKeepsWhatATextSwitchesOff_InEveryPart(t *testing.T) {
	body := heading(runWith(`<w:b w:val="0"/>`, "one"))
	box := `<w:p><w:r><w:pict><v:shape xmlns:v="urn:schemas-microsoft-com:vml"><v:textbox><w:txbxContent>` + body + `</w:txbxContent></v:textbox></v:shape></w:pict></w:r></w:p>`
	assert.Contains(t, translatedBody(t, box, upperRuns), strings.Replace(body, "one", "ONE", 1), "text box")

	for _, p := range controlParts {
		if p.relType == "" {
			continue
		}
		t.Run(p.root, func(t *testing.T) {
			content := `<w:` + p.root + ` ` + wmlNS + `>` + p.before + body + p.after + `</w:` + p.root + `>`
			pkg := docxWithParts(t, map[string]string{
				"word/document.xml":            `<w:document ` + wmlNS + `><w:body>` + plainPara("beside") + `</w:body></w:document>`,
				"word/_rels/document.xml.rels": relsOf(p.relType, strings.TrimPrefix(p.part, "word/")),
				"word/styles.xml":              strongStyles,
				p.part:                         content,
			})
			out := skeletonWriteBackRuns(t, pkg, "nb", upperRuns)
			assert.Equal(t, strings.Replace(content, "one", "ONE", 1), string(zipPart(t, out, p.part)))
		})
	}
}

// A property that is off is no code, so the block reads the same with it and
// without it.
func TestSwitchedOffPropertyIsNoCode(t *testing.T) {
	read := func(props string) *model.Block {
		b := readBlocksWith(t, strongDocx(t, heading(runWith(props, "one ")+runWith("", "two"))), "a.docx", nil)
		require.Len(t, b, 1)
		return b[0]
	}
	with, without := read(`<w:b w:val="0"/><w:color w:val="000000"/>`), read("")
	assert.Equal(t, without.SourceRuns(), with.SourceRuns())
	assert.Equal(t, model.ComputeIdentity(without), model.ComputeIdentity(with))
}

// Words that differ from the words beside them only in what they switch off are
// one text in the block. Nothing marks the place where they end, so in a
// translation the text has what most of its characters have, all of it alike.
func TestTranslationOfOneTextKeepsWhatMostOfItSwitchesOff(t *testing.T) {
	off, black := `<w:b w:val="0"/>`, `<w:color w:val="000000"/>`
	oneTwo := func([]model.Run) []model.Run { return []model.Run{model.TextR("ett to")} }
	for _, tc := range []struct{ name, runs, want string }{
		{"most words", runWith("", "one ") + runWith(off, "and three"), off},
		{"few words", runWith(off, "one ") + runWith("", "and to"), ""},
		{"one property in all words", runWith(off+black, "one ") + runWith(black, "and to"), black},
		{"two spellings", runWith(off, "one ") + runWith(`<w:b w:val="false"/>`, "dos"), off},
		{"white space beside the words", runWith("", " ") + runWith(off, "one") + runWith("", " ") + runWith(off, "to"), off},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, heading(runWith(tc.want, "ett to")), translatedBody(t, heading(tc.runs), oneTwo))
		})
	}
}

// A translation with another number of texts than its source has no run to take
// the properties of. It gets what most of the paragraph switches off.
func TestTranslationWithAnotherNumberOfTextsKeepsWhatMostSwitchOff(t *testing.T) {
	inOne := func([]model.Run) []model.Run { return []model.Run{model.TextR("ONE TWO")} }
	off, big := `<w:b w:val="0"/>`, `<w:sz w:val="40"/>`
	for _, tc := range []struct{ name, runs, want string }{
		{"in every text", runWith(off, "one ") + runWith(off+`<w:u w:val="single"/>`, "two"), off},
		{"in few", runWith(off, "one ") + runWith(big+`<w:u w:val="single"/>`, "two three"), ""},
		{"in every text that is not bold", runWith(off, "one ") + runWith(`<w:b/>`, "two three"), off},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, heading(runWith(tc.want, "ONE TWO")), translatedBody(t, heading(tc.runs), inOne))
		})
	}
}

// A code that switches a property on takes the place of the property switched
// off, so no run states both.
func TestTranslationSwitchesOnWhatTheTextHadOff(t *testing.T) {
	bold := func([]model.Run) []model.Run {
		return []model.Run{
			{PcOpen: &model.PcOpenRun{ID: "1", Type: TypeBold}}, model.TextR("ONE"), {PcClose: &model.PcCloseRun{ID: "1", Type: TypeBold}},
		}
	}
	black := `<w:color w:val="000000"/>`
	assert.Equal(t, heading(runWith(black+`<w:b/>`, "ONE")),
		translatedBody(t, heading(runWith(`<w:b w:val="0"/>`+black, "one")), bold))
}

func TestTranslationKeepsTheKindOfUnderline(t *testing.T) {
	for _, kind := range []string{"single", "double", "dotted", "words"} {
		u := `<w:u w:val="` + kind + `"/>`
		body := heading(runWith("", "one ") + runWith(u, "two"))
		assert.Equal(t, strings.NewReplacer(">one", ">ONE", ">two", ">TWO").Replace(body), translatedBody(t, body, upperRuns))
	}
}

// The words beside a hidden one, and beside a run without characters, keep their
// own size and color.
func TestTranslationKeepsTheFormattingBesideARunWithoutText(t *testing.T) {
	big, red := `<w:sz w:val="40"/>`, `<w:color w:val="FF0000"/>`
	for name, between := range map[string]string{
		"hidden": runWith(`<w:vanish/>`, "secret "),
		"empty":  runWith(`<w:i/>`, ""),
	} {
		t.Run(name, func(t *testing.T) {
			got := translatedBody(t, heading(runWith(big, "one ")+between+runWith(red, "two")), upperRuns)
			assert.Contains(t, got, runWith(big, "ONE "))
			assert.Contains(t, got, runWith(red, "TWO"))
			if name == "hidden" {
				assert.Contains(t, got, between, "a hidden word stays as it is")
			}
		})
	}
}
