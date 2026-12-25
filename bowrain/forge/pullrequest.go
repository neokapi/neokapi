package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// PullRequestEvent is the part of a GitHub pull_request delivery the impact
// report acts on.
type PullRequestEvent struct {
	Action         string // opened, synchronize, reopened, closed, …
	Number         int
	RepoPath       string // the base repository, owner/name
	Private        bool   // only people with access read the base repository
	BaseRef        string // the branch the pull request merges into
	BaseSHA        string
	HeadSHA        string
	HeadRepoPath   string // the head repository; differs from RepoPath for a fork
	InstallationID int64
	HTMLURL        string
	// Label is the label a labeled or unlabeled event names, and Sender the
	// login of the person whose action sent the event. SenderID is that
	// person's GitHub account id, which, unlike the login, never changes.
	Label    string
	Sender   string
	SenderID int64
	// Merged reports, on a closed event, that the pull request was merged
	// rather than closed unmerged.
	Merged bool
}

// Fork reports whether the pull request comes from another repository. A
// deleted fork leaves no head repository, which counts as a fork too.
func (e PullRequestEvent) Fork() bool {
	return e.HeadRepoPath == "" || !strings.EqualFold(e.HeadRepoPath, e.RepoPath)
}

// ParsePullRequestEvent decodes a GitHub pull_request payload. A payload with
// no pull request number, repository or head commit returns ok=false.
func ParsePullRequestEvent(body []byte) (PullRequestEvent, bool) {
	var p struct {
		Action      string `json:"action"`
		Number      int    `json:"number"`
		PullRequest struct {
			HTMLURL string `json:"html_url"`
			Merged  bool   `json:"merged"`
			Head    struct {
				SHA  string `json:"sha"`
				Repo *struct {
					FullName string `json:"full_name"`
				} `json:"repo"`
			} `json:"head"`
			Base struct {
				Ref string `json:"ref"`
				SHA string `json:"sha"`
			} `json:"base"`
		} `json:"pull_request"`
		Repository struct {
			FullName string `json:"full_name"`
			Private  bool   `json:"private"`
		} `json:"repository"`
		Installation struct {
			ID int64 `json:"id"`
		} `json:"installation"`
		Label *struct {
			Name string `json:"name"`
		} `json:"label"`
		Sender *struct {
			Login string `json:"login"`
			ID    int64  `json:"id"`
		} `json:"sender"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return PullRequestEvent{}, false
	}
	if p.Number == 0 || p.Repository.FullName == "" || p.PullRequest.Head.SHA == "" {
		return PullRequestEvent{}, false
	}
	ev := PullRequestEvent{
		Action:         p.Action,
		Number:         p.Number,
		RepoPath:       p.Repository.FullName,
		Private:        p.Repository.Private,
		BaseRef:        p.PullRequest.Base.Ref,
		BaseSHA:        p.PullRequest.Base.SHA,
		HeadSHA:        p.PullRequest.Head.SHA,
		InstallationID: p.Installation.ID,
		HTMLURL:        p.PullRequest.HTMLURL,
		Merged:         p.PullRequest.Merged,
	}
	if p.PullRequest.Head.Repo != nil {
		ev.HeadRepoPath = p.PullRequest.Head.Repo.FullName
	}
	if p.Label != nil {
		ev.Label = p.Label.Name
	}
	if p.Sender != nil {
		ev.Sender, ev.SenderID = p.Sender.Login, p.Sender.ID
	}
	return ev, true
}

// IsForbidden reports whether err is a GitHub 403, which is how an
// installation without a permission (for example Checks: write) is refused.
func IsForbidden(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Code == http.StatusForbidden
}

// IsNotFound reports whether err is a GitHub 404.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Code == http.StatusNotFound
}

// maxFileBytes bounds one file read through the contents API.
const maxFileBytes = 5 << 20

// installationCall makes one REST call as an installation and returns the
// response body. body, when non-nil, is sent as JSON.
func (a *GitHubApp) installationCall(ctx context.Context, installationID int64, method, path, accept string, body any, limit int64) ([]byte, error) {
	token, err := a.InstallationToken(ctx, installationID)
	if err != nil {
		return nil, err
	}
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.api()+path, rdr)
	if err != nil {
		return nil, err
	}
	if accept == "" {
		accept = "application/vnd.github+json"
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &APIError{Method: method, URL: path, Status: resp.Status, Code: resp.StatusCode, Message: strings.TrimSpace(string(msg))}
	}
	if limit <= 0 {
		limit = 4 << 20
	}
	out, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(out)) > limit {
		return nil, fmt.Errorf("github %s %s: response exceeds %d bytes", method, path, limit)
	}
	return out, nil
}

// PullRequestFile is one file a pull request changes.
type PullRequestFile struct {
	Filename         string `json:"filename"`
	Status           string `json:"status"` // added, removed, modified, renamed, copied, changed, unchanged
	PreviousFilename string `json:"previous_filename,omitempty"`
}

// PullRequestFiles lists the files a pull request changes, up to maxFiles.
// The second result reports whether the list was cut short.
func (a *GitHubApp) PullRequestFiles(ctx context.Context, installationID int64, repoPath string, number, maxFiles int) ([]PullRequestFile, bool, error) {
	var files []PullRequestFile
	for page := 1; ; page++ {
		raw, err := a.installationCall(ctx, installationID, http.MethodGet,
			fmt.Sprintf("/repos/%s/pulls/%d/files?per_page=100&page=%d", repoPath, number, page), "", nil, 0)
		if err != nil {
			return nil, false, err
		}
		var batch []PullRequestFile
		if err := json.Unmarshal(raw, &batch); err != nil {
			return nil, false, err
		}
		for _, f := range batch {
			if maxFiles > 0 && len(files) >= maxFiles {
				return files, true, nil
			}
			files = append(files, f)
		}
		if len(batch) < 100 {
			return files, false, nil
		}
	}
}

// FileAt reads one file of a repository at a commit through the contents API.
// A commit of a fork's pull request is readable through the base repository,
// so the read needs no access to the fork.
func (a *GitHubApp) FileAt(ctx context.Context, installationID int64, repoPath, filePath, ref string) ([]byte, error) {
	escaped := make([]string, 0, 8)
	for seg := range strings.SplitSeq(filePath, "/") {
		escaped = append(escaped, url.PathEscape(seg))
	}
	return a.installationCall(ctx, installationID, http.MethodGet,
		fmt.Sprintf("/repos/%s/contents/%s?ref=%s", repoPath, strings.Join(escaped, "/"), url.QueryEscape(ref)),
		"application/vnd.github.raw+json", nil, maxFileBytes)
}

// CheckRunOutput is the title and markdown summary a check run shows.
type CheckRunOutput struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

// CheckRun is the create or update body of a check run.
type CheckRun struct {
	Name        string          `json:"name,omitempty"`
	HeadSHA     string          `json:"head_sha,omitempty"`
	Status      string          `json:"status,omitempty"`     // queued, in_progress, completed
	Conclusion  string          `json:"conclusion,omitempty"` // success, neutral, failure, …
	DetailsURL  string          `json:"details_url,omitempty"`
	ExternalID  string          `json:"external_id,omitempty"`
	CompletedAt string          `json:"completed_at,omitempty"`
	Output      *CheckRunOutput `json:"output,omitempty"`
}

// CreateCheckRun creates a check run and returns its id. It needs the App's
// Checks: write permission; without it GitHub answers 403 (IsForbidden).
func (a *GitHubApp) CreateCheckRun(ctx context.Context, installationID int64, repoPath string, run CheckRun) (int64, error) {
	raw, err := a.installationCall(ctx, installationID, http.MethodPost,
		fmt.Sprintf("/repos/%s/check-runs", repoPath), "", run, 0)
	if err != nil {
		return 0, err
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return 0, err
	}
	return out.ID, nil
}

// UpdateCheckRun updates a check run, typically to complete it.
func (a *GitHubApp) UpdateCheckRun(ctx context.Context, installationID int64, repoPath string, id int64, run CheckRun) error {
	_, err := a.installationCall(ctx, installationID, http.MethodPatch,
		fmt.Sprintf("/repos/%s/check-runs/%d", repoPath, id), "", run, 0)
	return err
}

// IssueComment is one comment on a pull request's conversation.
type IssueComment struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
	// PerformedViaApp names the GitHub App that wrote the comment, or is nil
	// for a comment a person wrote.
	PerformedViaApp *struct {
		ID int64 `json:"id"`
	} `json:"performed_via_github_app"`
}

// WrittenBy reports whether this App wrote the comment. A comment anyone
// else wrote is never edited, whatever its body carries.
func (a *GitHubApp) WrittenBy(c IssueComment) bool {
	return c.PerformedViaApp != nil && strconv.FormatInt(c.PerformedViaApp.ID, 10) == a.appID
}

// GetIssueComment reads one comment by id.
func (a *GitHubApp) GetIssueComment(ctx context.Context, installationID int64, repoPath string, id int64) (IssueComment, error) {
	raw, err := a.installationCall(ctx, installationID, http.MethodGet,
		fmt.Sprintf("/repos/%s/issues/comments/%d", repoPath, id), "", nil, 0)
	if err != nil {
		return IssueComment{}, err
	}
	var c IssueComment
	if err := json.Unmarshal(raw, &c); err != nil {
		return IssueComment{}, err
	}
	return c, nil
}

// FindIssueComment returns the first comment on a pull request that this App
// wrote and whose body contains marker, or ok=false when there is none. A
// comment someone else wrote never matches, so planting the marker in one
// does not make it ours to edit. It reads at most 30 pages.
func (a *GitHubApp) FindIssueComment(ctx context.Context, installationID int64, repoPath string, number int, marker string) (IssueComment, bool, error) {
	for page := 1; page <= 30; page++ {
		raw, err := a.installationCall(ctx, installationID, http.MethodGet,
			fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=100&page=%d", repoPath, number, page), "", nil, 0)
		if err != nil {
			return IssueComment{}, false, err
		}
		var batch []IssueComment
		if err := json.Unmarshal(raw, &batch); err != nil {
			return IssueComment{}, false, err
		}
		for _, c := range batch {
			if a.WrittenBy(c) && strings.Contains(c.Body, marker) {
				return c, true, nil
			}
		}
		if len(batch) < 100 {
			break
		}
	}
	return IssueComment{}, false, nil
}

// CreateIssueComment adds a comment to a pull request and returns its id. It
// needs the App's Pull requests: write permission.
func (a *GitHubApp) CreateIssueComment(ctx context.Context, installationID int64, repoPath string, number int, body string) (int64, error) {
	raw, err := a.installationCall(ctx, installationID, http.MethodPost,
		fmt.Sprintf("/repos/%s/issues/%d/comments", repoPath, number), "", map[string]string{"body": body}, 0)
	if err != nil {
		return 0, err
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return 0, err
	}
	return out.ID, nil
}

// UpdateIssueComment replaces a comment's body.
func (a *GitHubApp) UpdateIssueComment(ctx context.Context, installationID int64, repoPath string, id int64, body string) error {
	_, err := a.installationCall(ctx, installationID, http.MethodPatch,
		fmt.Sprintf("/repos/%s/issues/comments/%d", repoPath, id), "", map[string]string{"body": body}, 0)
	return err
}
