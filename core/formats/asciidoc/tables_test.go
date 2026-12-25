package asciidoc_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/internal/testutil/tabletest"
	"github.com/neokapi/neokapi/core/model"
)

func TestTable_KeepsItsEmptyCells(t *testing.T) {
	for _, tc := range tabletest.Plain {
		t.Run(tc.Name, func(t *testing.T) {
			var b strings.Builder
			fmt.Fprintf(&b, "Before.\n\n[cols=%d]\n|===\n", len(tc.Rows[0]))
			for _, row := range tc.Rows {
				b.WriteString("|" + strings.Join(row, " |") + "\n")
			}
			b.WriteString("|===\n\nAfter.\n")
			assert.Equal(t, []tabletest.Table{tabletest.Drawn(tc.Rows)}, tabletest.Draw(t, readParts(t, b.String())))
			assert.Equal(t, b.String(), skelRoundtrip(t, b.String(), ""))
		})
	}
}

func TestTable_MergedCells(t *testing.T) {
	for _, tc := range []struct {
		name, table string
		want        tabletest.Table
	}{
		{"a cell over two columns", "|Contact 2+|Details\n|A | |\n| | |C", tabletest.Table{"Contact | Details<2x1>", "A | - | -", "- | - | C"}},
		{"a cell over three rows", ".3+|Group |One |\n| |\n| |Two", tabletest.Table{"Group<1x3> | One | -", "- | -", "- | Two"}},
		{"a cell in the middle over two rows", "|A .2+|B |C\n|D |E", tabletest.Table{"A | B<1x2> | C", "D | E"}},
		{"an empty cell over two rows", ".2+| |A |B\n|C |D", tabletest.Table{"- | A | B", "- | C | D"}},
		{"a cell that claims more rows than there are cells", "|A .999999999+|B |C\n|D |E", tabletest.Table{"A | B<1x2> | C", "D | E"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, []tabletest.Table{tc.want}, tabletest.Draw(t, readParts(t, "[cols=3]\n|===\n"+tc.table+"\n|===\n")))
		})
	}
}

// Without a cols attribute, the first line says how many columns there are.
func TestTable_ColumnsOfTheFirstLine(t *testing.T) {
	parts := readParts(t, "|===\n|Contact 2+|Details\n|A | |B\n|===\n")
	assert.Equal(t, []tabletest.Table{{"Contact | Details<2x1>", "A | - | B"}}, tabletest.Draw(t, parts))
}

// A document can claim any number of columns and any span.
func TestTable_ClaimsNoTableHas(t *testing.T) {
	for name, table := range map[string]string{
		"a cell over a billion columns": "|===\n999999999+|A\n|B\n|===\n",
		"a number too long to read":     "|===\n99999999999999999999.99999999999999999999+|A\n|B\n|===\n",
		"a billion columns":             "[cols=999999999]\n|===\n|A\n|B\n|===\n",
	} {
		t.Run(name, func(t *testing.T) {
			parts := readParts(t, table)
			assert.Less(t, len(parts), 20)
			for _, p := range parts {
				if g, ok := p.Resource.(*model.GroupStart); ok && g.Type == "table" {
					assert.Equal(t, "16384", g.Properties[model.PropTableColumns])
				}
				if b, ok := p.Resource.(*model.Block); ok {
					s, _ := b.Structure()
					assert.LessOrEqual(t, s.ColSpan, model.MaxTableColumns)
					assert.LessOrEqual(t, s.RowSpan, model.MaxTableRows)
				}
			}
			cells := 0
			for _, row := range tabletest.FromGroups(parts)[0] {
				cells += strings.Count(row, "|") + 1
			}
			assert.Less(t, cells, 100, "what is drawn follows the cells")
		})
	}
}

// Every cell of a big table is kept, whatever it claims to cover.
func TestTable_ManyCellsThatClaimEverything(t *testing.T) {
	const cells = 200_000
	table := "[cols=16384]\n|===\n" + strings.Repeat("9999.9999+|x\n", cells) + "|===\n"
	assert.Len(t, readBlocks(t, table), cells)
}

// A row in which no cell could stand is no row: the text after it is kept.
func TestTable_RowCoveredFromAbove(t *testing.T) {
	parts := readParts(t, "[cols=2]\n|===\n.5+|A .5+|B\n|C |D\n|===\n")
	assert.Equal(t, []tabletest.Table{{"A | B", "C | D"}}, tabletest.FromGroups(parts))
}

// A cell is named by its row and its column, so an empty cell that gets a text
// leaves the names of the others as they are.
func TestTable_NamesCountTheEmptyCells(t *testing.T) {
	names := func(second string) map[string]string {
		out := map[string]string{}
		for _, p := range readParts(t, "[cols=3]\n|===\n|A |"+second+" |C\n| | |D\n|===\n") {
			if b, ok := p.Resource.(*model.Block); ok {
				out[b.SourceText()] = b.Name
			}
		}
		return out
	}
	assert.Equal(t, map[string]string{"A": "table/r0c0", "C": "table/r0c2", "D": "table/r1c2"}, names(""))
	assert.Equal(t, map[string]string{"A": "table/r0c0", "B": "table/r0c1", "C": "table/r0c2", "D": "table/r1c2"}, names("B"))
}

// A pipe after a backslash is text of its cell, and one that a translation
// brings is written with a backslash.
func TestTable_PipeInACell(t *testing.T) {
	const file = "|===\n| a \\| b | c\n\n| d | e\n|===\n"
	parts := readParts(t, file)
	assert.Equal(t, []tabletest.Table{{`a \| b | c`, "d | e"}}, tabletest.FromGroups(parts))
	assert.Equal(t, file, skelRoundtrip(t, file, ""))
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok {
			b.SetTargetText("nb", strings.NewReplacer("d", "d | d", "a", "A").Replace(b.SourceText()))
		}
	}
	assert.Equal(t, "|===\n| A \\| b | c\n\n| d \\| d | e\n|===\n", writeOriginalParts(t, file, parts, "nb"))
}
