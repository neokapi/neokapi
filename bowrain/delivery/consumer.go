package delivery

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/observe"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// Group is the durable consumer group the publisher reads its events in.
// Stable by design: the group's resume position on the bus is keyed by it.
const Group = "content-publish"

// publishTimeout bounds one publication.
const publishTimeout = 15 * time.Minute

// Consumer publishes a bundle when a quiet summary requests delivery or a
// member requests it through the API. Only the worker can write the bucket.
type Consumer struct {
	Publisher *Publisher
	// Claims makes each event publish once across worker instances. Nil
	// claims every event.
	Claims event.EventClaims
}

// ScopeWorkspace is the scope of a revocation that takes down every project of
// a deleted workspace: the event's Data["scope"], with its WorkspaceID.
const ScopeWorkspace = "workspace"

// Subscribe joins the consumer group on bus. A summary missed during a
// deploy would leave the bundle behind, so the group is durable and one
// instance handles each event.
func (c *Consumer) Subscribe(bus platev.EventBus) {
	bus.SubscribeGroup(Group, c.Handle)
}

// Revokes reports whether ev asks for a project's bundles to be taken off
// the bucket.
func Revokes(ev platev.Event) bool {
	return ev.Type == platev.EventContentRevokeRequested
}

// Wants reports whether ev asks for a publication, and of which stream.
func Wants(ev platev.Event) (stream string, ok bool) {
	switch ev.Type {
	case platev.EventConvergenceActivitySummarized:
		if ev.Data["deliver"] != "true" {
			return "", false
		}
	case platev.EventContentPublishRequested:
	default:
		return "", false
	}
	return bstore.RunStream(ev.Data["stream"]), true
}

// Handle claims an event that asks for a publication and publishes off the
// bus's delivery goroutine, settling the claim with the outcome.
func (c *Consumer) Handle(ev platev.Event) error {
	if _, ok := Wants(ev); !ok && !Revokes(ev) {
		return nil
	}
	ctx := context.WithoutCancel(context.Background())
	ok, err := event.ClaimEvent(ctx, c.Claims, Group, ev)
	if err != nil || !ok {
		return err
	}
	go func() {
		// A publication that panics settles its claim as a failed one.
		err := observe.Contain(ctx, "content delivery", func() (err error) {
			if Revokes(ev) {
				_, err = c.Revoke(ctx, ev)
			} else {
				_, err = c.Run(ctx, ev)
			}
			if err != nil {
				observe.CaptureError(err, ev.ID, map[string]string{
					"kind": "content_delivery", "event_type": string(ev.Type),
				})
			}
			return err
		})
		if err != nil {
			slog.Warn("content delivery failed", "project", ev.ProjectID, "event", ev.ID, "type", ev.Type, "error", err)
		}
		// A failure settles as one the group retries, so a revocation that
		// could not finish runs again.
		event.SettleEvent(ctx, c.Claims, Group, ev, event.ClassError("content_publish", err))
	}()
	return nil
}

// Run publishes the bundle ev asks for and answers what it wrote. An event
// that asks for none answers nil.
func (c *Consumer) Run(ctx context.Context, ev platev.Event) (*Result, error) {
	stream, ok := Wants(ev)
	if !ok {
		return nil, nil
	}
	if c.Publisher == nil {
		return nil, errors.New("content delivery is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	res, err := c.Publisher.Publish(ctx, Request{Project: ev.ProjectID, Stream: stream, RunID: ev.Data["run_id"]})
	if errors.Is(err, ErrNotPublishable) {
		// A refusal is not a failure, but only a project that asked to be
		// delivered reaches it, so it is rare and an operator needs to see
		// why. The reason names the project and never the actor. A project
		// that stopped publishing while a revocation was lost still has
		// bundles on the bucket, so the refusal also clears its prefix; for a
		// project that never published that is one empty listing.
		slog.Info("content not published", "project", ev.ProjectID, "stream", stream, "event", ev.ID, "reason", err.Error())
		ws, werr := c.workspaceOf(ctx, ev)
		if werr != nil || ws == "" {
			return nil, werr
		}
		if _, rerr := c.Publisher.Revoke(ctx, ws, ev.ProjectID, false); rerr != nil && !errors.Is(rerr, ErrStillPublishable) {
			return nil, rerr
		}
		return nil, nil
	}
	if errors.Is(err, jobs.ErrVoiceUnresolved) {
		// Nothing can say whether the translations there pass, and trying again
		// changes nothing until a member binds the voice. The bundle published
		// last stays.
		slog.Warn("content not published, the last bundle stays", "project", ev.ProjectID, "stream", stream, "event", ev.ID, "reason", err.Error())
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	slog.Info("content published", "project", ev.ProjectID, "stream", stream, "event", ev.ID,
		"manifest", res.Manifest, "unchanged", res.Unchanged, "objects_written", res.ObjectsWritten)
	return res, nil
}

// Revoke takes the bundles of the project ev names off the bucket. It reads
// whether the project publishes when it runs, so a request that a member
// overtook by opting back in does nothing.
func (c *Consumer) Revoke(ctx context.Context, ev platev.Event) (*RevokeResult, error) {
	if !Revokes(ev) {
		return nil, nil
	}
	if c.Publisher == nil {
		return nil, errors.New("content delivery is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	var res *RevokeResult
	var err error
	if ev.Data["scope"] == ScopeWorkspace {
		res, err = c.Publisher.RevokeWorkspace(ctx, ev.WorkspaceID)
	} else {
		ws, werr := c.workspaceOf(ctx, ev)
		if werr != nil {
			return nil, werr
		}
		if ws == "" {
			return nil, errors.New("the project belongs to no workspace")
		}
		res, err = c.Publisher.Revoke(ctx, ws, ev.ProjectID, true)
	}
	if errors.Is(err, ErrStillPublishable) {
		slog.Info("content revocation skipped: the project publishes again", "project", ev.ProjectID, "event", ev.ID)
		return nil, nil
	}
	if err != nil {
		return res, err
	}
	slog.Info("content revoked", "project", ev.ProjectID, "event", ev.ID, "reason", ev.Data["reason"],
		"deleted", res.Deleted, "invalidated", res.Invalidated)
	return res, nil
}

// workspaceOf is the id of the workspace the project ev names publishes
// under: the project's own while it exists, and the event's once it was
// deleted, since the server sends the id it read before the delete.
func (c *Consumer) workspaceOf(ctx context.Context, ev platev.Event) (string, error) {
	proj, err := c.Publisher.Content.GetProject(ctx, ev.ProjectID)
	if errors.Is(err, sql.ErrNoRows) {
		return ev.WorkspaceID, nil
	}
	if err != nil {
		return "", fmt.Errorf("read project %s: %w", ev.ProjectID, err)
	}
	if proj.WorkspaceID != "" {
		return proj.WorkspaceID, nil
	}
	return ev.WorkspaceID, nil
}
