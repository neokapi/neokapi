package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wrapping is a content store that wraps another, as the event-emitting store
// the server runs does.
type wrapping struct {
	ContentStore
	inner ContentStore
}

func (w wrapping) Unwrap() ContentStore { return w.inner }

// heldContent is a content store that holds a governance document.
type heldContent struct {
	ContentStore
	heldGovernance
}

// The governance reader is found through the stores that wrap it.
func TestGovernanceProject_ReadsThroughAWrappingStore(t *testing.T) {
	held := holding(t, constrainedRecipe)
	wrapped := wrapping{inner: heldContent{heldGovernance: held}}
	p, err := GovernanceProject(t.Context(), wrapped, "p1", "main")
	require.NoError(t, err)
	require.NotNil(t, p, "the wrapped store's document is read")
	at, err := ItemConstraints(t.Context(), wrapped, "p1", "main", &Collection{Name: "ui"}, "ui/toolbar.json")
	require.NoError(t, err)
	assert.Equal(t, 12, at.MaxChars)
}
