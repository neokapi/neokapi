// Package event provides an event bus for publishing and subscribing to
// events in the neokapi platform.
package event

import (
	"context"
	"time"
)

type actorKeyType struct{}
type actorNameKeyType struct{}

// WithActor returns a context that carries the given actor (user) ID and name.
// The EventEmittingStore uses this to attribute events to the authenticated user.
func WithActor(ctx context.Context, actorID, actorName string) context.Context {
	ctx = context.WithValue(ctx, actorKeyType{}, actorID)
	if actorName != "" {
		ctx = context.WithValue(ctx, actorNameKeyType{}, actorName)
	}
	return ctx
}

// ActorFromContext extracts the actor ID from the context, or "" if not set.
func ActorFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(actorKeyType{}).(string); ok {
		return v
	}
	return ""
}

// ActorNameFromContext extracts the actor name from the context, or "" if not set.
func ActorNameFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(actorNameKeyType{}).(string); ok {
		return v
	}
	return ""
}

type toolKeyType struct{}

// Tool is the tool a request or a job acts as, when a member's tool token
// authenticated it. The actor (WithActor) is then the member who issued the
// token, and the tool is who did the work.
type Tool struct {
	// Name is the tool's name, as the token was minted with.
	Name string
	// TokenID is the id of the token the tool authenticated with.
	TokenID string
}

// The event data keys a tool is recorded under.
const (
	DataActorKind = "actor_kind"
	DataActorName = "actor_name"
	DataTokenID   = "token_id"
	// ActorKindTool is the actor kind of work a tool did.
	ActorKindTool = "tool"
)

// WithTool returns a context that carries the tool a request acts as. A tool
// with no name leaves the context as it is.
func WithTool(ctx context.Context, t Tool) context.Context {
	if t.Name == "" {
		return ctx
	}
	return context.WithValue(ctx, toolKeyType{}, t)
}

// ToolFromContext returns the tool the context carries, and whether it carries
// one.
func ToolFromContext(ctx context.Context) (Tool, bool) {
	t, ok := ctx.Value(toolKeyType{}).(Tool)
	return t, ok && t.Name != ""
}

// StampTool records the context's tool on an event's data: actor_kind tool,
// actor_name the tool's name and token_id its token, replacing whatever the
// data said, and no session, which a tool does not have. The event's Actor
// stays the member who issued the token. A nil
// map is allocated when there is a tool to record; without one, data is
// returned as it is.
func StampTool(ctx context.Context, data map[string]string) map[string]string {
	t, _ := ToolFromContext(ctx)
	return t.Stamp(data)
}

// Stamp is StampTool for a tool held outside a context, such as a push job's
// manifest. A tool with no name returns data as it is.
func (t Tool) Stamp(data map[string]string) map[string]string {
	if t.Name == "" {
		return data
	}
	if data == nil {
		data = map[string]string{}
	}
	data[DataActorKind] = ActorKindTool
	data[DataActorName] = t.Name
	data[DataTokenID] = t.TokenID
	delete(data, "session")
	return data
}

// WithoutNames is the data of an event without the names and the email addresses of
// people, for a record that outlives their accounts. The record has the ids of the
// people. The name of an agent or a tool stays: an event has the agent's own name there,
// and never the one of the member that the agent works for.
func WithoutNames(data map[string]string) map[string]string {
	kept := make(map[string]string, len(data))
	for key, value := range data {
		switch key {
		case "email", "from_name", "to_name":
			// Only older entries of the audit log have them.
			continue
		case DataActorName:
			if !ContextActorKind(data[DataActorKind]).worksForAMember() {
				continue
			}
		}
		kept[key] = value
	}
	return kept
}

type reqMetaKeyType struct{}

// RequestMeta carries audit-relevant request metadata for event attribution.
type RequestMeta struct {
	RequestID string
	IP        string
	UserAgent string
}

// WithRequestMeta returns a context carrying request metadata (IP, user-agent,
// request ID) so emitted events can record where an action came from.
func WithRequestMeta(ctx context.Context, m RequestMeta) context.Context {
	return context.WithValue(ctx, reqMetaKeyType{}, m)
}

// RequestMetaFromContext extracts request metadata from the context, or the zero
// value if not set.
func RequestMetaFromContext(ctx context.Context) RequestMeta {
	if v, ok := ctx.Value(reqMetaKeyType{}).(RequestMeta); ok {
		return v
	}
	return RequestMeta{}
}

// EventType classifies events emitted by the system.
type EventType string

const (
	// Content events
	EventBlockCreated EventType = "block.created"
	EventBlockUpdated EventType = "block.updated"
	EventBlockDeleted EventType = "block.deleted"
	// EventBlockRedraftRequested records a person asking for one block to be
	// drafted again into one language. ResourceID is the block's platform
	// id; Data carries job_id, item, unit, locale and stream.
	EventBlockRedraftRequested EventType = "block.redraft_requested"

	// Project events
	EventProjectCreated EventType = "project.created"
	EventProjectUpdated EventType = "project.updated"
	EventProjectDeleted EventType = "project.deleted"

	// EventProjectSettingChanged records one recipe-owned setting a push
	// changed on a project. ResourceID names the setting, Before and After
	// carry its effective value on each side, and Actor is the pusher.
	EventProjectSettingChanged EventType = "project.setting_changed"

	// Version events
	EventVersionCreated EventType = "version.created"

	// Connector events
	EventPullCompleted EventType = "connector.pull.completed"
	EventPushCompleted EventType = "connector.push.completed"

	// EventPushSentForReview records a push that stored no block and
	// declared no collection, and sent source approvals for review. It is
	// the push's feed record: EventPushCompleted goes out only for a push
	// that changed content, because it starts convergence runs, automations
	// and scans. Data carries stream, push_id and source_proposed.
	EventPushSentForReview EventType = "connector.push.sent_for_review"

	// EventPreviewPushed records a preview push applied to a pull request's
	// overlay stream (#4487). Data carries what EventPushCompleted carries.
	// It is its own event so that nothing that drafts with AI, posts or
	// notifies hears of a preview: a consumer that acts on overlays
	// subscribes to it on purpose.
	EventPreviewPushed EventType = "source.preview.pushed"

	EventSyncCompleted EventType = "connector.sync.completed"

	// Convergence state events (#4398). The reconciler publishes them once
	// per stream when the stream goes quiet, or when its oldest unsummarized
	// view is an hour old, so a burst of changes yields one event of each
	// kind. Data carries workspace_id, workspace_slug, stream, ended (quiet
	// or cap), since and until; each event adds its own fields.
	//
	// EventWorkDrafted: drafts were queued. items, items_count, locales,
	// drafted_count (item and language pairs).
	EventWorkDrafted EventType = "work.drafted"
	// EventWorkCheckFailed: rechecks failed and became drafts. count.
	EventWorkCheckFailed EventType = "work.check_failed"
	// EventWorkHeld: a gate held work. reasons (comma-separated hold
	// reasons), held_count, held (JSON rows by reason), blocked_on_source.
	EventWorkHeld EventType = "work.held"
	// EventWorkNeedsPerson: drafts kept leaving work owed, and the rows are
	// left to a person. count.
	EventWorkNeedsPerson EventType = "work.needs_person"
	// EventWorkTriedAgain: a person sent work that needed a person back to
	// the runs, to be drafted again. Unlike the events above it is published
	// at once, by the request. stream, locale (empty for every language),
	// items, reopened_count, kept_count (rows left because a person
	// translated in them since).
	EventWorkTriedAgain EventType = "work.tried_again"
	// EventWorkRechecked: a person asked for a stream's translations to be
	// held to the checks again, and the ones a model drafted that fail to be
	// drafted again. Published at once, by the request. stream, locale (empty
	// for every language).
	EventWorkRechecked EventType = "work.rechecked"
	// EventWorkOlderPromptDecided: a person decided what happens to the
	// project's AI translations made with an older prompt. Published at
	// once, by the request. decision (keep or retranslate), count, contract,
	// stream (the stream the request came from, empty for keep).
	EventWorkOlderPromptDecided EventType = "work.older_prompt_decided"
	// EventItemConverged: items were found current. items, items_count,
	// rows_count, all_items (the whole stream).
	EventItemConverged EventType = "item.converged"
	// EventLanguagePassedCheck: languages that owe no work on the stream,
	// and owed some, or had no state, when it last went quiet. locales,
	// converged_count (the rows item.converged counts beside it). Published
	// only when the stream goes quiet.
	EventLanguagePassedCheck EventType = "language.passed_check"
	// EventLanguageFellBehind: languages that had passed owe work again.
	// locales, converged_count. Published only when the stream goes quiet.
	EventLanguageFellBehind EventType = "language.fell_behind"
	// EventConvergenceActivitySummarized summarizes a stream's views since
	// its last summary. Its data: views, run_id (the last view's), state and
	// stall_reason, standing (each language's state and how many translations
	// were produced in it, JSON), passes, produced_count, locales (the languages
	// something was produced in, or else the ones worked on or behind),
	// locales_count, the counts of the events above, languages_passed, languages_behind, and deliver. State and
	// stall_reason give the stream's state worded as a run outcome:
	// converged, parked, failed, or running at the cap. Deliver is "true"
	// when an item of main converged since main last went quiet, and main
	// is quiet now.
	EventConvergenceActivitySummarized EventType = "convergence.activity.summarized"
	// EventContentPublishRequested asks the content publisher, which runs in
	// the worker, to publish a stream's translations bundle now. Data carries
	// stream; Actor is the member who asked.
	EventContentPublishRequested EventType = "content.publish_requested"
	// EventContentRevokeRequested asks the content publisher to take a
	// project's bundles off the public delivery bucket, because its members
	// opted it out, it stopped being public, or it was archived or deleted.
	// WorkspaceID is the workspace that the bundles sit under. Data: reason.
	// Those of a deleted workspace are taken down with the rest of it
	// (package removal).
	EventContentRevokeRequested EventType = "content.revoke_requested"
	// EventConvergenceStreamChanged: a view of a stream opened or ended, so
	// the stream's state may have changed. The apps read the stream's state
	// again (GET …/convergence/streams/:stream). Data carries workspace_id,
	// workspace_slug, stream, run_id and run_state (the view's state).
	EventConvergenceStreamChanged EventType = "convergence.stream.changed"

	// Flow events
	EventFlowStarted   EventType = "flow.started"
	EventFlowCompleted EventType = "flow.completed"
	EventFlowFailed    EventType = "flow.failed"

	// Extraction events
	EventExtractionCompleted EventType = "extraction.completed"

	// EventContextScanCompleted fires when a term scan of a project
	// completes. ProjectID is the scanned project; Data carries job_id and
	// workspace_slug.
	EventContextScanCompleted EventType = "context.scan.completed"

	// Quality events
	EventQualityGatePass EventType = "quality.gate.pass"
	EventQualityGateFail EventType = "quality.gate.fail"

	// Stream events
	EventStreamCreated  EventType = "stream.created"
	EventStreamMerged   EventType = "stream.merged"
	EventStreamDeleted  EventType = "stream.deleted"
	EventStreamLocked   EventType = "stream.locked"
	EventStreamUnlocked EventType = "stream.unlocked"
	EventStreamTagged   EventType = "stream.tagged"

	// Collection events
	EventCollectionCreated EventType = "collection.created"
	EventCollectionUpdated EventType = "collection.updated"
	EventCollectionDeleted EventType = "collection.deleted"

	// Item events
	EventItemCreated EventType = "item.created"
	EventItemDeleted EventType = "item.deleted"
	// EventItemsRetired records the files a push to main found gone from the
	// source. The items are hidden and keep their content, and return when
	// the files do. One event names every file of the push.
	EventItemsRetired EventType = "item.retired"

	// Voice events
	EventVoiceCheckStarted   EventType = "voice.check.started"
	EventVoiceCheckCompleted EventType = "voice.check.completed"
	EventVoiceDrift          EventType = "voice.drift"
	EventVoiceCorrected      EventType = "voice.corrected"
	EventVoiceProfileUpdated EventType = "voice.profile.updated"

	// The correction-learning loop's rule decisions. A correction-derived rule
	// is promoted or rejected by a reviewer; a promoted rule can be demoted.
	// Each carries the context change it makes (ContextChange). The server
	// publishes no rule_auto_promoted event: the profile's threshold proposes
	// a rule for review instead. The type stays because the audit log and the
	// feed hold events under it, as the demotion's value, which predates the
	// voice vocabulary, does.
	EventVoiceRulePromoted     EventType = "voice.rule_promoted"
	EventVoiceRuleAutoPromoted EventType = "voice.rule_auto_promoted"
	EventVoiceRuleRejected     EventType = "voice.rule_rejected"
	EventVoiceRuleDemoted      EventType = "brand.rule.demoted"

	// EventContextRecorded records one write to a project's context ledger
	// on the server: a push of context objects that carries new operations,
	// or one answer given through Decide. One event covers the whole write,
	// and its counts say what the write held. Data carries the fields of
	// ContextChange.
	EventContextRecorded EventType = "context.recorded"

	// EventContextAnswered records that the answers of a push are about changes
	// that waited for review, and may have settled them. The server then brings
	// the open change-sets that hold them up to what still waits. Data carries
	// workspace_slug.
	EventContextAnswered EventType = "context.answered"

	// EventRecipeChanged records one change to what a project declares: the
	// collections and their coordinates a push reconciled, the recipe-owned
	// settings a push applied, or the target languages a member set. Data
	// carries the fields of RecipeChange, the before and after values
	// included.
	EventRecipeChanged EventType = "recipe.changed"

	// EventTermsChanged records that a workspace's terms changed and the
	// context graph of its projects was rebuilt against them, after the burst
	// of concept, change-set and context events the change made has settled.
	// Data carries workspace_slug and, when every event of the burst named
	// its concept, concept_ids (comma-separated). Without concept_ids the
	// change may reach any concept of the workspace.
	EventTermsChanged EventType = "terms.changed"

	// Workflow events (Bowrain AD-014)
	EventPushAutomationsCompleted EventType = "push.automations.completed"

	// EventReviewCompleted fires when a governed project's open review queue
	// empties: the last pending per-locale review was approved, via the editor
	// review endpoint or the bulk approve-passing endpoint. The durable
	// review-completion subscription turns it into a completing convergence run
	// so the now-approved content flows straight to delivery with no extra user
	// action. ProjectID is the project; Data carries the stream.
	EventReviewCompleted EventType = "review.completed"

	// EventReviewDecided records one review decision on one block's target for
	// one locale: an approval, a plain un-review, or a rejection. Data carries
	// the locale, the stream, the decision and any reason; Before/After carry
	// the rung the target moved between.
	EventReviewDecided EventType = "review.decided"

	// EventReviewBulkApproved records one approve-passing pass over a locale,
	// with the counts it approved and left pending. The pass promotes whatever
	// clears the ship bar, so its unit is the pass rather than the block; the
	// per-block record of who approved what is the decision ledger.
	EventReviewBulkApproved EventType = "review.bulk_approved"

	// EventReviewPushDecided records the rungs one push moved in one locale,
	// as counts per decision: the push's unit in the audit trail, in place of
	// one review.decided per target. Data carries the locale, the stream,
	// via=push, decided (the total), decisions (a JSON object of decision to
	// count) and the push's correlation_id. The per-target record is the
	// decision ledger and the block history rows under that correlation id.
	EventReviewPushDecided EventType = "review.push_decided"

	// The proposed source approvals. A push files one for a source approval
	// the venue did not accept from the pusher (Actor: the proposer); a
	// reviewer accepts or declines it (Actor: the reviewer); a write of
	// another source revision lapses it. Data carries the proposal, the item,
	// the unit, the revision it approves and, for a proposal, the push job.
	// A write that proposes or lapses many approvals sends one proposed or
	// lapsed event per SourceApprovalBatch of them, listed in proposals; read
	// every approval an event names with SourceApprovals.
	EventSourceApprovalProposed EventType = "source.approval.proposed"
	EventSourceApprovalAccepted EventType = "source.approval.accepted"
	EventSourceApprovalDeclined EventType = "source.approval.declined"
	EventSourceApprovalLapsed   EventType = "source.approval.lapsed"
	// EventSourceProposalSettled says a write gave a text the wording an open
	// proposal asked for (Actor: who wrote it), with the data of a lapse.
	EventSourceProposalSettled EventType = "source.proposal.settled"

	// Membership & access-governance events (security audit)
	EventMemberAdded         EventType = "member.added"
	EventMemberRemoved       EventType = "member.removed"
	EventMemberRoleChanged   EventType = "member.role_changed"
	EventOwnerChanged        EventType = "member.owner_changed"
	EventRoleTemplateCreated EventType = "role.template.created"
	EventRoleTemplateUpdated EventType = "role.template.updated"
	EventRoleTemplateDeleted EventType = "role.template.deleted"
	EventInviteCreated       EventType = "invite.created"
	EventInviteAccepted      EventType = "invite.accepted"
	EventInviteRevoked       EventType = "invite.revoked"

	// Identity & credential events (security audit)
	EventTokenCreated EventType = "token.created"
	EventTokenRevoked EventType = "token.revoked"
	EventAuthLogin    EventType = "auth.login"
	EventAuthLogout   EventType = "auth.logout"
	EventAuthFailed   EventType = "auth.failed"
	// EventForgeInstallationConnected records a GitHub App installation
	// connected to a workspace after its administrator signed in with GitHub.
	EventForgeInstallationConnected EventType = "forge.installation.connected"
	// EventForgeAccountLinked records a member linking a forge account, such
	// as their GitHub account, after signing in to it; Unlinked, removing it.
	EventForgeAccountLinked   EventType = "forge.account.linked"
	EventForgeAccountUnlinked EventType = "forge.account.unlinked"
	// EventDraftLabelRefused records that someone added the draft label to a
	// pull request and turned nothing on, because they are not a member who
	// manages the project with their GitHub account linked. The project's
	// managers are notified. Data carries repo, pr, pr_url, sender (the
	// GitHub login), stream and workspace_slug. It carries no stream_kind:
	// the notice goes to the managers in Bowrain, since the check on the
	// pull request names none of them.
	EventDraftLabelRefused EventType = "forge.draft_label.refused"

	// Authorization-decision events (security audit). Emitted when a request is
	// denied by the permission layer so that access failures are visible.
	EventAuthzDenied EventType = "authz.denied"

	// Change-governance events
	EventRollbackPerformed EventType = "rollback.performed"
	// EventContentChanged records a change set the change service applied to
	// a stream: who sent it, from which surface, under which governance, and
	// the correlation id its block_history and change_log rows carry.
	EventContentChanged EventType = "content.changed"
	// EventContentAccessChanged records a block moved along the access ladder
	// (open, restricted, published) that governs who may change its content.
	EventContentAccessChanged EventType = "content.access_changed"

	// Platform-administration events. Emitted when instance-wide platform
	// configuration changes in the ctrl control plane, so every server and worker
	// refreshes its cached settings without a redeploy (fan-out subscription).
	EventPlatformConfigChanged EventType = "platform_config.changed"
	// EventInternalAccountChanged records that an administrator of the instance
	// marked an account as an internal or test one, or removed that mark.
	EventInternalAccountChanged EventType = "account.internal_changed"
)

// Event is a typed message emitted by the system.
type Event struct {
	ID          string            `json:"id"`
	Type        EventType         `json:"type"`
	Source      string            `json:"source"` // Component that emitted the event
	ProjectID   string            `json:"project_id"`
	WorkspaceID string            `json:"workspace_id,omitempty"` // Set for workspace-scoped (non-project) events
	Actor       string            `json:"actor,omitempty"`        // User or system that triggered the event
	Data        map[string]string `json:"data"`                   // Event-specific key-value data
	CausationID string            `json:"causation_id"`           // For tracing automation chains / grouping a batch
	Timestamp   time.Time         `json:"timestamp"`

	// Audit enrichment (who/what/where/outcome). All optional; populated for
	// auditable mutations and security events.
	ResourceType string            `json:"resource_type,omitempty"` // e.g. "member", "role_template", "tm_entry"
	ResourceID   string            `json:"resource_id,omitempty"`   // ID of the affected resource
	Effect       string            `json:"effect,omitempty"`        // "allow" | "deny" for authorization decisions
	Before       map[string]string `json:"before,omitempty"`        // prior state (for change diffs)
	After        map[string]string `json:"after,omitempty"`         // new state (for change diffs)
	RequestID    string            `json:"request_id,omitempty"`    // correlates with request logs
	IP           string            `json:"ip,omitempty"`            // client IP
	UserAgent    string            `json:"user_agent,omitempty"`    // client user-agent
}

// DataStreamKind is the Data key that names the kind of the stream an event
// is about, set only for an overlay (StreamKindOverlay).
const DataStreamKind = "stream_kind"

// StreamKindOverlay is the DataStreamKind value of an overlay stream (#4487).
const StreamKindOverlay = "overlay"

// DataOverlayOriginKind and DataOverlayOriginRef name the origin of the
// overlay a source.preview.pushed event is about (core/venue.OverlayOrigin),
// so a forge's binding can tell its own overlays from others.
const (
	DataOverlayOriginKind = "overlay_origin_kind"
	DataOverlayOriginRef  = "overlay_origin_ref"
)

// OnOverlay reports whether the event is about an overlay. An overlay is
// shown where it came from (a pull request's check and page) and not in the
// project's feed, so the activity feed and the notifications leave such an
// event out.
func (e Event) OnOverlay() bool { return e.Data[DataStreamKind] == StreamKindOverlay }

// EventHandler processes an event. Fan-out delivery is best-effort: a
// subscriber reading the tail has nothing to redeliver from, so it reports
// nothing.
type EventHandler func(Event)

// GroupHandler processes one event delivered to a consumer group, and says
// whether the delivery is finished.
//
// A nil return acknowledges the event. A non-nil return leaves it pending, so a
// durable bus redelivers it. That is the only reason a group differs from a
// tail read. Return an error exactly when the side effect MUST happen and did
// not; a handler that returns an error for work it merely chose not to do turns
// its consumer group into a redelivery loop.
//
// Redelivery means every side effect behind an error return needs an
// idempotency key: the delivery that failed may have half-happened, and the
// reclaim sweep re-runs handlers whose original consumer died after finishing.
type GroupHandler func(Event) error

// Subscription represents an active event subscription.
type Subscription struct {
	ID        string
	EventType EventType // Empty = all events
	Group     string    // Consumer group name (for distributed buses; empty = broadcast)
	Handler   EventHandler
}

// EventBus is the interface for publishing and subscribing to events.
type EventBus interface {
	Publish(event Event)
	Subscribe(eventType EventType, handler EventHandler) *Subscription
	SubscribeAll(handler EventHandler) *Subscription
	// SubscribeGroup subscribes with a named consumer group. In distributed
	// buses, only one instance in the group receives each event, the group's
	// position survives restarts, and a handler that returns an error leaves
	// the event pending for redelivery. Falls back to SubscribeAll for
	// in-process buses, which have nothing to redeliver from.
	SubscribeGroup(group string, handler GroupHandler) *Subscription
	Unsubscribe(sub *Subscription)
	Close()
}
