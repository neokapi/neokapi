package venue

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// An overlay stream holds a proposed change to a base stream: only what the
// change makes different, read over the base. A preview push writes it, and
// nothing drafts it with AI until drafting is opted in. Its lifecycle (close,
// idle expiry, drafting opt-in, carry-over on merge) belongs to the overlay.
// A forge binds its own events to that lifecycle: a GitHub pull request is
// one origin of an overlay, and its closing closes the overlay.

// OverlayOrigin says where an overlay came from: a kind of origin and the
// reference that names it there, such as a GitHub pull request and
// "owner/repo#142". A named preview with no forge has the kind
// OriginPreview and no reference.
type OverlayOrigin struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref,omitempty"`
}

// The kinds of overlay origin a venue accepts.
const (
	// OriginPreview is an overlay a person named, with no forge behind it.
	OriginPreview = "preview"
	// OriginGitHubPullRequest is a GitHub pull request, referenced as
	// "owner/repo#<number>".
	OriginGitHubPullRequest = "github_pull_request"
	// OriginGitLabMergeRequest is a GitLab merge request, referenced as
	// "group/project!<iid>".
	OriginGitLabMergeRequest = "gitlab_merge_request"
)

// The reference each forge origin takes: the repository and the number,
// both present, so a forge's lookup of its own overlay finds it by exactly
// the reference its events carry.
var (
	gitHubPullRequestRef  = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#[1-9][0-9]{0,9}$`)
	gitLabMergeRequestRef = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)+![1-9][0-9]{0,9}$`)
)

// Validate refuses an origin of a kind the venue does not know, or a
// reference its kind does not take: a named preview takes none, a GitHub pull
// request takes "owner/repo#<number>", and a GitLab merge request takes
// "group/project!<iid>".
func (o OverlayOrigin) Validate() error {
	switch o.Kind {
	case OriginPreview:
		if o.Ref != "" {
			return fmt.Errorf("a named preview's origin takes no reference, and this one names %q", o.Ref)
		}
	case OriginGitHubPullRequest:
		if !gitHubPullRequestRef.MatchString(o.Ref) {
			return fmt.Errorf("a GitHub pull request's origin is owner/repo#<number>, and this one is %q", o.Ref)
		}
	case OriginGitLabMergeRequest:
		if !gitLabMergeRequestRef.MatchString(o.Ref) {
			return fmt.Errorf("a GitLab merge request's origin is group/project!<iid>, and this one is %q", o.Ref)
		}
	case "":
		return errors.New("a preview push names its overlay's origin, and this one names none: the client predates overlay origins, so update kapi and kapi-bowrain")
	default:
		return fmt.Errorf("overlay origin %q is not one of %s, %s, %s", o.Kind, OriginPreview, OriginGitHubPullRequest, OriginGitLabMergeRequest)
	}
	return nil
}

// String names the origin for a person: "github_pull_request owner/repo#142".
func (o OverlayOrigin) String() string {
	if o.Ref == "" {
		return o.Kind
	}
	return o.Kind + " " + o.Ref
}

// GitHubPullRequest returns the repository ("owner/repo") and number of a
// GitHub pull request origin, and false for any other origin or a reference
// that does not validate.
func (o OverlayOrigin) GitHubPullRequest() (string, int, bool) {
	if o.Kind != OriginGitHubPullRequest || o.Validate() != nil {
		return "", 0, false
	}
	i := strings.LastIndexByte(o.Ref, '#')
	n, err := strconv.Atoi(o.Ref[i+1:])
	if err != nil {
		return "", 0, false
	}
	return o.Ref[:i], n, true
}
