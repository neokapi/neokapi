package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A sent block names its stored row by the row's id, as a block an editor
// pulled does, or by its key, as one read from a file does. A key names a row
// of its own item alone, and a block of no item is not merged.
func TestSentRows(t *testing.T) {
	row := func(id, key string) *venue.StoredBlock {
		return &venue.StoredBlock{Block: &model.Block{ID: id}, SourceID: key}
	}
	rows := map[string][]*venue.StoredBlock{
		"guide.md": {row("row1", "intro"), row("row2", "steps"), row("row3", "end")},
		"other.md": {row("row4", "intro")},
		"":         {row("row5", "loose")},
	}
	staged := []stagedGroup{
		{ItemName: "guide.md", Blocks: []*model.Block{{ID: "tu1", Name: "intro"}, {ID: "row3"}, {ID: "tu9", Name: "new"}}},
		{Blocks: []*model.Block{{ID: "row5"}}},
	}
	assert.ElementsMatch(t, []string{"row1", "row3"}, sentRows(staged, rows))
}
