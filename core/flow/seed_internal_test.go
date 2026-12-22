package flow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// The process-only feed hands every block to SeedBlockState, under the file
// it was read from, before a tool sees it, as the write path's relay does.
func TestSeededFeedSeedsEachBlockUnderItsFile(t *testing.T) {
	var seen []string
	r := NewFileRunner(FileRunnerConfig{SeedBlockState: func(path string, b *model.Block) {
		seen = append(seen, path+":"+b.Name)
		b.Translatable = false
	}})
	a := &model.Block{Name: "a", Translatable: true}
	parts := []*model.Part{{Type: model.PartBlock, Resource: a}, {Type: model.PartBlock, Resource: &model.Block{Name: "b"}}}

	out := make(chan *model.Part, 1)
	errc := make(chan error, 1)
	go func() { errc <- r.seededFeed("ui/en.json", sliceFeed(parts))(context.Background(), out) }()
	var got int
	for range out {
		got++
	}
	require.NoError(t, <-errc)
	assert.Equal(t, 2, got)
	assert.Equal(t, []string{"ui/en.json:a", "ui/en.json:b"}, seen)
	assert.False(t, a.Translatable)
}

// Without a hook the feed is the one given.
func TestSeededFeedWithoutAHookIsTheFeed(t *testing.T) {
	r := NewFileRunner(FileRunnerConfig{})
	out := make(chan *model.Part, 2)
	require.NoError(t, r.seededFeed("x", sliceFeed([]*model.Part{{Type: model.PartBlock, Resource: &model.Block{}}}))(context.Background(), out))
	assert.Len(t, out, 1)
}
