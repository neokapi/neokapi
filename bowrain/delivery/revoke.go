package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/neokapi/neokapi/host/venue/bundle"
)

// ErrStillPublishable is the error Revoke returns for a project that may
// publish again by the time the revocation runs: a member opted back in, or
// made it public again, after the request. Its publications stay.
var ErrStillPublishable = errors.New("delivery: the project publishes, so its bundles stay")

// revokePage is how many keys one listing returns and one delete removes.
const revokePage = 1000

// RevokeResult is what a revocation removed.
type RevokeResult struct {
	// Deleted counts the keys deleted.
	Deleted int `json:"deleted"`
	// Invalidated is the CDN path invalidated, empty when nothing was.
	Invalidated string `json:"invalidated,omitempty"`
}

// Revoke takes a project's publications off the delivery bucket: when its
// members opt it out, it stops being public, it is archived, or it or its
// workspace is deleted, its translations must stop being served. It deletes
// the stream pointers first, so no build finds a bundle while it is going,
// then the manifests, then the record sets, a page of keys at a time, and
// invalidates the project's prefix on the CDN. The bucket is versioned: a
// delete leaves a delete marker, the CDN serves nothing behind it, and the
// noncurrent version expires.
//
// It reads whether the project publishes when it runs, so a revocation that
// arrives after the project opted back in does nothing; a project that no
// longer exists does not publish. It is idempotent: a run over an empty
// prefix deletes nothing, and invalidates only when always is true, which an
// explicit request sets so that a retry after a failed invalidation still
// reaches the CDN.
func (p *Publisher) Revoke(ctx context.Context, workspaceID, projectID string, always bool) (*RevokeResult, error) {
	if p.Sink == nil {
		return nil, errors.New("delivery: the publisher is not configured")
	}
	if workspaceID == "" || projectID == "" {
		return nil, errors.New("delivery: a revocation needs a workspace and a project")
	}
	release, err := p.lock(ctx, projectID)
	if err != nil {
		return nil, err
	}
	defer release()
	if _, err := p.Publishable(ctx, projectID); err == nil {
		return nil, ErrStillPublishable
	} else if !errors.Is(err, ErrNotPublishable) {
		return nil, err
	}
	return p.revokeLocked(ctx, bundle.ProjectPrefix(workspaceID, projectID), always)
}

// revokeLocked deletes a project's prefix and invalidates it, with the
// project's lock held.
func (p *Publisher) revokeLocked(ctx context.Context, root string, always bool) (*RevokeResult, error) {
	res := &RevokeResult{}
	n, err := p.deleteProject(ctx, root)
	res.Deleted += n
	if err != nil {
		return res, err
	}
	return res, p.invalidate(ctx, root, res, always)
}

// RevokeWorkspace takes the publications of every project of a deleted
// workspace off the bucket: each project's prefix in the order Revoke uses,
// under the project's lock, then whatever else is under the workspace's
// prefix. It invalidates the workspace's prefix when it deleted something, or
// always. A workspace that still exists when it runs keeps its bundles, since
// its visibility does not decide whether its projects publish.
func (p *Publisher) RevokeWorkspace(ctx context.Context, workspaceID string, always bool) (*RevokeResult, error) {
	if p.Sink == nil || p.Content == nil || p.Workspaces == nil {
		return nil, errors.New("delivery: the publisher is not configured to revoke a workspace")
	}
	if workspaceID == "" {
		return nil, errors.New("delivery: a revocation needs a workspace")
	}
	ws, err := p.workspace(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if ws != nil {
		return nil, ErrStillPublishable
	}
	active, err := p.Content.ListWorkspaceProjects(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list the projects of workspace %s: %w", workspaceID, err)
	}
	archived, err := p.Content.ListArchivedProjects(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list the archived projects of workspace %s: %w", workspaceID, err)
	}
	res := &RevokeResult{}
	for _, proj := range append(active, archived...) {
		n, err := p.revokeProject(ctx, workspaceID, proj.ID)
		res.Deleted += n
		if err != nil {
			return res, err
		}
	}
	root := bundle.WorkspacePrefix(workspaceID)
	n, err := p.deleteUnder(ctx, root)
	res.Deleted += n
	if err != nil {
		return res, err
	}
	return res, p.invalidate(ctx, root, res, always)
}

// TakeWorkspaceDown is RevokeWorkspace within the time that a publication has.
func (p *Publisher) TakeWorkspaceDown(ctx context.Context, workspaceID string, always bool) error {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	res, err := p.RevokeWorkspace(ctx, workspaceID, always)
	if err != nil {
		return err
	}
	if res.Deleted > 0 {
		slog.InfoContext(ctx, "the publications of a deleted workspace are down", "workspace", workspaceID,
			"deleted", res.Deleted, "invalidated", res.Invalidated)
	}
	return nil
}

// revokeProject deletes one project's prefix under its lock, for a workspace
// revocation: the workspace's state, read once, stops every project of it.
func (p *Publisher) revokeProject(ctx context.Context, workspaceID, projectID string) (int, error) {
	release, err := p.lock(ctx, projectID)
	if err != nil {
		return 0, err
	}
	defer release()
	return p.deleteProject(ctx, bundle.ProjectPrefix(workspaceID, projectID))
}

// deleteProject deletes a project's prefix: pointers, manifests, record sets.
func (p *Publisher) deleteProject(ctx context.Context, root string) (int, error) {
	deleted := 0
	for _, part := range []string{"streams/", "manifests/", "objects/"} {
		n, err := p.deleteUnder(ctx, root+part)
		deleted += n
		if err != nil {
			return deleted, err
		}
	}
	return deleted, nil
}

// invalidate drops root's paths from the CDN when a revocation deleted
// something, or always.
func (p *Publisher) invalidate(ctx context.Context, root string, res *RevokeResult, always bool) error {
	if res.Deleted == 0 && !always {
		return nil
	}
	res.Invalidated = "/" + root + "*"
	if err := p.Sink.Invalidate(ctx, []string{res.Invalidated}); err != nil {
		return fmt.Errorf("invalidate %s: %w", res.Invalidated, err)
	}
	return nil
}

// deleteUnder deletes every key under prefix, a page at a time. Each page is
// listed afresh from the start, since the keys before it are gone.
func (p *Publisher) deleteUnder(ctx context.Context, prefix string) (int, error) {
	deleted := 0
	last := ""
	for {
		keys, err := p.Sink.List(ctx, prefix, revokePage)
		if err != nil {
			return deleted, fmt.Errorf("list %s: %w", prefix, err)
		}
		if len(keys) == 0 {
			return deleted, nil
		}
		if keys[0] == last {
			return deleted, fmt.Errorf("delete under %s: %s is still listed after it was deleted", prefix, last)
		}
		last = keys[0]
		if err := p.Sink.Delete(ctx, keys); err != nil {
			return deleted, fmt.Errorf("delete under %s: %w", prefix, err)
		}
		deleted += len(keys)
	}
}
