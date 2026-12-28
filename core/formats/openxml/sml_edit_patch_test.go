package openxml

// okapi-filter: openxml

import (
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
)

// TestSMLEditedSource checks that an edit of a string's source changes the words
// of its element and leaves the rest of the element as the file has it. A string
// of a LibreOffice workbook has xml:space="preserve" whether its text needs it
// or not.
func TestSMLEditedSource(t *testing.T) {
	const bold, guide = `<rPr><b val="true"/><sz val="11"/></rPr>`, `<rPh sb="0" eb="1"><t>client</t></rPh>`
	cases := []struct {
		name, item, want string
		edit             func(string) string // guest for client when nil
	}{
		{name: "the attribute stays", item: `<t xml:space="preserve">Your client</t>`, want: `<t xml:space="preserve">Your guest</t>`},
		{name: "a character reference stays", item: `<t>A client&#8217;s day &#38; more</t>`, want: `<t>A guest&#8217;s day &#38; more</t>`},
		{name: "indentation stays", item: "\n  <r>\n    " + bold + "\n    <t>Our client</t>\n  </r>\n", want: "\n  <r>\n    " + bold + "\n    <t>Our guest</t>\n  </r>\n"},
		{
			name: "runs with the same properties stay",
			item: `<r>` + bold + `<t xml:space="preserve">One </t></r><r>` + bold + `<t>client</t></r><r><t xml:space="preserve"> each</t></r>`,
			want: `<r>` + bold + `<t xml:space="preserve">One </t></r><r>` + bold + `<t>guest</t></r><r><t xml:space="preserve"> each</t></r>`,
		},
		{name: "a reading guide stays", item: `<t xml:space="preserve">client</t>` + guide, want: `<t xml:space="preserve">guest</t>` + guide},
		{
			name: "text that ends with a space gets the attribute", item: `<t>Don&#8217;t</t>`, want: `<t xml:space="preserve">Don&#8217;t </t>`,
			edit: func(s string) string { return s + " " },
		},
		{
			name: "a string that loses all text of a run is written new", item: `<r><t xml:space="preserve">One </t></r><r>` + bold + `<t xml:space="preserve">client</t></r>`,
			want: `<t xml:space="preserve">One </t>`,
			edit: func(s string) string { return strings.TrimSuffix(s, "client") },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sst := sourceFormSST(`<si>` + tc.item + `</si>`)
			out := editSourceInPlace(t, richTextPackage(t, sst), "form.xlsx", func(b *model.Block) {
				if b.Type != "shared-string" {
					return
				}
				was := []rune(b.SourceText())
				edit := tc.edit
				if edit == nil {
					edit = func(s string) string { return strings.Replace(s, "client", "guest", 1) }
				}
				now := []rune(edit(string(was)))
				at := 0
				for at < len(was) && at < len(now) && was[at] == now[at] {
					at++
				}
				tail := 0
				for tail < len(was)-at && tail < len(now)-at && was[len(was)-1-tail] == now[len(now)-1-tail] {
					tail++
				}
				b.EditSourceRuns(model.ApplyTextEdits(b.SourceRuns(), []model.TextEdit{{
					Start: at, End: len(was) - tail, Replacement: string(now[at : len(now)-tail]),
				}}))
			})
			assert.Equal(t, sourceFormSST(`<si>`+tc.want+`</si>`), string(zipPartBytes(t, out, "xl/sharedStrings.xml")))
		})
	}
}
