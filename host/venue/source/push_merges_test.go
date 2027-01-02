package source

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// The server keeps an original that somebody corrected there, and the push
// returns which blocks those are. A dry run and a server without this answer
// have none.
func TestPush_ReturnsTheOriginalsTheServerKept(t *testing.T) {
	v := newTakingVenue(t)
	v.merges = &venue.PushMerges{
		Kept: 1, KeptUnits: []venue.MergedUnit{{Item: "locales/en.json", Unit: "greeting"}},
		Conflicts: 1, ConflictUnits: []venue.ConflictUnit{
			{Item: "locales/en.json", Unit: "farewell", ID: "c1", Field: "source"}},
	}
	c := catalogs(t, v, map[string]string{"locales/en.json": threeTexts})

	got, err := c.Push(t.Context(), venueconn.PushOptions{DryRun: true})
	require.NoError(t, err)
	assert.Nil(t, got.Merges)

	got, err = c.Push(t.Context(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Equal(t, venueconn.IngestApplied, got.Ingest)
	assert.Equal(t, v.merges, got.Merges)

	v.merges = nil
	got, err = c.Push(t.Context(), venueconn.PushOptions{Force: true})
	require.NoError(t, err)
	assert.Nil(t, got.Merges)
}
