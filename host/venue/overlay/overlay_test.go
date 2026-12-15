package overlay

import (
	"testing"

	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func clearCI(t *testing.T) {
	t.Helper()
	for _, key := range []string{"GITHUB_ACTIONS", "GITHUB_REF", "GITHUB_REPOSITORY", "GITLAB_CI", "CI_MERGE_REQUEST_IID", "CI_PROJECT_PATH"} {
		t.Setenv(key, "")
	}
}

// A preview names its overlay by --stream, by --pr for a GitHub pull
// request, or from the CI job. The GitHub and GitLab bindings name the
// overlay after their request and record it as the origin; a named overlay
// records a named preview.
func TestResolve(t *testing.T) {
	dir := t.TempDir() // no git remote
	for _, tc := range []struct {
		name           string
		env            map[string]string
		stream, pr     string
		want           Target
		wantErrContain string
	}{
		{name: "a named overlay", stream: "try-glossary", want: Target{Stream: "try-glossary", Origin: venue.OverlayOrigin{Kind: venue.OriginPreview}}},
		{name: "a pull request with its repository", pr: "neokapi/neokapi#142", want: Target{Stream: "pr/142", Origin: venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "neokapi/neokapi#142"}}},
		{name: "a pull request number in a GitHub job", pr: "7", env: map[string]string{"GITHUB_REPOSITORY": "o/r"}, want: Target{Stream: "pr/7", Origin: venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "o/r#7"}}},
		{name: "a pull request whose repository is unknown", pr: "7", wantErrContain: "owner/repo#7"},
		{name: "a malformed --pr", pr: "o/r#x", wantErrContain: "--pr is a pull request number"},
		{name: "--pr and another --stream", pr: "o/r#7", stream: "x", wantErrContain: "pass one of them"},
		{name: "--pr and its own --stream", pr: "o/r#7", stream: "pr/7", want: Target{Stream: "pr/7", Origin: venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "o/r#7"}}},
		{name: "main", stream: "main", wantErrContain: "never main"},
		{name: "a GitHub pull request job", env: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REF": "refs/pull/142/merge", "GITHUB_REPOSITORY": "o/r"}, want: Target{Stream: "pr/142", Origin: venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "o/r#142"}}},
		{name: "a GitLab merge request job", env: map[string]string{"GITLAB_CI": "true", "CI_MERGE_REQUEST_IID": "31", "CI_PROJECT_PATH": "g/p"}, want: Target{Stream: "mr/31", Origin: venue.OverlayOrigin{Kind: venue.OriginGitLabMergeRequest, Ref: "g/p!31"}}},
		{name: "a GitHub branch job", env: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REF": "refs/heads/main", "GITHUB_REPOSITORY": "o/r"}, wantErrContain: "none was named"},
		{name: "outside CI", wantErrContain: "none was named"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearCI(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			got, err := Resolve(t.Context(), dir, tc.stream, tc.pr)
			if tc.wantErrContain != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErrContain)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGitHubRepoOf(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/neokapi/neokapi.git":       "neokapi/neokapi",
		"https://github.com/neokapi/neokapi":           "neokapi/neokapi",
		"https://token@github.com/neokapi/neokapi.git": "neokapi/neokapi",
		"git@github.com:neokapi/neokapi.git":           "neokapi/neokapi",
		"ssh://git@github.com/neokapi/neokapi.git":     "neokapi/neokapi",
		"https://gitlab.com/g/p.git":                   "",
		"":                                             "",
	} {
		assert.Equal(t, want, GitHubRepoOf(remote), remote)
	}
}

// A cobra command run without Execute has a nil context. Resolve answers
// rather than panicking, asking for the repository it could not look up.
func TestResolve_NilContext(t *testing.T) {
	clearCI(t)
	//nolint:staticcheck // a nil context is what such a command passes
	_, err := Resolve(nil, t.TempDir(), "", "7")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "owner/repo#7")
}
