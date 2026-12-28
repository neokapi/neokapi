package analytics

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/posthog/posthog-go"

	"github.com/neokapi/neokapi/core/version"
)

// DefaultHost is the default PostHog ingestion host. All bowrain analytics
// go to the PostHog EU project (EU data residency, Bowrain AD-018 / epic 018).
const DefaultHost = "https://eu.i.posthog.com"

// projectAPIKeyPrefix is the prefix of a PostHog project API key. The prefix is
// stable across projects and environments.
const projectAPIKeyPrefix = "phc_"

// IsProjectAPIKey reports whether v looks like a PostHog project API key.
//
// "Non-empty" is not the same as "configured". The SSM parameter behind
// POSTHOG_API_KEY is seeded with a provisioning placeholder, and a placeholder
// that reads as configured is the worst state available: a client is built
// around an invalid token, every event is enqueued against it, and the SDK
// reports nothing back — so the deployment believes it has product analytics
// and has none. A value that fails this check is treated as absent, which
// leaves the server with no analytics client and says so once at startup.
func IsProjectAPIKey(v string) bool {
	return strings.HasPrefix(v, projectAPIKeyPrefix)
}

// Consent reports whether the person with the account id personID said yes to
// usage data.
type Consent func(ctx context.Context, personID string) (bool, error)

// consentTimeout bounds how long an event waits for the answer. The event is
// dropped after it, and the request that caused the event goes on.
const consentTimeout = 2 * time.Second

// PostHogClient wraps the PostHog Go SDK for product analytics.
type PostHogClient struct {
	client  posthog.Client
	consent Consent
}

// NewPostHogClient creates a PostHogClient. If apiKey is empty, all
// operations are no-ops. Without a consent no event of a person is sent.
func NewPostHogClient(apiKey, host string, consent Consent) (*PostHogClient, error) {
	if apiKey == "" {
		return &PostHogClient{}, nil
	}

	if host == "" {
		host = DefaultHost
	}

	client, err := posthog.NewWithConfig(apiKey, posthog.Config{
		Endpoint: host,
	})
	if err != nil {
		return nil, err
	}

	return &PostHogClient{client: client, consent: consent}, nil
}

// CapturePersonEvent tracks what the person with the account id personID did, in
// an app, through a token of theirs, or in a job that one of these started. It
// sends the event only when that person said yes to usage data. The answer is
// read for each event, so a no counts from the next one on.
func (c *PostHogClient) CapturePersonEvent(ctx context.Context, personID, event string, properties map[string]any) {
	c.CapturePersonEvents(ctx, personID, event, []map[string]any{properties})
}

// CapturePersonEvents tracks an action that did the same thing several times,
// as one event for each element of properties. It reads the answer once.
func (c *PostHogClient) CapturePersonEvents(ctx context.Context, personID, event string, properties []map[string]any) {
	if len(properties) == 0 || !c.mayReport(ctx, personID, event) {
		return
	}
	for _, p := range properties {
		c.CaptureEvent(personID, event, p)
	}
}

// mayReport reads whether the person said yes to usage data.
func (c *PostHogClient) mayReport(ctx context.Context, personID, event string) bool {
	if c == nil || c.client == nil || c.consent == nil || personID == "" {
		return false
	}
	// The action is done, so the end of its request does not drop the event.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), consentTimeout)
	defer cancel()
	yes, err := c.consent(ctx, personID)
	if err != nil {
		slog.WarnContext(ctx, "usage event dropped: the person's answer could not be read", "event", event, "error", err)
		return false
	}
	return yes
}

// MarkInternalPerson records at PostHog whether the person's account is an
// internal or a test one. PostHog leaves these persons out of its figures by
// that property. Like an event of the person, it is sent only after their yes.
func (c *PostHogClient) MarkInternalPerson(ctx context.Context, personID string, internal bool) {
	if !c.mayReport(ctx, personID, "$identify") {
		return
	}
	_ = c.client.Enqueue(posthog.Identify{
		DistinctId: personID,
		Properties: posthog.NewProperties().Set("$internal_or_test_user", internal),
	})
}

// CaptureEvent tracks an event that belongs to no person, such as a payment of
// a workspace. distinctID is a workspace, a project or "server". An event of a
// person goes through CapturePersonEvent. Every event automatically carries the
// mandatory taxonomy properties (surface: "server", app_version). When the
// properties include a non-empty workspace_id string, the event is also
// associated with the PostHog "workspace" group ($groups) for group analytics.
func (c *PostHogClient) CaptureEvent(distinctID, event string, properties map[string]any) {
	if c == nil || c.client == nil {
		return
	}

	props := posthog.NewProperties()
	props.Set(PropSurface, SurfaceServer)
	props.Set(PropAppVersion, version.Version)
	for k, v := range properties {
		props.Set(k, v)
	}

	var groups posthog.Groups
	if ws, ok := properties[PropWorkspaceID].(string); ok && ws != "" {
		groups = posthog.NewGroups().Set(GroupWorkspace, ws)
	}

	_ = c.client.Enqueue(posthog.Capture{
		DistinctId: distinctID,
		Event:      event,
		Properties: props,
		Groups:     groups,
	})
}

// Close flushes pending events and closes the client.
func (c *PostHogClient) Close() error {
	if c == nil || c.client == nil {
		return nil
	}
	return c.client.Close()
}
