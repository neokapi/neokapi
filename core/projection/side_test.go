package projection

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
)

func aligned(text string, align model.Align) *model.Block {
	b := model.NewBlock("b", text)
	b.MarkAppearance(model.AppearanceAnnotation{Align: align}, nil)
	return b
}

func TestSideOf(t *testing.T) {
	center, end, plain := aligned("a", model.AlignCenter), aligned("a", model.AlignEnd), model.NewBlock("b", "a")
	for want, cells := range map[Side][][]*model.Block{
		SideNone:   {nil, {plain}, {aligned("a", model.AlignJustify)}, {center, end}, {center, plain}, {plain, center}, {end, aligned("ب", model.AlignEnd)}},
		SideCenter: {{center}, {center, center}, {aligned("ب", model.AlignCenter)}},
		SideRight:  {{end}, {end, end}},
		SideLeft:   {{aligned("ب", model.AlignEnd)}},
	} {
		for _, cell := range cells {
			assert.Equal(t, want, SideOf(cell, (*model.Block).SourceRuns))
		}
	}
}

func TestColumnSides(t *testing.T) {
	cell := func(column int, blocks ...*model.Block) TableCell {
		c := TableCell{Column: column, ColSpan: 1, RowSpan: 1}
		for _, b := range blocks {
			c.Content = append(c.Content, CellContent{Block: b})
		}
		return c
	}
	heading := func(column int, b *model.Block) TableCell {
		c := cell(column, b)
		c.Header = true
		return c
	}
	center, end, plain := aligned("a", model.AlignCenter), aligned("a", model.AlignEnd), model.NewBlock("b", "a")
	wide := cell(0, center)
	wide.ColSpan = 2
	table := Table{Columns: 6, Rows: []TableRow{
		{Header: true, Cells: []TableCell{heading(0, center), heading(1, center), heading(2, center), heading(3, end), heading(4, plain)}},
		{Cells: []TableCell{wide}},
		{Cells: []TableCell{cell(0, end), cell(1, plain), cell(2, end), cell(3), cell(4, end)}},
		{Cells: []TableCell{cell(0, end), cell(1, plain), cell(2, center), cell(3, aligned(" ", model.AlignCenter)), cell(4), cell(5)}},
	}}
	assert.Equal(t, map[int]Side{0: SideRight, 3: SideRight, 4: SideRight}, table.ColumnSides((*model.Block).SourceRuns))
	assert.Empty(t, Table{}.ColumnSides((*model.Block).SourceRuns))
}
