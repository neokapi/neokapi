package openxml

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
)

// docxWithLists is a Word document with the given body, styles and numbering.
func docxWithLists(t *testing.T, body, styles, numbering string) []byte {
	t.Helper()
	return zipBytes(t, [][2]string{
		{"[Content_Types].xml", validContentTypes},
		{"_rels/.rels", validRootRels},
		{"word/_rels/document.xml.rels", relsOf(relTypeStyles, "styles.xml", relTypeNumbering, "numbering.xml")},
		{"word/document.xml", `<w:document ` + nsWML + `><w:body>` + body + `</w:body></w:document>`},
		{"word/styles.xml", `<w:styles ` + nsWML + `>` + styles + `</w:styles>`},
		{"word/numbering.xml", `<w:numbering ` + nsWML + ` xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006">` + numbering + `</w:numbering>`},
	})
}

// lvl is a level of a definition, and num a list.
func lvl(level, format, text, more string) string {
	return `<w:lvl w:ilvl="` + level + `"><w:start w:val="1"/><w:numFmt w:val="` + format + `"/>` + more + `<w:lvlText w:val="` + text + `"/></w:lvl>`
}

func num(id, abstract, more string) string {
	return `<w:num w:numId="` + id + `"><w:abstractNumId w:val="` + abstract + `"/>` + more + `</w:num>`
}

func abstractNum(id string, parts ...string) string {
	return `<w:abstractNum w:abstractNumId="` + id + `">` + strings.Join(parts, "") + `</w:abstractNum>`
}

// item is a paragraph at a level of a list. An empty value leaves its element out.
func item(id, level, text string) string {
	props := ""
	if level != "" {
		props += `<w:ilvl w:val="` + level + `"/>`
	}
	if id != "" {
		props += `<w:numId w:val="` + id + `"/>`
	}
	return wp("<w:numPr>"+props+"</w:numPr>", wr("", text))
}

func styled(id, text string) string { return wp(`<w:pStyle w:val="`+id+`"/>`, wr("", text)) }

func numbersOf(t *testing.T, data []byte) []string {
	t.Helper()
	var out []string
	for _, b := range readBlocksWith(t, data, "x.docx", nil) {
		line := b.SourceText()
		if b.SemanticRole() == model.RoleListItem {
			marker := b.ListMarker()
			if marker == "" {
				marker = "•"
			}
			line = marker + " " + line
		}
		out = append(out, line)
	}
	return out
}

func TestWMLListNumbers(t *testing.T) {
	outline := abstractNum("0", lvl("0", "decimal", "%1.", ""), lvl("1", "lowerLetter", "%2)", ""), lvl("2", "decimal", "%1.%2.%3", "<w:isLgl/>"))
	const start5 = `<w:lvlOverride w:ilvl="0"><w:startOverride w:val="5"/></w:lvlOverride>`
	tests := map[string]struct {
		body, styles, numbering string
		want                    []string
	}{
		"three levels": {
			body:      item("1", "0", "A") + item("1", "1", "B") + item("1", "1", "C") + item("1", "2", "D") + item("1", "0", "E") + item("1", "1", "F"),
			numbering: outline + num("1", "0", ""),
			want:      []string{"1. A", "a) B", "b) C", "1.2.1 D", "2. E", "a) F"},
		},
		"text between the items, and an empty item that counts": {
			body:      item("1", "0", "A") + wp("", wr("", "Text")) + wp(`<w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr>`) + item("1", "0", "B"),
			numbering: outline + num("1", "0", ""),
			want:      []string{"1. A", "Text", "3. B"},
		},
		"two lists of one definition count on": {
			body:      item("1", "0", "A") + item("2", "0", "B"),
			numbering: outline + num("1", "0", "") + num("2", "0", ""),
			want:      []string{"1. A", "2. B"},
		},
		"a list that starts at a number of its own": {
			body:      item("1", "0", "A") + item("2", "0", "B") + item("2", "0", "C"),
			numbering: outline + num("1", "0", "") + num("2", "0", start5),
			want:      []string{"1. A", "5. B", "6. C"},
		},
		"a level that a list replaces": {
			body:      item("1", "0", "A"),
			numbering: outline + num("1", "0", `<w:lvlOverride w:ilvl="0">`+lvl("0", "upperRoman", "(%1)", "")+`</w:lvlOverride>`),
			want:      []string{"(I) A"},
		},
		"a level that never starts again": {
			body:      item("1", "0", "A") + item("1", "1", "B") + item("1", "0", "C") + item("1", "1", "D"),
			numbering: abstractNum("0", lvl("0", "decimal", "%1.", ""), lvl("1", "decimal", "%2)", `<w:lvlRestart w:val="0"/>`)) + num("1", "0", ""),
			want:      []string{"1. A", "1) B", "2. C", "2) D"},
		},
		"bullets, and kinds of numbers that are not known": {
			body: item("1", "0", "A") + item("2", "0", "B") + item("3", "0", "C") + item("9", "0", "D"),
			numbering: abstractNum("0", lvl("0", "bullet", "", "")) + abstractNum("1", lvl("0", "cardinalText", "%1.", "")) +
				abstractNum("2", `<w:lvl w:ilvl="0"><mc:AlternateContent><mc:Choice Requires="w14"><w:numFmt w:val="custom" w:format="001, 002"/></mc:Choice><mc:Fallback><w:numFmt w:val="decimal"/></mc:Fallback></mc:AlternateContent><w:lvlText w:val="%1."/></w:lvl>`) +
				num("1", "0", "") + num("2", "1", "") + num("3", "2", ""),
			want: []string{"• A", "• B", "• C", "• D"},
		},
		"a level without an index, and one with a text that is too long": {
			body: item("1", "0", "A") + item("2", "0", "B"),
			numbering: abstractNum("0", `<w:lvl><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/></w:lvl>`) +
				abstractNum("1", lvl("0", "decimal", "%1"+strings.Repeat("x", maxLevelText), "")) + num("1", "0", "") + num("2", "1", ""),
			want: []string{"1. A", "• B"},
		},
		"a list in the text box of an item does not count with it": {
			body: item("1", "0", "A") + wp(`<w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr>`, wr("", "B"),
				`<w:r><w:pict><v:shape xmlns:v="urn:schemas-microsoft-com:vml"><v:textbox><w:txbxContent>`+item("2", "0", "In the box")+`</w:txbxContent></v:textbox></v:shape></w:pict></w:r>`) + item("1", "0", "C"),
			numbering: outline + abstractNum("1", lvl("0", "upperLetter", "%1.", "")) + num("1", "0", "") + num("2", "1", ""),
			want:      []string{"1. A", "In the box", "2. B", "3. C"},
		},
		"letters after z, and a zero in front": {
			body: item("1", "0", "A") + item("2", "0", "B"),
			numbering: abstractNum("0", `<w:lvl w:ilvl="0"><w:start w:val="28"/><w:numFmt w:val="lowerLetter"/><w:lvlText w:val="%1."/></w:lvl>`) +
				abstractNum("1", lvl("0", "decimalZero", "%1", "")) + num("1", "0", "") + num("2", "1", ""),
			want: []string{"bb. A", "01 B"},
		},
		"styles with a list": {
			body: styled("Number", "A") + styled("Second", "B") + styled("Own", "C") + wp(`<w:pStyle w:val="Number"/><w:numPr><w:numId w:val="0"/></w:numPr>`, wr("", "Off")),
			styles: `<w:style w:type="paragraph" w:styleId="Number"><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr></w:style>
				<w:style w:type="paragraph" w:styleId="Second"><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr></w:style>
				<w:style w:type="paragraph" w:styleId="Own"><w:basedOn w:val="Number"/></w:style>`,
			numbering: abstractNum("0", lvl("0", "decimal", "%1.", `<w:pStyle w:val="Number"/>`), lvl("1", "lowerLetter", "%2)", `<w:pStyle w:val="Second"/>`)) + num("1", "0", ""),
			want:      []string{"1. A", "a) B", "2. C", "Off"},
		},
		"a definition that is a numbering style": {
			body:      item("2", "0", "A") + item("1", "0", "B"),
			numbering: abstractNum("0", `<w:styleLink w:val="Steps"/>`, lvl("0", "decimal", "Step %1:", "")) + abstractNum("1", `<w:numStyleLink w:val="Steps"/>`) + num("1", "0", "") + num("2", "1", ""),
			want:      []string{"Step 1: A", "Step 2: B"},
		},
		"a heading counts and has no number of its own": {
			body:      wp(`<w:pStyle w:val="Heading1"/><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr>`, wr("", "Title")) + item("1", "1", "A") + item("1", "0", "B"),
			numbering: outline + num("1", "0", ""),
			want:      []string{"Title", "a) A", "2. B"},
		},
		"the numbering before a tracked change": {
			body:      wp(`<w:pPrChange w:id="1" w:author="a"><w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr></w:pPr></w:pPrChange>`, wr("", "Text")) + item("1", "0", "A"),
			numbering: outline + num("1", "0", ""),
			want:      []string{"Text", "1. A"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, numbersOf(t, docxWithLists(t, tt.body, tt.styles, tt.numbering)))
		})
	}
}

// A document without numbering.xml, and one that ends in the middle of it, are read
// as before.
func TestWMLListNumbers_DamagedNumbering(t *testing.T) {
	assert.Equal(t, []string{"• A"}, numbersOf(t, docxWithLists(t, item("1", "0", "A"), "", "")))

	w := readWordLists([]byte(`<w:numbering xmlns:w="w"><w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num><w:abstractNum w:abstractNumId="0"><w:lvl w:ilvl="0"><w:start`), nil)
	assert.NotNil(t, w)
	deep := strings.Repeat("<mc:Choice>", 100_000)
	assert.NotNil(t, readWordLists([]byte(`<w:numbering xmlns:w="w" xmlns:mc="m"><w:abstractNum w:abstractNumId="0"><w:lvl w:ilvl="0">`+deep), nil))
}
