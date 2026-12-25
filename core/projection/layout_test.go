package projection

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// drawnCell is one cell of a drawn row in testdata/table-layout.json: its text
// alone, or an object where it covers more than one row or column.
type drawnCell struct {
	Text    string `json:"text"`
	ColSpan int    `json:"colSpan"`
	RowSpan int    `json:"rowSpan"`
	// Background is the colour of an empty cell.
	Background string `json:"background"`
}

func (c *drawnCell) UnmarshalJSON(data []byte) error {
	type plain drawnCell
	*c = drawnCell{ColSpan: 1, RowSpan: 1}
	if data[0] == '"' {
		return json.Unmarshal(data, &c.Text)
	}
	return json.Unmarshal(data, (*plain)(c))
}

// The web view draws the same cases from the same file (passage-place.test.ts),
// so a document looks the same wherever it is opened.
func TestLayOut_SharedCases(t *testing.T) {
	data, err := os.ReadFile("testdata/table-layout.json")
	require.NoError(t, err)
	var fixture struct {
		Cases []struct {
			Name          string
			Columns, Rows int
			Cells         []struct {
				Row, Column, ColSpan, RowSpan int
				Text                          string
			}
			Blanks []struct {
				Row, Column, Columns int
				Background           string
			}
			Drawn [][]drawnCell
		}
	}
	require.NoError(t, json.Unmarshal(data, &fixture))
	require.NotEmpty(t, fixture.Cases)
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) {
			rows, texts := make([][]slot, c.Rows), make([][]string, c.Rows)
			for _, cell := range c.Cells {
				r := cell.Row - 1
				rows[r] = append(rows[r], slot{column: cell.Column, colSpan: cell.ColSpan, rowSpan: cell.RowSpan})
				texts[r] = append(texts[r], cell.Text)
			}
			var fills []model.BlankFill
			for _, b := range c.Blanks {
				// The value stays as it is: a case can hold one that is no colour.
				fills = append(fills, model.BlankFill{Row: b.Row, Column: b.Column, Columns: b.Columns, Background: model.Color{Value: b.Background}})
			}
			_, laid := layOut(c.Columns, rows, fills...)
			drawn := make([][]drawnCell, len(laid))
			for r, places := range laid {
				for _, p := range places {
					d := drawnCell{ColSpan: p.colSpan, RowSpan: p.rowSpan, Background: p.fill.Value}
					if len(p.slots) > 0 {
						d.Text = texts[r][p.slots[0]]
					}
					drawn[r] = append(drawn[r], d)
				}
			}
			assert.Equal(t, c.Drawn, drawn)
		})
	}
}

// Every row covers the whole width once: no hole, and no cell over another.
func covers(t *testing.T, width int, laid [][]place) {
	t.Helper()
	until := make([]int, width)
	for r, places := range laid {
		at := make([]bool, width)
		for i, end := range until {
			at[i] = end > r
		}
		for _, p := range places {
			for i := p.column; i < p.column+p.colSpan; i++ {
				require.False(t, at[i], "row %d, column %d is covered twice", r, i)
				at[i], until[i] = true, r+p.rowSpan
			}
		}
		require.NotContains(t, at, false, "row %d has a hole", r)
	}
}

func TestLayOut_WithoutRecordedPlaces(t *testing.T) {
	// The second row's cell stands beside the one that reaches in from above.
	width, laid := layOut(0, [][]slot{{{rowSpan: 2}, {}}, {{}}})
	assert.Equal(t, 2, width)
	assert.Equal(t, [][]place{
		{{slots: []int{0}, column: 0, colSpan: 1, rowSpan: 2}, {slots: []int{1}, column: 1, colSpan: 1, rowSpan: 1}},
		{{slots: []int{0}, column: 1, colSpan: 1, rowSpan: 1}},
	}, laid)
}

func TestLayOut_SeveralThingsInOneCell(t *testing.T) {
	_, laid := layOut(2, [][]slot{{{column: 1}, {column: 2}, {column: 2}}})
	assert.Equal(t, [][]place{{
		{slots: []int{0}, column: 0, colSpan: 1, rowSpan: 1},
		{slots: []int{1, 2}, column: 1, colSpan: 1, rowSpan: 1},
	}}, laid)
}

// A document can claim any number, and whoever opens it must not wait or run out
// of memory. The work is counted, because a time depends on the machine.
func TestLayOut_FollowsTheCellsAndNotTheClaims(t *testing.T) {
	const huge = 1 << 30
	// each makes n rows, and first one row of n cells before n empty ones.
	each := func(cell func(r int) []slot) func(n int) [][]slot {
		return func(n int) [][]slot {
			rows := make([][]slot, n)
			for r := range rows {
				rows[r] = cell(r)
			}
			return rows
		}
	}
	first := func(cell func(i int) slot) func(n int) [][]slot {
		return func(n int) [][]slot {
			rows := make([][]slot, n)
			for i := range n {
				rows[0] = append(rows[0], cell(i))
			}
			return rows
		}
	}
	everything := func(int) slot { return slot{colSpan: huge, rowSpan: huge} }
	for name, c := range map[string]struct {
		columns int
		rows    func(n int) [][]slot
	}{
		"a million columns":                                     {1 << 20, each(func(r int) []slot { return []slot{{column: r%2 + 1}} })},
		"a cell in column a billion":                            {3, each(func(int) []slot { return []slot{{column: huge}, {column: 1}} })},
		"negative numbers":                                      {-5, each(func(int) []slot { return []slot{{column: -1, colSpan: -1, rowSpan: -1}} })},
		"spans over everything":                                 {900, each(func(r int) []slot { return []slot{{column: r%900 + 1, colSpan: huge, rowSpan: huge}} })},
		"spans and no stated columns":                           {0, each(func(r int) []slot { return []slot{{column: r%900 + 1, colSpan: huge, rowSpan: huge}} })},
		"spans into every row":                                  {1000, each(func(r int) []slot { return []slot{{column: max(1000-r, 1), rowSpan: huge}} })},
		"empty rows on a wide grid":                             {1000, each(func(int) []slot { return nil })},
		"a wide row and many empty ones":                        {huge, first(func(i int) slot { return slot{column: i + 1} })},
		"a wide row that covers the empty ones":                 {0, first(func(i int) slot { return slot{column: i + 1, rowSpan: huge} })},
		"a long row with no places that claims everything":      {0, first(everything)},
		"a long row with no places in a narrow table":           {3, first(everything)},
		"rows with no places under cells that cover everything": {0, each(func(int) []slot { return []slot{everything(0), everything(0)} })},
		"cells with no places beside one that leaves no room": {0, each(func(r int) []slot {
			if r%5 == 0 {
				return []slot{{colSpan: MostColumns - 1, rowSpan: 5}}
			}
			return []slot{{}, {}, {}}
		})},
		"rows with no places under a long row that covers the table": {0, func(n int) [][]slot { return append(first(everything)(n/2), first(everything)(n/2)...) }},
	} {
		t.Run(name, func(t *testing.T) {
			for _, n := range []int{1000, 20_000} {
				rows := c.rows(n)
				var l layout
				width, laid := l.run(c.columns, rows, nil)
				cells, slots, holds := 0, 0, 0
				for _, row := range laid {
					cells += len(row)
					for _, p := range row {
						holds += len(p.slots)
						require.GreaterOrEqual(t, p.colSpan, 1)
						require.GreaterOrEqual(t, p.rowSpan, 1)
						require.LessOrEqual(t, p.column+p.colSpan, width)
					}
				}
				for _, row := range rows {
					slots += len(row)
				}
				assert.Equal(t, slots, holds, "every cell is drawn")
				assert.LessOrEqual(t, cells, 20*slots+1000+2*len(rows))
				assert.LessOrEqual(t, l.steps, 100*(slots+len(rows))+20_000, "%d rows", n)
				if width*len(laid) <= 1<<20 {
					covers(t, width, laid)
				}
			}
		})
	}
}

// What the cells of a table skip or cover side by side is bounded as well,
// because Markdown and DocLang write every one of those columns.
func TestLayOut_ColumnsSkippedAndCovered(t *testing.T) {
	const wide = 16_384
	for name, cell := range map[string]slot{
		"a cell at the end of every row":     {column: wide},
		"a cell over the whole of every row": {column: 1, colSpan: wide},
	} {
		t.Run(name, func(t *testing.T) {
			// The first row makes the table as wide as a document can.
			rows := make([][]slot, 20_000)
			for i := range wide {
				rows[0] = append(rows[0], slot{column: i + 1})
			}
			for r := range rows[1:] {
				rows[r+1] = []slot{cell}
			}
			_, laid := layOut(0, rows)
			columns := 0
			for r, row := range laid[1:] {
				require.NotEmpty(t, row, r)
				for i, p := range row {
					if len(p.slots) > 0 {
						columns += row[i].column + row[i].colSpan
					}
				}
			}
			assert.LessOrEqual(t, columns, 20*(wide+len(rows))+mostGaps+len(rows))
		})
	}
}
