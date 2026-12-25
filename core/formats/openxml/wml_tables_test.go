package openxml

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/internal/testutil/tabletest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projection"
)

// grid builds a Word table. A cell is its text, "" for an empty one, and may
// begin with properties in braces: "{gridSpan=2}Name".
func grid(columns int, rows ...[]string) string {
	var b strings.Builder
	b.WriteString(`<w:tbl><w:tblPr/><w:tblGrid>` + strings.Repeat(`<w:gridCol w:w="100"/>`, columns) + `</w:tblGrid>`)
	for _, row := range rows {
		b.WriteString(gridRow("", row...))
	}
	b.WriteString(`</w:tbl>`)
	return b.String()
}

func gridRow(props string, cells ...string) string {
	var b strings.Builder
	b.WriteString(`<w:tr>`)
	if props != "" {
		b.WriteString(`<w:trPr>` + props + `</w:trPr>`)
	}
	for _, cell := range cells {
		b.WriteString(`<w:tc><w:tcPr><w:tcW w:w="100" w:type="dxa"/>`)
		if props, text, ok := strings.Cut(strings.TrimPrefix(cell, "{"), "}"); ok && strings.HasPrefix(cell, "{") {
			for p := range strings.SplitSeq(props, " ") {
				name, value, _ := strings.Cut(p, "=")
				b.WriteString(`<w:` + name)
				if value != "" {
					b.WriteString(` w:val="` + value + `"`)
				}
				b.WriteString(`/>`)
			}
			cell = text
		}
		b.WriteString(`</w:tcPr>`)
		if cell == "" {
			b.WriteString(`<w:p w:rsidR="00B2"/>`)
		} else {
			b.WriteString(plainPara(cell))
		}
		b.WriteString(`</w:tc>`)
	}
	b.WriteString(`</w:tr>`)
	return b.String()
}

func inGrid(rows ...string) string {
	return `<w:tbl><w:tblPr/><w:tblGrid><w:gridCol w:w="100"/></w:tblGrid>` + strings.Join(rows, "") + `</w:tbl>`
}

func TestWordTable_KeepsItsEmptyCells(t *testing.T) {
	text := func(rows ...string) tabletest.Table { return rows }
	for _, tc := range []struct {
		name, body string
		want       []tabletest.Table
	}{
		{
			"labels on the left and empty fields on the right",
			grid(2, []string{"Name", ""}, []string{"Address", ""}, []string{"Phone", ""}, []string{"Email", ""}, []string{"Date", ""}, []string{"Place", ""}, []string{"Signature", ""}),
			[]tabletest.Table{text("Name | -", "Address | -", "Phone | -", "Email | -", "Date | -", "Place | -", "Signature | -")},
		},
		{"one empty cell", plainPara("Before") + grid(1, []string{""}) + plainPara("After"), []tabletest.Table{text("-")}},
		{"one empty cell at the start", grid(1, []string{""}) + plainPara("After"), []tabletest.Table{text("-")}},
		{
			"rows that hold only their first cell",
			grid(5, []string{"Item", "Size", "Price", "Count", "Sum"}, []string{"Pump", "", "", "", ""}, []string{"Hose", "", "", "", ""}),
			[]tabletest.Table{text("Item | Size | Price | Count | Sum", "Pump | - | - | - | -", "Hose | - | - | - | -")},
		},
		{
			"a heading row that starts with an empty cell",
			inGrid(gridRow(`<w:tblHeader/>`, "", "Name", "Phone", "Email"), gridRow("", "Buyer", "Ada", "555", ""), gridRow("", "Seller", "", "556", "")),
			[]tabletest.Table{text("- | Name | Phone | Email", "Buyer | Ada | 555 | -", "Seller | - | 556 | -")},
		},
		{
			"a first row whose second cell covers two columns",
			grid(3, []string{"Contact", "{gridSpan=2}Details"}, []string{"2", "", ""}, []string{"3", "", ""}, []string{"4", "", ""}, []string{"5", "", ""}, []string{"6", "", ""}, []string{"7", "", ""}, []string{"8", "", ""}),
			[]tabletest.Table{text("Contact | Details<2x1>", "2 | - | -", "3 | - | -", "4 | - | -", "5 | - | -", "6 | - | -", "7 | - | -", "8 | - | -")},
		},
		{
			"empty rows in the middle, above and below",
			grid(2, []string{"", ""}, []string{"First", "Second"}, []string{"", ""}, []string{"", "Last"}, []string{"", ""}, []string{"", ""}),
			[]tabletest.Table{text("- | -", "First | Second", "- | -", "- | Last", "- | -", "- | -")},
		},
		{
			"a cell merged downwards beside empty cells",
			grid(3, []string{"{vMerge=restart}Group", "One", ""}, []string{"{vMerge}", "", ""}, []string{"{vMerge}", "", "Two"}),
			[]tabletest.Table{text("Group<1x3> | One | -", "- | -", "- | Two")},
		},
		{
			"an empty cell merged downwards",
			grid(2, []string{"{vMerge=restart}", "One"}, []string{"{vMerge}", "Two"}),
			[]tabletest.Table{text("- | One", "- | Two")},
		},
		{
			"rows that leave out columns at their ends",
			inGrid(gridRow(`<w:gridBefore w:val="1"/><w:gridAfter w:val="1"/>`, "A", "B"), gridRow("", "C", "", "", "D")),
			[]tabletest.Table{text("- | A | B | -", "C | - | - | D")},
		},
		{
			"a grid that does not match the rows",
			grid(9, []string{"A", ""}, []string{"", "B"}),
			[]tabletest.Table{text("A | -", "- | B")},
		},
		{
			"a table with no text between two texts and two tables",
			grid(2, []string{"A", ""}) + plainPara("Between") + grid(2, []string{"", ""}, []string{"", ""}) + `<w:p/>` + grid(1, []string{""}) + grid(2, []string{"", "B"}),
			[]tabletest.Table{text("A | -"), text("- | -", "- | -"), text("-"), text("- | B")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pkg := replayDocx(t, tc.body)
			assert.Equal(t, tc.want, tabletest.Draw(t, readParts(t, pkg, "a.docx")))
			assert.Equal(t, replayDocHead+tc.body+replayDocTail, string(zipPartBytes(t, skeletonRoundtripBytes(t, pkg, "a.docx"), "word/document.xml")),
				"the file goes back byte for byte")
		})
	}
}

func TestWordTable_SeveralTextsInACell(t *testing.T) {
	cell := `<w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr>` + plainPara("One") + `<w:p/>` + plainPara("Two") + `</w:tc>`
	body := inGrid(`<w:tr>`+cell+`</w:tr>`, gridRow("", "A", "B"))
	assert.Equal(t, []tabletest.Table{{"One / Two<2x1>", "A | B"}}, tabletest.Draw(t, readParts(t, replayDocx(t, body), "a.docx")))
}

func TestWordTable_InACell(t *testing.T) {
	inner := grid(2, []string{"", "Inner"})
	cell := `<w:tc><w:tcPr/>` + plainPara("Above") + inner + plainPara("Below") + `</w:tc>`
	body := inGrid(`<w:tr>`+cell+`<w:tc><w:tcPr/><w:p/></w:tc></w:tr>`, gridRow("", "", "Last"))
	parts := readParts(t, replayDocx(t, body), "a.docx")
	assert.Equal(t, []tabletest.Table{{"Above / [table] / Below | -", "- | Last"}, {"- | Inner"}}, tabletest.Draw(t, parts))

	var places []string
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && b.Type != "property" {
			s, _ := b.Structure()
			require.NotNil(t, s.Cell, b.SourceText())
			places = append(places, b.SourceText()+" "+strconv.Itoa(s.Cell.Row)+","+strconv.Itoa(s.Cell.Column)+" of "+strconv.Itoa(s.Cell.Columns))
		}
	}
	assert.Equal(t, []string{"Above 1,1 of 2", "Inner 1,2 of 2", "Below 1,1 of 2", "Last 2,2 of 2"}, places)
}

// A file can claim any number. What is recorded, and what is drawn from it,
// follows the cells it holds.
func TestWordTable_ClaimsNoTableHas(t *testing.T) {
	const huge = "2147483647"
	for name, body := range map[string]string{
		"a cell over two billion columns":   grid(2, []string{"{gridSpan=" + huge + "}A", "B"}, []string{"C", ""}),
		"a row that leaves out two billion": inGrid(gridRow(`<w:gridBefore w:val="`+huge+`"/><w:gridAfter w:val="`+huge+`"/>`, "A"), gridRow("", "B", "")),
		"a number too long to read":         grid(2, []string{"{gridSpan=99999999999999999999}A", "B"}),
		"a number below none":               grid(2, []string{"{gridSpan=-4}A", "B"}),
	} {
		t.Run(name, func(t *testing.T) {
			parts := readParts(t, replayDocx(t, body), "a.docx")
			cells := 0
			projection.ProjectStream(parts).Walk(func(n *projection.RenderNode) bool {
				cells++
				return true
			})
			assert.Less(t, cells, 3000)
			for _, p := range parts {
				if b, ok := p.Resource.(*model.Block); ok {
					if s, _ := b.Structure(); s != nil && s.Cell != nil {
						assert.LessOrEqual(t, s.Cell.Column, model.MaxTableColumns)
						assert.LessOrEqual(t, s.Cell.Columns, model.MaxTableColumns)
					}
				}
			}
		})
	}
}

// The size of a table is known only at its end, so its blocks wait for it. They
// come in the order of the document all the same, and only once.
func TestWordTable_KeepsTheOrder(t *testing.T) {
	body := plainPara("Before") + grid(2, []string{"A", ""}, []string{"", "B"}) + plainPara("Between") + grid(1, []string{""}) + plainPara("After")
	var got bytes.Buffer
	for _, p := range readParts(t, replayDocx(t, body), "a.docx") {
		switch r := p.Resource.(type) {
		case *model.Block:
			if r.Type != "property" {
				got.WriteString(r.SourceText() + " ")
			}
		case *model.GroupStart:
			got.WriteString("<" + r.Type + " ")
		case *model.GroupEnd:
			got.WriteString("> ")
		}
	}
	assert.Equal(t, "Before <table <table-row A > <table-row B > > Between <table <table-row > > After ", got.String())
}
