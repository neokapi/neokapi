package openxml

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// A cell of a slide or a worksheet records its row and column in the table.
// The columns a merged cell covers, and the cells a sheet leaves empty, are
// counted.
func TestCellPositions(t *testing.T) {
	at := func(t *testing.T, file string) (map[string]string, map[string]bool) {
		t.Helper()
		data, err := os.ReadFile("testdata/" + file)
		require.NoError(t, err)
		cells, tables := map[string]string{}, map[string]bool{}
		names := map[string]bool{}
		for _, b := range readBlocksWith(t, data, file, nil) {
			names[b.Name] = true
			if s, ok := b.Structure(); ok && s != nil && s.Cell != nil {
				cells[b.SourceText()] = fmt.Sprintf("%d,%d", s.Cell.Row, s.Cell.Column)
				tables[s.Cell.Table] = true
				assert.True(t, names[s.Cell.Table], "%s refers to a block read before it or itself", b.Name)
			} else {
				assert.NotEqual(t, model.RoleTableCell, b.SemanticRole(), "%s is a cell with no position", b.Name)
			}
		}
		return cells, tables
	}

	t.Run("slide", func(t *testing.T) {
		cells, tables := at(t, "table.pptx")
		assert.Len(t, tables, 1)
		assert.Equal(t, "1,1", cells["Plan"])
		assert.Equal(t, "2,2", cells["€0"])
		assert.Equal(t, "4,1", cells["Enterprise, custom terms"])
		assert.Equal(t, "4,3", cells["Daily"], "the merged cell before it covers two columns")
	})
	t.Run("worksheet", func(t *testing.T) {
		data, err := os.ReadFile("testdata/EksempelFiltrering.xlsx")
		require.NoError(t, err)
		n := 0
		for _, b := range readBlocksWith(t, data, "EksempelFiltrering.xlsx", nil) {
			ref := b.Properties["cell"]
			s, ok := b.Structure()
			if !ok || s == nil || s.Cell == nil || ref == "" {
				continue
			}
			n++
			col, row, ok := parseCellRefA1(ref)
			require.True(t, ok)
			assert.Equal(t, [2]int{row + 1, col + 1}, [2]int{s.Cell.Row, s.Cell.Column}, ref)
		}
		assert.Positive(t, n)
	})
}
