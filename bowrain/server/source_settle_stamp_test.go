package server

import (
	"testing"

	"github.com/stretchr/testify/assert"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// Settlement stamps a block under the key the push worker keeps off the blocks
// it stores (store.VenueOwnedProperty). The two must name one key, or a push
// carries the stamp into the hash the client compares.
func TestSettledRevisionStampIsVenueOwned(t *testing.T) {
	assert.Equal(t, platstore.PropSettledRevision, propSettledRevision)
	assert.True(t, platstore.VenueOwnedProperty(propSettledRevision))
	assert.True(t, platstore.VenueOwnedProperty(platstore.PropSourceStatus))
	assert.False(t, platstore.VenueOwnedProperty("level"))
}
