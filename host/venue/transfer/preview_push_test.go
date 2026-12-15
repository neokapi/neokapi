package transfer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A preview push lands in its pull request's overlay, so one that names no
// pull request, or a --stream other than the overlay, is refused before the
// connector is touched.
func TestPushPreview_RefusesWithoutItsPullRequest(t *testing.T) {
	_, err := pushPreview(t.Context(), nil, PushOptions{Preview: true})
	require.ErrorIs(t, err, ErrPreviewNeedsPullRequest)

	_, err = pushPreview(t.Context(), nil, PushOptions{Preview: true, PullRequest: 4, Stream: "feature-x"})
	assert.ErrorContains(t, err, "pr/4")
}
