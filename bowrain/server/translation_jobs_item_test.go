package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/jobs"
)

// An empty item name, as a stray comma in an automation's item list gives, makes
// no job: the worker would refuse one that names no item.
func TestCreateTranslationJobs_SkipsAnEmptyItemName(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.project("empty-item-name")
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	s := h.server(jobs.NewChannelQueue(16), nil)

	ids, err := s.createTranslationJobs(ctx, proj, "main", []string{"", "a.json"}, []string{"fr"}, "push-1", "_anon", "")
	require.NoError(t, err)
	require.Len(t, ids, 1)
	job, err := h.jobs.GetJob(ctx, ids[0])
	require.NoError(t, err)
	assert.Equal(t, "a.json", job.ItemName)
}
