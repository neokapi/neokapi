package overlay

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A pull request's overlay is "pr/" and the number. Only such a name is an
// overlay's: a branch named "pr/fix-typo" stays an ordinary stream.
func TestStreamNames(t *testing.T) {
	assert.Equal(t, "pr/142", StreamName(142))
	for name, want := range map[string]int{
		"pr/142":      142,
		"pr/1":        1,
		"pr/0":        0,
		"pr/007":      0,
		"pr/":         0,
		"pr/fix-typo": 0,
		"pr/12/x":     0,
		"pr/-3":       0,
		"main":        0,
		"feature/pr":  0,
	} {
		assert.Equal(t, want, PullRequestOf(name), name)
		assert.Equal(t, want > 0, IsStreamName(name), name)
	}
}

// A preview push names its overlay after the pull request its CI job runs
// for. GitHub Actions gives the number in GITHUB_REF on a pull_request event,
// and GitLab CI in CI_MERGE_REQUEST_IID. A job for a branch push is for no
// pull request.
func TestDetectPullRequest(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want int
	}{
		{name: "outside CI", want: 0},
		{name: "a GitHub pull request", env: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REF": "refs/pull/142/merge"}, want: 142},
		{name: "a GitHub pull request's head", env: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REF": "refs/pull/7/head"}, want: 7},
		{name: "a GitHub branch push", env: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REF": "refs/heads/main"}, want: 0},
		{name: "a GitHub ref with no number", env: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REF": "refs/pull/x/merge"}, want: 0},
		{name: "a GitLab merge request", env: map[string]string{"GITLAB_CI": "true", "CI_MERGE_REQUEST_IID": "31"}, want: 31},
		{name: "a GitLab branch pipeline", env: map[string]string{"GITLAB_CI": "true"}, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, key := range []string{"GITHUB_ACTIONS", "GITHUB_REF", "GITLAB_CI", "CI_MERGE_REQUEST_IID"} {
				t.Setenv(key, tc.env[key])
			}
			assert.Equal(t, tc.want, DetectPullRequest())
		})
	}
}
