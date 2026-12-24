package screens

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// A recorded place names a block by its key, so the Reader carries the key of
// each block whose id is only the reader's own.
func TestPlaceFindings_BlockKeys(t *testing.T) {
	block := func(id, key, name string) *model.Block {
		return &model.Block{ID: id, Key: key, Name: name}
	}
	placed := PlaceFindings([]*model.Block{
		block("tu1", "", "title"),
		block("tu2", "start/p#2", "intro"),
		block("tu3", "", ""),
		block("title2", "", "title2"),
	}, nil)
	require.Len(t, placed.Blocks, 4)
	assert.Equal(t, "title", placed.Blocks[0].Key, "the name the format reports")
	assert.Equal(t, "start/p#2", placed.Blocks[1].Key, "the recorded key comes first")
	assert.Empty(t, placed.Blocks[2].Key, "the id is the only name it has")
	assert.Empty(t, placed.Blocks[3].Key, "the id is the key")
}
