package transfer

import (
	"testing"

	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A preview push writes the overlay stream it names, with an origin its kind
// takes. One that names no stream, names main, or carries no valid origin is
// refused before the connector is touched; an origin a client left out is
// never read as a named preview.
func TestPushPreview_RefusesWithoutAnOverlay(t *testing.T) {
	_, err := pushPreview(t.Context(), nil, PushOptions{Preview: true, Origin: venue.OverlayOrigin{Kind: venue.OriginPreview}})
	require.ErrorIs(t, err, ErrPreviewNeedsStream)

	_, err = pushPreview(t.Context(), nil, PushOptions{Preview: true, Stream: "main", Origin: venue.OverlayOrigin{Kind: venue.OriginPreview}})
	require.ErrorIs(t, err, ErrPreviewNeedsStream)

	_, err = pushPreview(t.Context(), nil, PushOptions{Preview: true, Stream: "pr/4"})
	require.ErrorContains(t, err, "predates overlay origins")

	_, err = pushPreview(t.Context(), nil, PushOptions{Preview: true, Stream: "pr/4", Origin: venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "#4"}})
	assert.ErrorContains(t, err, "owner/repo#<number>")
}
