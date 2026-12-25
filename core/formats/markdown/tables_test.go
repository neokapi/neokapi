package markdown_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/internal/testutil/tabletest"
)

func TestTable_KeepsItsEmptyCells(t *testing.T) {
	for _, tc := range tabletest.Plain {
		t.Run(tc.Name, func(t *testing.T) {
			var b strings.Builder
			b.WriteString("Before.\n\n")
			for i, row := range tc.Rows {
				b.WriteString("| " + strings.Join(row, " | ") + " |\n")
				if i == 0 {
					b.WriteString(strings.Repeat("| --- ", len(row)) + "|\n")
				}
			}
			b.WriteString("\nAfter.\n")
			assert.Equal(t, []tabletest.Table{tabletest.Drawn(tc.Rows)}, tabletest.Draw(t, readParts(t, b.String())))
			assert.Equal(t, b.String(), roundtripWithSkeleton(t, b.String()))
		})
	}
}

// The delimiter row says how many columns the table has: a short row is filled
// up, and a cell too many is no cell.
func TestTable_RowsOfOtherLengths(t *testing.T) {
	got := tabletest.Draw(t, readParts(t, "| A | B | C |\n|---|---|---|\n| D |\n| E | F | G | H |\n"))
	assert.Equal(t, []tabletest.Table{{"A | B | C", "D | - | -", "E | F | G"}}, got)
}
