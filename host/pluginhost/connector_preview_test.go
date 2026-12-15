//go:build !js

package pluginhost

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A preview push is for a pull request, from --pr or the CI job, and lands in
// its overlay, "pr/<n>": the dispatcher sends that name as the stream, so the
// daemon resolves the overlay rather than the checkout's branch.
func TestPreviewStream(t *testing.T) {
	t.Setenv("GITLAB_CI", "")
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("GITHUB_REF", "refs/pull/31/merge")

	t.Run("from --pr", func(t *testing.T) {
		call := SourceConnectorCall{Op: "push", Preview: true, PullRequest: 142}
		require.NoError(t, previewStream(&call))
		assert.Equal(t, "pr/142", call.Stream)
	})
	t.Run("from the CI job", func(t *testing.T) {
		call := SourceConnectorCall{Op: "push", Preview: true}
		require.NoError(t, previewStream(&call))
		assert.Equal(t, 31, call.PullRequest)
		assert.Equal(t, "pr/31", call.Stream)
	})
	t.Run("with --stream naming the overlay", func(t *testing.T) {
		call := SourceConnectorCall{Op: "push", Preview: true, PullRequest: 31, Stream: "pr/31"}
		require.NoError(t, previewStream(&call))
	})
	t.Run("with --stream naming another stream", func(t *testing.T) {
		call := SourceConnectorCall{Op: "push", Preview: true, PullRequest: 31, Stream: "feature-x"}
		assert.ErrorContains(t, previewStream(&call), "leave --stream out")
	})
	t.Run("outside a pull request", func(t *testing.T) {
		t.Setenv("GITHUB_REF", "refs/heads/main")
		call := SourceConnectorCall{Op: "push", Preview: true}
		assert.ErrorContains(t, previewStream(&call), "pass --pr")
	})
}
