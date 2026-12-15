// Package overlay names a pull request's overlay stream: the stream a preview
// push writes, "pr/<n>", over the project's main stream. It depends on nothing
// beyond the standard library, so the plugin host can use it without loading
// the recipe extensions the rest of host/venue registers.
package overlay

import (
	"os"
	"strconv"
	"strings"
)

// StreamPrefix begins the name of every pull request's overlay stream: pull
// request 142's overlay is "pr/142". Only a preview push writes a stream named
// so.
const StreamPrefix = "pr/"

// StreamName names the overlay stream of a pull request.
func StreamName(pullRequest int) string {
	return StreamPrefix + strconv.Itoa(pullRequest)
}

// PullRequestOf returns the pull request number an overlay stream name
// carries, or 0 when the name is not "pr/" followed by a number above zero.
// A branch named "pr/fix-typo" is an ordinary stream.
func PullRequestOf(name string) int {
	rest, ok := strings.CutPrefix(name, StreamPrefix)
	if !ok || rest == "" || strings.TrimLeft(rest, "0123456789") != "" {
		return 0
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 1 || StreamName(n) != name {
		return 0
	}
	return n
}

// IsStreamName reports whether a stream is named like a pull request's
// overlay, so that only a preview push may write it.
func IsStreamName(name string) bool {
	return PullRequestOf(name) > 0
}

// DetectPullRequest returns the number of the pull request a CI job runs for,
// or 0 outside one. GitHub Actions gives it in GITHUB_REF (refs/pull/<n>/merge)
// on a pull_request event, and GitLab CI in CI_MERGE_REQUEST_IID.
func DetectPullRequest() int {
	if os.Getenv("GITHUB_ACTIONS") != "" {
		rest, ok := strings.CutPrefix(os.Getenv("GITHUB_REF"), "refs/pull/")
		if !ok {
			return 0
		}
		num, _, _ := strings.Cut(rest, "/")
		return positiveInt(num)
	}
	if os.Getenv("GITLAB_CI") != "" {
		return positiveInt(os.Getenv("CI_MERGE_REQUEST_IID"))
	}
	return 0
}

// positiveInt parses s as a number above zero, or returns 0.
func positiveInt(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0
	}
	return n
}
