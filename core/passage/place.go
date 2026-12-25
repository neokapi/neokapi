package passage

import (
	"strconv"

	"github.com/neokapi/neokapi/core/model"
)

// Place says where in its document a text stands, in words for a reader. The
// name a reader gives a block, such as xl/sharedStrings.xml/si[0], is a program's
// address: only a format that names its texts by key shows it (Key).
type Place struct {
	// Title is the component, the heading of the section, or the sheet. A
	// heading has none: it is its own title.
	Title string `json:"title,omitempty"`
	// Cell is the name of its cell in a worksheet (Cell.Name).
	Cell string `json:"cell,omitempty"`
	// Key is its key path, in a format that names its texts by key.
	Key string `json:"key,omitempty"`
}

// PlaceOf is where b stands. heading is the text of the nearest heading above
// it, and keyed says that its format names its texts by key (Reader.Keyed).
func PlaceOf(b *model.Block, heading []model.Run, keyed bool) Place {
	p := Place{Key: keyName(b, keyed)}
	if comp := b.Properties[componentProperty]; comp != "" {
		p.Title = comp
	} else if role, _ := RoleIn(b, keyed); role != RoleHeading && !Outside(b) {
		p.Title = model.RunsDisplayText(heading)
	}
	if c := cellOf(b); c != nil {
		p.Cell = c.Name
	}
	return p
}

// keyName is the name of b where it is one a reader knows: a key of the file.
func keyName(b *model.Block, keyed bool) string {
	if !keyed {
		return ""
	}
	return b.Name
}

// sheetCell is the name a worksheet gives the cell in a row and a column that
// count from 1: B4 is in the second column of the fourth row.
func sheetCell(row, column int) string {
	letters := ""
	for ; column > 0; column = (column - 1) / 26 {
		letters = string(rune('A'+(column-1)%26)) + letters
	}
	return letters + strconv.Itoa(row)
}
