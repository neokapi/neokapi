// Package overlay names the overlay stream a preview push writes, and the
// origin it records. An overlay is a named stream over main that holds a
// proposed change (core/venue.OverlayOrigin). A person can name one directly
// (--stream), and a forge's binding names one after its own request: a
// GitHub pull request's overlay is "pr/<n>", a GitLab merge request's is
// "mr/<iid>". The package depends on nothing beyond the framework, so the
// plugin host can use it without loading the recipe extensions the rest of
// host/venue registers.
package overlay

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/venue"
)

// Target is the overlay a preview push writes: its stream and its origin.
type Target struct {
	Stream string
	Origin venue.OverlayOrigin
}

// PullRequestStream is the GitHub binding's name for a pull request's
// overlay: "pr/<n>".
func PullRequestStream(number int) string { return "pr/" + strconv.Itoa(number) }

// MergeRequestStream is the GitLab binding's name for a merge request's
// overlay: "mr/<iid>".
func MergeRequestStream(iid int) string { return "mr/" + strconv.Itoa(iid) }

// GitHubPullRequest is the overlay of a GitHub pull request.
func GitHubPullRequest(repo string, number int) Target {
	return Target{
		Stream: PullRequestStream(number),
		Origin: venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: repo + "#" + strconv.Itoa(number)},
	}
}

// GitLabMergeRequest is the overlay of a GitLab merge request.
func GitLabMergeRequest(project string, iid int) Target {
	return Target{
		Stream: MergeRequestStream(iid),
		Origin: venue.OverlayOrigin{Kind: venue.OriginGitLabMergeRequest, Ref: project + "!" + strconv.Itoa(iid)},
	}
}

// Named is an overlay a person names, with no forge behind it.
func Named(stream string) Target {
	return Target{Stream: stream, Origin: venue.OverlayOrigin{Kind: venue.OriginPreview}}
}

// ErrNoOverlay refuses a preview push that names no overlay.
var ErrNoOverlay = errors.New("kapi push --preview writes an overlay stream, and none was named: pass --stream <name>, pass --pr for a GitHub pull request, or run it in a pull or merge request's CI job")

// Resolve names the overlay of a preview push from the flags a person passed:
// --pr for a GitHub pull request, --stream for an overlay of their own
// naming, and otherwise the pull or merge request of the CI job. pr is a
// number, or "owner/repo#<n>"; a bare number takes the repository from the
// CI job or the checkout's origin remote, read in dir.
func Resolve(ctx context.Context, dir, stream, pr string) (Target, error) {
	var t Target
	switch {
	case pr != "":
		repo, number, err := parsePullRequest(ctx, dir, pr)
		if err != nil {
			return Target{}, err
		}
		t = GitHubPullRequest(repo, number)
		if stream != "" && stream != t.Stream {
			return Target{}, fmt.Errorf("--pr writes the pull request's overlay, %s, and --stream names %s: pass one of them", t.Stream, stream)
		}
	case stream != "":
		t = Named(stream)
	default:
		var ok bool
		if t, ok = DetectCI(); !ok {
			return Target{}, ErrNoOverlay
		}
	}
	if t.Stream == "main" {
		return Target{}, errors.New("an overlay lies over main, and is never main itself: name another --stream")
	}
	if err := t.Origin.Validate(); err != nil {
		return Target{}, err
	}
	return t, nil
}

// DetectCI returns the overlay of the pull or merge request a CI job runs
// for. GitHub Actions gives a pull request in GITHUB_REF
// (refs/pull/<n>/merge) and its repository in GITHUB_REPOSITORY; GitLab CI
// gives a merge request in CI_MERGE_REQUEST_IID and its project in
// CI_PROJECT_PATH. A job for a branch push is for none.
func DetectCI() (Target, bool) {
	if os.Getenv("GITHUB_ACTIONS") != "" {
		rest, ok := strings.CutPrefix(os.Getenv("GITHUB_REF"), "refs/pull/")
		if !ok {
			return Target{}, false
		}
		num, _, _ := strings.Cut(rest, "/")
		n, repo := positiveInt(num), os.Getenv("GITHUB_REPOSITORY")
		if n == 0 || repo == "" {
			return Target{}, false
		}
		return GitHubPullRequest(repo, n), true
	}
	if os.Getenv("GITLAB_CI") != "" {
		n, project := positiveInt(os.Getenv("CI_MERGE_REQUEST_IID")), os.Getenv("CI_PROJECT_PATH")
		if n == 0 || project == "" {
			return Target{}, false
		}
		return GitLabMergeRequest(project, n), true
	}
	return Target{}, false
}

// pullRequestFlag is --pr's value: a number, or "owner/repo#<n>".
var pullRequestFlag = regexp.MustCompile(`^(?:([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)#)?([1-9][0-9]{0,9})$`)

// parsePullRequest reads --pr, taking a bare number's repository from the CI
// job or the checkout's origin remote.
func parsePullRequest(ctx context.Context, dir, pr string) (string, int, error) {
	m := pullRequestFlag.FindStringSubmatch(pr)
	if m == nil {
		return "", 0, fmt.Errorf("--pr is a pull request number or owner/repo#<number>, and %q is neither", pr)
	}
	n, _ := strconv.Atoi(m[2])
	repo := m[1]
	if repo == "" {
		repo = os.Getenv("GITHUB_REPOSITORY")
	}
	if repo == "" {
		repo = originRepo(ctx, dir)
	}
	if repo == "" {
		return "", 0, fmt.Errorf("the repository of pull request %d is not known here: pass --pr owner/repo#%d", n, n)
	}
	return repo, n, nil
}

// gitHubRemote matches the GitHub remotes git writes: HTTPS and SSH.
var gitHubRemote = regexp.MustCompile(`^(?:https://(?:[^@/]+@)?github\.com/|git@github\.com:|ssh://git@github\.com/)([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+?)(?:\.git)?/?$`)

// originRepo returns the "owner/repo" of the checkout's origin remote when it
// is on GitHub, or "" otherwise. With a nil ctx, which a cobra command run
// without Execute hands its helpers, it asks git nothing and answers "".
func originRepo(ctx context.Context, dir string) string {
	if ctx == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "remote", "get-url", "origin")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return GitHubRepoOf(strings.TrimSpace(string(out)))
}

// GitHubRepoOf returns the "owner/repo" a GitHub remote URL names, or "".
func GitHubRepoOf(remote string) string {
	m := gitHubRemote.FindStringSubmatch(remote)
	if m == nil {
		return ""
	}
	return m[1]
}

// positiveInt parses s as a number above zero, or returns 0.
func positiveInt(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0
	}
	return n
}

// ContentHead returns the commit a preview's content is built from: the
// checkout's HEAD, or, in a GitHub Actions run on a pull request's merge ref
// (refs/pull/<n>/merge), whose checkout is the merge of the pull request
// into its base, the merge's second parent, which is the pull request's
// head. It returns "" when git cannot name one; the venue then drafts
// nothing in a fork's pull request overlay.
func ContentHead(ctx context.Context, dir string) string {
	if ctx == nil {
		return ""
	}
	rev := "HEAD"
	if ref := os.Getenv("GITHUB_REF"); strings.HasPrefix(ref, "refs/pull/") && strings.HasSuffix(ref, "/merge") {
		rev = "HEAD^2"
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
