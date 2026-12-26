package connector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/bowrain/forge"
)

// MaxDeliveredFiles bounds the files one client delivery carries.
const MaxDeliveredFiles = 2000

// FileDelivery is a set of files a client produced, delivered as one commit
// on the delivery branch and the one pull request from it.
type FileDelivery struct {
	// BaseSHA is the commit of the tracked branch the files were made
	// against.
	BaseSHA string
	Files   []forge.FileChange
	Message string
	Title   string
	Body    string
	// Progress, when set, is told how many of the files are written each
	// time more of them are.
	Progress func(written, total int)
}

// DeliveryOutcome says what a delivery did to the pull request.
type DeliveryOutcome string

const (
	// DeliveryOpened committed the files and opened the pull request.
	DeliveryOpened DeliveryOutcome = "opened"
	// DeliveryUpdated committed the files and updated the open pull request.
	DeliveryUpdated DeliveryOutcome = "updated"
	// DeliveryUnchanged found the files match the base commit, so it
	// committed nothing and left the pull request alone.
	DeliveryUnchanged DeliveryOutcome = "unchanged"
)

// DeliveryResult says what a delivery did. An unchanged delivery leaves
// Commit and PR empty.
type DeliveryResult struct {
	Outcome DeliveryOutcome `json:"outcome"`
	Commit  string          `json:"commit,omitempty"`
	PR      *forge.PR       `json:"pull_request,omitempty"`
}

// FileDeliverer delivers files a client produced. The forge connector is
// one.
type FileDeliverer interface {
	ID() string
	// CheckDelivery refuses a delivery for what it asks, before anything
	// reaches the forge.
	CheckDelivery(d FileDelivery) error
	DeliverFiles(ctx context.Context, d FileDelivery) (DeliveryResult, error)
}

var (
	_ FileDeliverer      = (*ForgeConnector)(nil)
	_ platconn.Publisher = (*ForgeConnector)(nil)
)

// ErrDeliveryRefused marks a delivery refused for what it asked, before
// anything reached the forge.
var ErrDeliveryRefused = errors.New("delivery refused")

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrDeliveryRefused, fmt.Sprintf(format, args...))
}

// DeliverFiles commits the files a client produced on the delivery branch,
// based on the commit they were made against, and keeps the one pull request
// from that branch open against the tracked branch. It works through the
// forge's API and clones nothing. Only GitHub offers that API here.
func (c *ForgeConnector) DeliverFiles(ctx context.Context, d FileDelivery) (DeliveryResult, error) {
	if err := c.CheckDelivery(d); err != nil {
		return DeliveryResult{}, err
	}

	token, err := c.tokenFor(ctx)
	if err != nil {
		return DeliveryResult{}, fmt.Errorf("resolve forge credential: %w", err)
	}
	client := c.newClient(token)
	committer, ok := client.(forge.FileCommitter)
	if !ok {
		return DeliveryResult{}, refuse("this forge client cannot commit files")
	}
	message := d.Message
	if message == "" {
		message = "Update content"
	}
	commit, err := committer.CommitFiles(ctx, forge.CommitRequest{
		Repo:          c.repo,
		BaseSHA:       d.BaseSHA,
		TrackedBranch: c.git.branch,
		HeadBranch:    c.deliveryBranch,
		Message:       message,
		Files:         d.Files,
		Progress:      d.Progress,
	})
	if errors.Is(err, forge.ErrBaseNotOnBranch) {
		return DeliveryResult{}, refuse("base %s is not on %s", d.BaseSHA, c.git.branch)
	}
	if err != nil {
		return DeliveryResult{}, err
	}
	if commit == "" {
		return DeliveryResult{Outcome: DeliveryUnchanged}, nil
	}

	title := d.Title
	if title == "" {
		title = c.prTitle
	}
	pr, err := client.EnsureDeliveryPR(ctx, forge.DeliveryRequest{
		Repo:       c.repo,
		HeadBranch: c.deliveryBranch,
		BaseBranch: c.git.branch,
		Title:      title,
		Body:       d.Body,
		Labels:     c.prLabels,
	})
	if err != nil {
		return DeliveryResult{Commit: commit}, fmt.Errorf("delivery branch moved, but ensuring the pull request failed: %w", err)
	}
	slog.InfoContext(ctx, "forge delivery: client files delivered",
		"connector", c.ID(), "project", c.projectID, "files", len(d.Files), "commit", commit, "pr", pr.URL)
	outcome := DeliveryUpdated
	if pr.Opened {
		outcome = DeliveryOpened
	}
	return DeliveryResult{Outcome: outcome, Commit: commit, PR: &pr}, nil
}

// CheckDelivery refuses a delivery for what it asks, before anything reaches
// the forge: a base that is not a full commit SHA, no files or too many, a
// path outside the repository or inside .git, a path named twice, a mode git
// does not store for a file, or a forge other than GitHub.
func (c *ForgeConnector) CheckDelivery(d FileDelivery) error {
	if !isCommitSHA(d.BaseSHA) {
		return refuse("base must be a full commit SHA")
	}
	if len(d.Files) == 0 {
		return refuse("no files")
	}
	if len(d.Files) > MaxDeliveredFiles {
		return refuse("more than %d files", MaxDeliveredFiles)
	}
	seen := make(map[string]bool, len(d.Files))
	for _, f := range d.Files {
		if err := validDeliveryPath(f.Path); err != nil {
			return refuse("%q: %v", f.Path, err)
		}
		if seen[f.Path] {
			return refuse("%q appears twice", f.Path)
		}
		seen[f.Path] = true
		if f.Mode != "" && f.Mode != "100644" && f.Mode != "100755" {
			return refuse("%q: mode %q is not 100644 or 100755", f.Path, f.Mode)
		}
	}
	if c.kind != forge.KindGitHub {
		return refuse("delivering files is supported on GitHub only")
	}
	return nil
}

func isCommitSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// validDeliveryPath accepts a clean path relative to the repository root
// that stays inside it and outside .git.
func validDeliveryPath(p string) error {
	switch {
	case p == "" || len(p) > 4096:
		return errors.New("empty or too long")
	case strings.ContainsAny(p, "\x00\\"):
		return errors.New("contains a NUL or a backslash")
	case strings.HasPrefix(p, "/") || path.Clean(p) != p:
		return errors.New("not a clean relative path")
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == ".." || part == "." || strings.EqualFold(part, ".git") {
			return errors.New("contains . or .. or .git")
		}
	}
	return nil
}
