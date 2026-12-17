package venue

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Each origin kind takes the reference its forge's events carry, whole, so
// a forge finds its overlay by that reference and never misses it. An origin
// a client did not send is refused rather than read as a named preview.
func TestOverlayOrigin_Validate(t *testing.T) {
	for _, tc := range []struct {
		origin OverlayOrigin
		ok     bool
	}{
		{OverlayOrigin{Kind: OriginPreview}, true},
		{OverlayOrigin{Kind: OriginPreview, Ref: "x"}, false},
		{OverlayOrigin{Kind: OriginGitHubPullRequest, Ref: "neokapi/neokapi#142"}, true},
		{OverlayOrigin{Kind: OriginGitHubPullRequest, Ref: "#142"}, false},
		{OverlayOrigin{Kind: OriginGitHubPullRequest, Ref: "neokapi#142"}, false},
		{OverlayOrigin{Kind: OriginGitHubPullRequest, Ref: "neokapi/neokapi#0"}, false},
		{OverlayOrigin{Kind: OriginGitHubPullRequest, Ref: "neokapi/neokapi#14x"}, false},
		{OverlayOrigin{Kind: OriginGitHubPullRequest, Ref: "a/b/c#1"}, false},
		{OverlayOrigin{Kind: OriginGitHubPullRequest, Ref: "neokapi/neokapi!142"}, false},
		{OverlayOrigin{Kind: OriginGitLabMergeRequest, Ref: "group/sub/project!31"}, true},
		{OverlayOrigin{Kind: OriginGitLabMergeRequest, Ref: "project!31"}, false},
		{OverlayOrigin{Kind: OriginGitLabMergeRequest, Ref: "group/project#31"}, false},
		{OverlayOrigin{}, false},
		{OverlayOrigin{Kind: "bitbucket", Ref: "a/b#1"}, false},
	} {
		err := tc.origin.Validate()
		if tc.ok {
			assert.NoError(t, err, tc.origin.String())
		} else {
			assert.Error(t, err, tc.origin.String())
		}
	}
}

func TestOverlayOrigin_GitHubPullRequest(t *testing.T) {
	repo, n, ok := OverlayOrigin{Kind: OriginGitHubPullRequest, Ref: "neokapi/demo#142"}.GitHubPullRequest()
	assert.True(t, ok)
	assert.Equal(t, "neokapi/demo", repo)
	assert.Equal(t, 142, n)

	for _, o := range []OverlayOrigin{
		{Kind: OriginGitHubPullRequest, Ref: "#142"},
		{Kind: OriginGitLabMergeRequest, Ref: "group/project!3"},
		{Kind: OriginPreview},
	} {
		_, _, ok := o.GitHubPullRequest()
		assert.False(t, ok, o.String())
	}
}
