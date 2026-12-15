//go:build !js

package pluginhost

import (
	"testing"

	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A preview push writes an overlay the dispatcher names before it sends the
// push: from --stream, from --pr for a GitHub pull request, or from the CI
// job. The overlay's name goes as the stream, so the daemon resolves it rather
// than the checkout's branch, and its origin goes beside it.
func TestPreviewStream(t *testing.T) {
	t.Setenv("GITLAB_CI", "")
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("GITHUB_REF", "refs/pull/31/merge")
	t.Setenv("GITHUB_REPOSITORY", "neokapi/neokapi")
	root := t.TempDir()

	t.Run("from --pr", func(t *testing.T) {
		call := SourceConnectorCall{Op: "push", Preview: true, PullRequest: "142", ProjectRoot: root}
		require.NoError(t, previewStream(t.Context(), &call))
		assert.Equal(t, "pr/142", call.Stream)
		assert.Equal(t, venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "neokapi/neokapi#142"}, call.Origin)
	})
	t.Run("from the CI job", func(t *testing.T) {
		call := SourceConnectorCall{Op: "push", Preview: true, ProjectRoot: root}
		require.NoError(t, previewStream(t.Context(), &call))
		assert.Equal(t, "pr/31", call.Stream)
		assert.Equal(t, "neokapi/neokapi#31", call.Origin.Ref)
	})
	t.Run("a named overlay", func(t *testing.T) {
		call := SourceConnectorCall{Op: "push", Preview: true, Stream: "try-terms", ProjectRoot: root}
		require.NoError(t, previewStream(t.Context(), &call))
		assert.Equal(t, "try-terms", call.Stream)
		assert.Equal(t, venue.OverlayOrigin{Kind: venue.OriginPreview}, call.Origin)
	})
	t.Run("--pr with another --stream", func(t *testing.T) {
		call := SourceConnectorCall{Op: "push", Preview: true, PullRequest: "31", Stream: "feature-x", ProjectRoot: root}
		assert.ErrorContains(t, previewStream(t.Context(), &call), "pass one of them")
	})
	t.Run("outside a pull request, with no name", func(t *testing.T) {
		t.Setenv("GITHUB_REF", "refs/heads/main")
		call := SourceConnectorCall{Op: "push", Preview: true, ProjectRoot: root}
		assert.ErrorContains(t, previewStream(t.Context(), &call), "pass --stream <name>")
	})
}
