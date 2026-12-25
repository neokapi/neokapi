package projection

import (
	"maps"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// Side is where the texts of a table cell stand on the page, whatever direction
// they run in. Markdown, AsciiDoc and HTML state it for a column or a cell.
type Side string

// The sides. SideNone is a text that states none, and one that is justified,
// for which a column has no mark.
const (
	SideNone   Side = ""
	SideLeft   Side = "left"
	SideCenter Side = "center"
	SideRight  Side = "right"
)

// SideOf is where the texts of one cell stand, and SideNone where its blocks
// differ. runs gives the runs a serializer writes for a block.
func SideOf(cell []*model.Block, runs func(*model.Block) []model.Run) Side {
	side := SideNone
	for i, b := range cell {
		s := SideNone
		switch b.Appearance().Align {
		case model.AlignCenter:
			s = SideCenter
		case model.AlignEnd:
			if s = SideRight; StartSide(b, runs) == SideRight {
				s = SideLeft
			}
		case model.AlignStart, model.AlignJustify:
		}
		if i > 0 && s != side {
			return SideNone
		}
		side = s
	}
	return side
}

// StartSide is the side the text of a block starts at, where it stands when
// nothing states a side.
func StartSide(b *model.Block, runs func(*model.Block) []model.Run) Side {
	if model.RunsFromRight(model.RunsText(runs(b))) {
		return SideRight
	}
	return SideLeft
}

// ColumnSides is where the texts of a column stand, for each column whose cells
// all stand on the same side. A cell with no text does not count, nor one over
// several columns, nor a heading that has texts under it: a heading is often
// centred over texts that are not.
func (t Table) ColumnSides(runs func(*model.Block) []model.Run) map[int]Side {
	sides := map[int]Side{}
	for _, headings := range []bool{false, true} {
		found := map[int]Side{}
		for _, row := range t.Rows {
			for _, c := range row.Cells {
				if c.Header != headings || c.ColSpan > 1 {
					continue
				}
				if _, settled := sides[c.Column]; settled {
					continue
				}
				blocks := c.Blocks()
				if !hasText(blocks, runs) {
					continue
				}
				side := SideOf(blocks, runs)
				if before, ok := found[c.Column]; ok && before != side {
					side = SideNone
				}
				found[c.Column] = side
			}
		}
		maps.Copy(sides, found)
	}
	maps.DeleteFunc(sides, func(_ int, s Side) bool { return s == SideNone })
	return sides
}

func hasText(blocks []*model.Block, runs func(*model.Block) []model.Run) bool {
	for _, b := range blocks {
		if strings.TrimSpace(model.RunsText(runs(b))) != "" {
			return true
		}
	}
	return false
}
