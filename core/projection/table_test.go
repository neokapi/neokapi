package projection

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
)

// A document can put any number of tables inside one another. Below a depth no
// document needs, their texts are texts of the cell.
func TestAssembleTable_NestedVeryDeep(t *testing.T) {
	const deep = 50_000
	var parts []*model.Part
	for i := range deep {
		parts = append(parts,
			&model.Part{Type: model.PartGroupStart, Resource: &model.GroupStart{Type: model.RoleTable}},
			&model.Part{Type: model.PartGroupStart, Resource: &model.GroupStart{Type: RoleTableRow}},
			&model.Part{Type: model.PartBlock, Resource: model.NewBlock(strconv.Itoa(i), "x")})
	}
	for range 2 * deep {
		parts = append(parts, &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{}})
	}
	end, table := AssembleTable(parts, 0)
	assert.Equal(t, len(parts)-1, end)
	blocks := table.Rows[0].Cells[0].Blocks()
	for _, cell := range table.Rows[0].Cells[1:] {
		blocks = append(blocks, cell.Blocks()...)
	}
	assert.Len(t, blocks, deep)
	depth := 1
	for at := table; ; depth++ {
		var inner *Table
		for _, cell := range at.Rows[0].Cells {
			for _, c := range cell.Content {
				if c.Table != nil {
					inner = c.Table
				}
			}
		}
		if inner == nil {
			break
		}
		at = *inner
	}
	assert.Equal(t, mostNested, depth)
}
