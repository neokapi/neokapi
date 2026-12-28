package event

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/partjoin"
)

// ActivityRecorder subscribes to all events and creates curated activities
// for human consumption. Unlike the AuditLogger (which records raw events),
// the ActivityRecorder produces aggregated, human-readable activity records.
type ActivityRecorder struct {
	store    *bstore.ActivityStore
	bus      platev.EventBus
	sub      *platev.Subscription
	projects ProjectWorkspaceResolver
}

// ActivityRecorderOption configures an ActivityRecorder.
type ActivityRecorderOption func(*ActivityRecorder)

// WithProjectWorkspaces files an event that names a project and no workspace
// under the project's workspace id. Without it such an event is filed under
// an empty workspace, where no feed lists it. The store-emitted project and
// stream events are of this kind.
func WithProjectWorkspaces(r ProjectWorkspaceResolver) ActivityRecorderOption {
	return func(ar *ActivityRecorder) { ar.projects = r }
}

// NewActivityRecorder creates and starts an activity recorder.
func NewActivityRecorder(store *bstore.ActivityStore, bus platev.EventBus, opts ...ActivityRecorderOption) *ActivityRecorder {
	r := &ActivityRecorder{store: store, bus: bus}
	for _, opt := range opts {
		opt(r)
	}
	r.sub = bus.SubscribeGroup("activity-recorder", r.handleEvent)
	return r
}

// Close unsubscribes from the event bus.
func (r *ActivityRecorder) Close() {
	if r.sub != nil {
		r.bus.Unsubscribe(r.sub)
	}
}

// handleEvent files one activity, and reports whether it landed.
//
// The feed is the surface people read to answer what happened, so a write that
// failed is worth redelivering. The entry is keyed on the event id, so the
// second delivery of an event already filed is a no-op.
func (r *ActivityRecorder) handleEvent(ev platev.Event) error {
	// An overlay is shown where it came from, never in the
	// feed (#4487).
	if ev.OnOverlay() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if ev.Type == platev.EventContentChanged {
		if err := r.fileEdits(ctx, ev); err != nil {
			slog.Warn("activity recorder failed to persist an edit", "event_id", ev.ID, "error", err)
			return err
		}
		return nil
	}
	a := r.mapEventToActivity(ev)
	if a == nil {
		return nil
	}
	a.EventID = ev.ID

	if a.WorkspaceID == "" && a.ProjectID != "" && r.projects != nil {
		// A deleted project resolves to nothing, and redelivering its event
		// would not change that, so a failed lookup files the entry as is.
		wsID, err := r.projects.WorkspaceForProject(ctx, a.ProjectID)
		if err != nil {
			slog.Warn("activity recorder could not resolve the project's workspace", "event_id", ev.ID, "project_id", a.ProjectID, "error", err)
		}
		a.WorkspaceID = wsID
	}

	var err error
	if a.Kind == bstore.FeedKindReviewSummary {
		a.ID = reviewRollupID(a)
		item := bstore.RollupItem{ID: ev.ID}
		if ev.ResourceType == "block" {
			item.BlockID, item.Locale = ev.ResourceID, ev.Data["locale"]
		}
		err = r.store.AddToRollup(ctx, a, item)
	} else {
		err = r.store.Create(ctx, a)
	}
	if err != nil {
		slog.Warn("activity recorder failed to persist activity", "event_id", ev.ID, "event_type", ev.Type, "error", err)
		return err
	}
	return nil
}

// reviewRollupID names the roll-up row of somebody's work on texts: one row per
// workspace, project, actor, language and UTC hour. The hour is the one the
// row's first decision or edit fell in, which is also the row's time in the
// feed. An agent's work under a member's login has a row beside the member's.
func reviewRollupID(a *bstore.Activity) string {
	locale := ""
	if len(a.Locales) > 0 {
		locale = a.Locales[0]
	}
	hour := a.CreatedAt.UTC().Truncate(time.Hour).Format(time.RFC3339)
	parts := []string{a.WorkspaceID, a.ProjectID, a.ActorID, locale, hour}
	if a.ActorKind != "" && a.ActorKind != bstore.ActorKindPerson {
		parts = append(parts, a.ActorKind, a.Session)
	}
	return hashID("rvw_", parts...)
}

// hashID names what parts identify together.
func hashID(prefix string, parts ...string) string {
	sum := sha256.Sum256([]byte(partjoin.NUL(parts...)))
	return prefix + hex.EncodeToString(sum[:12])
}

// fileEdits files the texts a person or an agent changed into the roll-up of
// their work in each language, the one that counts their review decisions: a
// text somebody corrects and approves is one piece of work. A text counts once
// for the hour, however often it was saved. A tool's writes are told by its run.
func (r *ActivityRecorder) fileEdits(ctx context.Context, ev platev.Event) error {
	kind := actorKindOf(ev)
	if kind == bstore.ActorKindTool || ev.ProjectID == "" {
		return nil
	}
	edited, err := r.store.EditedTexts(ctx, ev.ProjectID, ev.Data["correlation_id"])
	if err != nil || len(edited) == 0 {
		return err
	}
	inLanguage := map[string][]bstore.EditedText{}
	for _, t := range edited {
		// A variant of a translation, "de;tone=formal", is work in its language.
		language, _, _ := strings.Cut(t.Locale, ";")
		if t.Locale == "" {
			language = ev.Data["source_locale"]
		}
		inLanguage[language] = append(inLanguage[language], t)
	}
	for _, language := range slices.Sorted(maps.Keys(inLanguage)) {
		if language == "" {
			continue
		}
		a := &bstore.Activity{
			WorkspaceID: ev.WorkspaceID, ProjectID: ev.ProjectID, Stream: ev.Data["stream"],
			ActorID: ev.Actor, ActorName: ev.Data["actor_name"], ActorKind: kind, Session: ev.Data["session"],
			Type: bstore.ActivityReviewSummary, Kind: bstore.FeedKindReviewSummary,
			EntityType: "locale", EntityID: language, Locales: []string{language},
			Summary:   "changed blocks in " + LanguageInSentence(language),
			Data:      map[string]string{"locale": language, "stream": ev.Data["stream"]},
			CreatedAt: ev.Timestamp, Counts: map[string]int{"edited": 1},
		}
		a.ID = reviewRollupID(a)
		items := make([]bstore.RollupItem, len(inLanguage[language]))
		for i, t := range inLanguage[language] {
			items[i] = bstore.RollupItem{ID: hashID("edit_", a.ID, t.BlockID, t.Locale), BlockID: t.BlockID, Locale: t.Locale}
		}
		if err := r.store.AddToRollup(ctx, a, items...); err != nil {
			return err
		}
	}
	return nil
}

// actorKindOf is the actor kind an event names, or the one its actor implies:
// an event with no actor was the system's (a tool), any other a person's.
func actorKindOf(ev platev.Event) string {
	switch k := ev.Data["actor_kind"]; k {
	case bstore.ActorKindPerson, bstore.ActorKindAgent, bstore.ActorKindTool:
		return k
	}
	if ev.Actor == "" || ev.Actor == "system" {
		return bstore.ActorKindTool
	}
	return bstore.ActorKindPerson
}

// splitList splits a comma-joined list, dropping empty entries.
func splitList(s string) []string {
	var out []string
	for part := range strings.SplitSeq(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// countsOf builds a counts map from the event's integer fields, keyed as the
// feed counts them. A field that is absent or not a number is left out.
func countsOf(data map[string]string, fields map[string]string) map[string]int {
	counts := map[string]int{}
	for key, field := range fields {
		if n := atoiOr(data[field], -1); n >= 0 {
			counts[key] = n
		}
	}
	return counts
}

// flatContextCounts folds a context change's counts into the feed's flat
// counts: one total per item kind and one per operation.
func flatContextCounts(c platev.ContextCounts) map[string]int {
	counts := map[string]int{}
	for kind, ops := range c {
		for op, n := range ops {
			counts[string(kind)] += n
			counts[string(op)] += n
		}
	}
	return counts
}

func (r *ActivityRecorder) mapEventToActivity(ev platev.Event) *bstore.Activity {
	a := &bstore.Activity{
		ProjectID: ev.ProjectID,
		ActorID:   ev.Actor,
		ActorName: ev.Data["actor_name"],
		Data:      ev.Data,
		// The event's workspace id, or (in handleEvent) the id of the workspace
		// of the project it names. A row under an empty workspace is listed
		// nowhere, which is why the project fallback exists.
		WorkspaceID: cmp.Or(ev.WorkspaceID, ev.Data["workspace_id"]),
		// The time the event happened, so a redelivered event sorts where it
		// happened rather than where it was recorded.
		CreatedAt: ev.Timestamp,
		ActorKind: actorKindOf(ev),
		Session:   ev.Data["session"],
	}
	if a.ActorID == "" {
		a.ActorID = "system"
	}

	switch ev.Type {
	// Project lifecycle
	case platev.EventProjectCreated:
		a.Type = bstore.ActivityProjectCreated
		a.EntityType = "project"
		a.EntityID = ev.ProjectID
		a.Summary = "created project " + ev.Data["name"]
	case platev.EventProjectUpdated:
		a.Type = bstore.ActivityProjectUpdated
		a.EntityType = "project"
		a.EntityID = ev.ProjectID
		a.Summary = "updated project " + ev.Data["name"]
	case platev.EventProjectDeleted:
		a.Type = bstore.ActivityProjectDeleted
		a.EntityType = "project"
		a.EntityID = ev.ProjectID
		a.Summary = "deleted project"

	// Push/pull
	case platev.EventPushCompleted:
		a.Type = bstore.ActivityItemPushed
		a.EntityType = "item"
		a.EntityID = ev.Data["push_id"]
		a.Summary = pushSummary(ev.Data)
		a.Kind = bstore.FeedKindPush
		a.Stream = ev.Data["stream"]
		if a.Stream == "" {
			a.Stream = ev.Data["branch"]
		}
		a.Counts = countsOf(ev.Data, map[string]string{
			"files": "files_count", "blocks": "blocks_count",
			"files_removed": "files_removed", "files_returned": "files_returned", "collections": "collections_count",
			"source_proposed": "source_proposed",
		})
	case platev.EventItemsRetired:
		// A push that also wrote content is one entry, which counts the files
		// it removed.
		if !platev.ChangesStreamContent(ev) {
			return nil
		}
		a.Type = bstore.ActivityItemPushed
		a.EntityType = "item"
		a.EntityID = ev.Data["push_id"]
		a.Kind = bstore.FeedKindPush
		a.Stream = ev.Data["stream"]
		a.Counts = countsOf(ev.Data, map[string]string{"files_removed": "count"})
		a.Summary = "removed " + pluralCount(a.Counts["files_removed"], "file")
	case platev.EventPushSentForReview:
		// A push that changed no content and sent source approvals for
		// review: a push entry carrying only the count it sent.
		a.Type = bstore.ActivityItemPushed
		a.EntityType = "item"
		a.EntityID = ev.Data["push_id"]
		a.Kind = bstore.FeedKindPush
		a.Stream = ev.Data["stream"]
		a.Counts = countsOf(ev.Data, map[string]string{"source_proposed": "source_proposed"})
		a.Summary = "sent " + pluralCount(a.Counts["source_proposed"], "source approval") + " for review"
	case platev.EventPullCompleted:
		a.Type = bstore.ActivityItemPulled
		a.EntityType = "item"
		a.Summary = "pulled content"

	// Block events never reach the feed: a push or converge touches
	// thousands of blocks, and the feed is for people: the push- and
	// run-level entries above are the readable record of that work.

	// Streams
	case platev.EventStreamCreated:
		a.Type = bstore.ActivityStreamCreated
		a.EntityType = "stream"
		a.EntityID = ev.Data["stream"]
		a.Summary = "created stream " + ev.Data["stream"]
		a.Stream = ev.Data["stream"]
	case platev.EventStreamMerged:
		a.Type = bstore.ActivityStreamMerged
		a.EntityType = "stream"
		a.EntityID = ev.Data["stream"]
		a.Summary = "merged stream " + ev.Data["stream"]
	case platev.EventStreamDeleted:
		a.Type = bstore.ActivityStreamDeleted
		a.EntityType = "stream"
		a.EntityID = ev.Data["stream"]
		a.Summary = "deleted stream " + ev.Data["stream"]

	case platev.EventStreamLocked:
		a.Type = bstore.ActivityStreamLocked
		a.EntityType = "stream"
		a.EntityID = ev.Data["stream"]
		a.Summary = "locked stream " + ev.Data["stream"]
	case platev.EventStreamUnlocked:
		a.Type = bstore.ActivityStreamUnlocked
		a.EntityType = "stream"
		a.EntityID = ev.Data["stream"]
		a.Summary = "unlocked stream " + ev.Data["stream"]
	case platev.EventStreamTagged:
		a.Type = bstore.ActivityStreamTagged
		a.EntityType = "stream"
		a.EntityID = ev.Data["stream"]
		a.Summary = "tagged stream " + ev.Data["stream"] + " as " + ev.Data["tag"]
	case platev.EventWorkTriedAgain:
		a.Type = bstore.ActivityWorkTriedAgain
		a.EntityType = "stream"
		a.EntityID = ev.Data["stream"]
		a.Summary = "sent " + pluralCount(atoiOr(ev.Data["reopened_count"], 0), "file") + " that needed a person back to drafting"
		if l := ev.Data["locale"]; l != "" {
			a.Locales = []string{l}
			a.Summary += " in " + LanguageInSentence(l)
		}
	case platev.EventWorkRechecked:
		a.Type = bstore.ActivityWorkRechecked
		a.EntityType = "stream"
		a.EntityID = ev.Data["stream"]
		a.Summary = "asked for the translations to be checked again"
		if l := ev.Data["locale"]; l != "" {
			a.Locales = []string{l}
			a.Summary = "asked for the " + LanguageName(l) + " translations to be checked again"
		}
	case platev.EventWorkOlderPromptDecided:
		a.Type = bstore.ActivityWorkOlderPromptDecided
		a.EntityType = "project"
		a.EntityID = ev.ProjectID
		older := pluralCount(atoiOr(ev.Data["count"], 0), "AI translation") + " made with an older prompt"
		if ev.Data["decision"] == "retranslate" {
			a.Summary = "asked for " + older + " to be translated again"
		} else {
			a.Summary = "kept " + older
		}

	// Flows
	case platev.EventFlowCompleted:
		a.Type = bstore.ActivityFlowCompleted
		a.EntityType = "flow"
		a.Summary = "flow completed"
	case platev.EventFlowFailed:
		a.Type = bstore.ActivityFlowFailed
		a.EntityType = "flow"
		a.EntityID = ev.Data["job_id"]
		a.Summary = flowFailedSummary(ev.Data)

	// Extraction
	case platev.EventExtractionCompleted:
		a.Type = bstore.ActivityExtractionDone
		a.EntityType = "extraction"
		a.Summary = "extraction completed"

	// Quality gates
	case platev.EventQualityGatePass:
		a.Type = bstore.ActivityGatePassed
		a.EntityType = "gate"
		a.EntityID = qualityGateEntity(ev.Data)
		a.Summary = qualityGateSummary(ev.Data, true)
	case platev.EventQualityGateFail:
		a.Type = bstore.ActivityGateFailed
		a.EntityType = "gate"
		a.EntityID = qualityGateEntity(ev.Data)
		a.Summary = qualityGateSummary(ev.Data, false)

	// Voice
	case platev.EventVoiceDrift:
		a.Type = bstore.ActivityVoiceDrift
		a.EntityType = "brand"
		a.Summary = "voice drift detected"

	// Versions
	case platev.EventVersionCreated:
		a.Type = bstore.ActivityVersionCreated
		a.EntityType = "version"
		a.EntityID = ev.Data["version_id"]
		a.Summary = "created version " + ev.Data["label"]

	// Collections
	case platev.EventCollectionCreated:
		a.Type = bstore.ActivityCollectionCreated
		a.EntityType = "collection"
		a.EntityID = ev.Data["collection_id"]
		a.Summary = "created collection " + ev.Data["name"]

	// Recipe changes: what a project declares, with the values before and
	// after the change.
	case platev.EventRecipeChanged:
		change := platev.ParseRecipeChange(ev.Data)
		if change.Empty() {
			return nil
		}
		a.Type = bstore.ActivityRecipeChanged
		a.EntityType = "project"
		a.EntityID = ev.ProjectID
		a.Kind = bstore.FeedKindRecipeChange
		a.Stream = change.Stream
		a.Counts = change.Counts()
		a.Locales = change.Locales()
		a.Coordinates = change.Coordinates()
		a.Summary = recipeChangeSummary(a.Counts)

	// Review decisions: rolled up into one row per actor, language and hour
	// (handleEvent), so a reviewer who approves 300 blocks in a morning files
	// a few rows rather than 300.
	// An accepted or declined source approval a push sent for review counts
	// in the same row, under the source language.
	case platev.EventReviewDecided, platev.EventReviewBulkApproved, platev.EventReviewPushDecided, platev.EventSourceApprovalDeclined:
		locale := ev.Data["locale"]
		if locale == "" {
			return nil
		}
		a.Type = bstore.ActivityReviewSummary
		a.EntityType = "locale"
		a.EntityID = locale
		a.Kind = bstore.FeedKindReviewSummary
		a.Stream = ev.Data["stream"]
		a.Locales = []string{locale}
		a.Summary = "reviewed translations in " + LanguageInSentence(locale)
		// The row stands for many decisions; no one decision's data is its
		// own.
		a.Data = map[string]string{"locale": locale}
		if a.Stream != "" {
			a.Data["stream"] = a.Stream
		}
		switch {
		case ev.Type == platev.EventReviewBulkApproved:
			n := atoiOr(ev.Data["approved"], 0)
			if n <= 0 {
				return nil
			}
			a.Counts = map[string]int{"bulk_approved": n}
		case ev.Type == platev.EventReviewPushDecided:
			// The rungs a push moved, counted per decision.
			var counts map[string]int
			if err := json.Unmarshal([]byte(ev.Data["decisions"]), &counts); err != nil || len(counts) == 0 {
				return nil
			}
			a.Counts = counts
		case ev.Type == platev.EventSourceApprovalDeclined:
			a.Counts = map[string]int{"source_declined": 1}
		case ev.Data["via"] == "proposal":
			// The accept's own decision: the approval is counted once, as
			// the proposal it answers.
			a.Counts = map[string]int{"source_accepted": 1}
		default:
			decision := ev.Data["decision"]
			if decision == "" {
				return nil
			}
			a.Counts = map[string]int{decision: 1}
		}

	// Governed change-sets. The graph's lifecycle is audit-logged separately;
	// these cases are what puts it in the feed people actually read.
	case knowledge.EventChangeSetSubmitted:
		a.Type = bstore.ActivityReviewAssigned
		a.EntityType = "changeset"
		a.EntityID = ev.Data["changeset_id"]
		a.Summary = "submitted a change for review"
	case knowledge.EventChangeSetApproved:
		a.Type = bstore.ActivityReviewDecided
		a.EntityType = "changeset"
		a.EntityID = ev.Data["changeset_id"]
		a.Summary = "approved a change"
		if ev.Data["review_basis"] == string(knowledge.BasisSoloOwner) {
			a.Summary = "approved their own change, as the only reviewer"
		}
	case knowledge.EventChangeSetRejected:
		a.Type = bstore.ActivityReviewDecided
		a.EntityType = "changeset"
		a.EntityID = ev.Data["changeset_id"]
		a.Summary = "rejected a change"
	case knowledge.EventChangeSetReturned:
		a.Type = bstore.ActivityReviewAssigned
		a.EntityType = "changeset"
		a.EntityID = ev.Data["changeset_id"]
		a.Summary = "returned a change for another approval"
	case knowledge.EventChangeSetMerged:
		a.Type = bstore.ActivityReviewDecided
		a.EntityType = "changeset"
		a.EntityID = ev.Data["changeset_id"]
		a.Summary = "merged a change into the workspace terms"
	case knowledge.EventChangeSetCreated:
		a.Type = bstore.ActivityChangeSetOpened
		a.EntityType = "changeset"
		a.EntityID = ev.Data["changeset_id"]
		a.Summary = "opened a change"
	case knowledge.EventChangeSetAbandoned:
		if ev.Data["nothing_left"] != "" {
			return nil
		}
		a.Type = bstore.ActivityChangeSetAbandoned
		a.EntityType = "changeset"
		a.EntityID = ev.Data["changeset_id"]
		a.Summary = "abandoned a change"
	case knowledge.EventChangeSetSuperseded:
		a.Type = bstore.ActivityChangeSetSuperseded
		a.EntityType = "changeset"
		a.EntityID = ev.Data["changeset_id"]
		a.Summary = "superseded a change with a newer proposal"

	// Pilots: a change-set bound to a project's content stream, tried before it
	// is merged everywhere.
	case knowledge.EventPilotStarted:
		a.Type = bstore.ActivityPilotStarted
		a.EntityType = "changeset"
		a.EntityID = ev.Data["changeset_id"]
		a.Stream = ev.Data["stream"]
		a.Summary = pilotSummary("started trying a change", ev.Data)
	case knowledge.EventPilotStopped:
		a.Type = bstore.ActivityPilotStopped
		a.EntityType = "changeset"
		a.EntityID = ev.Data["changeset_id"]
		a.Stream = ev.Data["stream"]
		a.Summary = pilotSummary("stopped trying a change", ev.Data)

	// Concepts, evidence, and discussion: the ordinary (ungoverned) edits to
	// the graph, which are most of what a steward's day looks like.
	case knowledge.EventConceptCreated:
		a.Type = bstore.ActivityConceptCreated
		a.EntityType = "concept"
		a.EntityID = ev.Data["concept_id"]
		a.Summary = "created a concept"
	case knowledge.EventConceptUpdated:
		a.Type = bstore.ActivityConceptUpdated
		a.EntityType = "concept"
		a.EntityID = ev.Data["concept_id"]
		a.Summary = "updated a concept"
	case knowledge.EventConceptDeleted:
		a.Type = bstore.ActivityConceptDeleted
		a.EntityType = "concept"
		a.EntityID = ev.Data["concept_id"]
		a.Summary = "deleted a concept"
	case knowledge.EventConceptTermStatusChanged:
		a.Type = bstore.ActivityConceptTermStatus
		a.EntityType = "concept"
		a.EntityID = ev.Data["concept_id"]
		a.Summary = "changed a term's status"
	case knowledge.EventConceptRelationAdded:
		a.Type = bstore.ActivityConceptRelationAdded
		a.EntityType = "concept"
		a.EntityID = ev.Data["concept_id"]
		a.Summary = "connected two concepts"
	case knowledge.EventConceptRelationRemoved:
		a.Type = bstore.ActivityConceptRelationRemoved
		a.EntityType = "concept"
		a.EntityID = ev.Data["concept_id"]
		a.Summary = "removed a relation between concepts"
	case knowledge.EventObservationAdded:
		a.Type = bstore.ActivityObservationAdded
		a.EntityType = "concept"
		a.EntityID = ev.Data["concept_id"]
		a.Summary = "recorded an observation"
	case knowledge.EventConceptCommentAdded:
		a.Type = bstore.ActivityCommentAdded
		a.EntityType = "concept"
		a.EntityID = ev.Data["concept_id"]
		a.Summary = "commented on a concept"

	// Connector sync
	case platev.EventSyncCompleted:
		a.Type = bstore.ActivityConnectorSynced
		a.EntityType = "connector"
		a.Summary = "connector sync completed"

	// Convergence: one entry per stream per quiet period, capped at an hour
	// (#4398), answering "did the loop run, and what came of it". Mapped for
	// every outcome, because a failed or parked one is the entry worth
	// scanning for; the summary says what the runs drafted or why the last one
	// stopped. A summary of no run (a delivery owed from an earlier period)
	// files nothing.
	case platev.EventConvergenceActivitySummarized:
		if atoiOr(ev.Data["views"], 0) == 0 {
			return nil
		}
		a.Type = bstore.ActivityFlowCompleted
		if ev.Data["state"] == "failed" {
			a.Type = bstore.ActivityFlowFailed
		}
		a.EntityType = "run"
		a.EntityID = ev.Data["run_id"]
		a.Summary = convergenceRunSummary(ev.Data)
		a.Kind = bstore.FeedKindConvergenceActivity
		a.Stream = ev.Data["stream"]
		a.Locales = splitList(ev.Data["locales"])
		a.Counts = countsOf(ev.Data, map[string]string{
			"passes": "passes", "locales": "locales_count", "produced": "produced_count",
		})
		if ev.Actor == "" {
			a.ActorName = "convergence"
		}

	// Context changes: writes to a project's context ledger and decisions
	// about voice rules and profiles. An event that counts no item carries no
	// context change and stays out of the feed.
	case platev.EventContextRecorded, platev.EventVoiceProfileUpdated,
		platev.EventVoiceRulePromoted, platev.EventVoiceRuleAutoPromoted,
		platev.EventVoiceRuleRejected, platev.EventVoiceRuleDemoted:
		change := platev.ParseContextChange(ev.Data)
		if change.Counts.Total() == 0 {
			return nil
		}
		a.Type = bstore.ActivityContextChanged
		a.EntityType = string(change.ItemKind)
		if a.EntityType == "" {
			a.EntityType = "context"
		}
		a.EntityID = change.ItemID
		a.Summary = change.Counts.Describe()
		a.Kind = bstore.FeedKindContextChange
		a.Counts = flatContextCounts(change.Counts)
		// A voice event names the workspace as its project; a voice profile
		// belongs to the workspace, so the row names no project.
		if ev.ProjectID != "" && ev.ProjectID == ev.WorkspaceID {
			a.ProjectID = ""
		}

	default:
		// Skip events we don't map to activities.
		return nil
	}

	// Somebody's own edit of a concept, or their decision on a suggested one, is
	// a change to the context. A merge's concept events carry no change: the
	// change-set's entry tells of them.
	if a.EntityType == "concept" && a.Kind == "" {
		if change := platev.ParseContextChange(ev.Data); change.Counts.Total() > 0 {
			a.Kind = bstore.FeedKindContextChange
			a.Counts = flatContextCounts(change.Counts)
			a.ProjectID = cmp.Or(a.ProjectID, ev.Data["project_id"])
		}
	}
	if strings.HasPrefix(string(ev.Type), changeSetEventPrefix) {
		a.Kind = bstore.FeedKindChangeSet
		// A change set belongs to the workspace; one tied to a project names
		// it in its data, and the project feed lists it there.
		if a.ProjectID == "" {
			a.ProjectID = ev.Data["project_id"]
		}
		// The step the change set reached, from the event's type. The
		// event's own map is shared with every other subscriber, so the row
		// gets a copy.
		a.Data = maps.Clone(ev.Data)
		if a.Data == nil {
			a.Data = map[string]string{}
		}
		a.Data["state"] = strings.TrimPrefix(string(ev.Type), changeSetEventPrefix)
		// The set's ops by type, when the event carries them.
		if raw := ev.Data["changeset_ops"]; raw != "" {
			ops := map[string]int{}
			if json.Unmarshal([]byte(raw), &ops) == nil {
				a.Counts = ops
			}
		}
	}
	return a
}

// changeSetEventPrefix marks the governed change-set events
// (knowledge.EventChangeSet*), the project feed's change_set kind.
const changeSetEventPrefix = "changeset."

// recipeChangeSummary is the workspace feed's line for a recipe change.
func recipeChangeSummary(counts map[string]int) string {
	var parts []string
	for _, k := range []struct{ key, noun string }{
		{"collections_added", "added %s"},
		{"collections_removed", "removed %s"},
		{"coordinates_changed", "moved %s"},
		{"targets_added", "added %s"},
		{"targets_removed", "removed %s"},
		{"settings_changed", "changed %s"},
	} {
		n := counts[k.key]
		if n == 0 {
			continue
		}
		unit := "collection"
		switch {
		case strings.HasPrefix(k.key, "targets"):
			unit = "language"
		case k.key == "settings_changed":
			unit = "setting"
		}
		parts = append(parts, fmt.Sprintf(k.noun, pluralCount(n, unit)))
	}
	if len(parts) == 0 {
		return "changed the project settings"
	}
	return strings.Join(parts, " · ")
}

// pilotSummary names the stream a change is tried on, when the event does. The
// event names the project by its id, which a reader cannot use.
func pilotSummary(verb string, data map[string]string) string {
	if stream := data["stream"]; stream != "" {
		return verb + " on " + stream
	}
	return verb
}

// flowFailedSummary is the feed line for a failed job: what could not be
// finished, by the job's kind, and the recorded reason. Only a translation
// job's item is a file's name; the other kinds carry a marker there.
func flowFailedSummary(data map[string]string) string {
	var s string
	switch data["job_kind"] {
	case "sync":
		s = "could not finish a push"
	case "ingest":
		s = "could not read a repository"
	case "project-check":
		s = "could not finish the checks of a project"
	case "model-sweep":
		s = "could not finish a model evaluation"
	case "translation":
		s = "could not finish a translation"
		if item := data["item"]; item != "" {
			s = "could not translate " + item
			if locale := data["target_locale"]; locale != "" {
				s += " into " + LanguageInSentence(locale)
			}
		}
	default:
		s = "could not finish a background job"
	}
	if reason := data["error"]; reason != "" {
		s += ": " + reason
	}
	return s
}

// pushSummary builds a compact, human-readable summary for a completed push.
//
// It prefers the structured counts the sync worker now emits
// ("files_count"/"blocks_count") and renders e.g. "pushed 474 files · 20,345
// blocks", so the activity feed never enumerates every pushed path. When those
// fields are absent (an older event shape), it falls back to counting the
// comma-joined "items" list rather than embedding it verbatim.
func pushSummary(data map[string]string) string {
	files := atoiOr(data["files_count"], -1)
	if files < 0 {
		// Legacy event: derive the file count from the joined item list.
		if items := data["items"]; items != "" {
			files = len(strings.Split(items, ","))
		} else {
			files = 0
		}
	}
	blocks := atoiOr(data["blocks_count"], -1)

	if files == 0 {
		return "pushed content"
	}

	s := "pushed " + pluralCount(files, "file")
	if blocks >= 0 {
		s += " · " + pluralCount(blocks, "block")
	}
	return s
}

// pluralCount renders a count with a thousands-separated number and a
// naively-pluralized noun, e.g. pluralCount(1, "file") == "1 file" and
// pluralCount(20345, "block") == "20,345 blocks".
func pluralCount(n int, noun string) string {
	unit := noun
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%s %s", groupThousands(n), unit)
}

// groupThousands formats a non-negative integer with comma thousands
// separators (e.g. 20345 -> "20,345").
func groupThousands(n int) string {
	s := strconv.Itoa(n)
	neg := ""
	if n < 0 {
		neg = "-"
		s = s[1:]
	}
	if len(s) <= 3 {
		return neg + s
	}
	var b strings.Builder
	pre := len(s) % 3
	if pre > 0 {
		b.WriteString(s[:pre])
	}
	for i := pre; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return neg + b.String()
}

// convergenceRunSummary is the feed line for a stream's convergence in one
// quiet period, worded as the phone's feed words it: what the runs drafted, or
// why the last one stopped. The actor stands before the line, so it starts with
// a verb. It counts the languages and never lists them; the event's data carries
// the list for a drill-down.
func convergenceRunSummary(data map[string]string) string {
	produced := atoiOr(data["produced_count"], 0)
	drafted := "drafted " + pluralCount(produced, "translation")
	if locales := atoiOr(data["locales_count"], 0); locales > 0 {
		drafted += " in " + pluralCount(locales, "language")
	}
	over := ""
	if runs := atoiOr(data["views"], 0); runs > 1 {
		over = ", over " + pluralCount(runs, "run")
	}

	switch data["state"] {
	case "failed":
		return "could not finish a run"
	case "canceled":
		return "canceled a run"
	case "parked":
		reason := data["stall_reason"]
		if reason == "first_import" && produced > 0 {
			return drafted + over // the run finished all of its own work
		}
		if stopped, ok := runStoppedSummaries[reason]; ok {
			return stopped
		}
		switch reason {
		case "checks_failing":
			if produced == 1 {
				return drafted + over + ", and it fails a check"
			}
			return drafted + over + ", and some fail a check"
		case "", "no_progress":
			if produced == 0 {
				return "has translations waiting for review"
			}
			return drafted + " for review" + over
		default:
			return "stopped before finishing"
		}
	default:
		if produced == 0 {
			return "had nothing to draft"
		}
		return drafted + over
	}
}

// runStoppedSummaries words why a run stopped on something other than review,
// by the run's stall reason.
var runStoppedSummaries = map[string]string{
	"needs_credits":     "stopped because the workspace is out of AI credits",
	"needs_ai_key":      "stopped because the workspace's AI provider rejected the request",
	"rate_limited":      "stopped because the AI provider is limiting requests",
	"quota_exceeded":    "stopped because the workspace reached its monthly AI usage limit",
	"provider_quota":    "stopped because the AI provider's quota ran out",
	"no_target_locales": "stopped because the project has no target languages",
	"needs_person":      "left some files for a person to translate",
	"ai_unavailable":    "stopped because the AI service is unavailable",
	"drive_panicked":    "stopped after repeated internal errors",
	"source_not_ready":  "is waiting for the source text to be reviewed",
	"first_import":      "left out the files of the first import",
}

// atoiOr parses s as an int, returning def when s is empty or invalid.
func atoiOr(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// qualityGateSummary is the feed line for a quality gate event: what Bowrain
// found in the language, by the gate the event names. An event that names no
// gate or no language says only whether a gate was met.
func qualityGateSummary(data map[string]string, met bool) string {
	gate := data["gate_name"]
	if gate == "" || data["locale"] == "" {
		if met {
			return "found a quality gate met"
		}
		return "found a quality gate not met"
	}
	language, in := LanguageName(data["locale"]), LanguageInSentence(data["locale"])
	if met {
		switch gate {
		case store.ShipGateNameTranslated:
			return "found all content translated into " + in
		case store.ShipGateNameChecks:
			return "found no " + language + " translation that fails a check"
		case store.ShipGateNameTerms:
			return "found every " + language + " translation checked for its terms"
		case store.ShipGateNameStale:
			return "found no " + language + " decision on source text that has changed"
		case store.ShipGateNameRejected:
			return "found no rejected " + language + " translation"
		default:
			return "found the " + gate + " gate met for " + in
		}
	}
	actual := atoiOr(data["actual"], 0)
	translations := pluralCount(actual, language+" translation")
	fail := " that fail a check"
	if actual == 1 {
		fail = " that fails a check"
	}
	switch {
	case gate == store.ShipGateNameTranslated && data["not_checked"] == "true":
		return "found nothing to translate into " + in
	case gate == store.ShipGateNameTranslated:
		return fmt.Sprintf("found %s of %s translated into %s",
			groupThousands(actual), pluralCount(atoiOr(data["required"], 0), "block"), in)
	case gate == store.ShipGateNameChecks:
		return "found " + translations + fail
	case gate == store.ShipGateNameTerms:
		return "found " + translations + " whose terms are not checked"
	case gate == store.ShipGateNameStale:
		return "found " + pluralCount(actual, language+" decision") + " on source text that has changed"
	case gate == store.ShipGateNameRejected:
		return "found " + pluralCount(actual, "rejected "+language+" translation")
	default:
		return "found the " + gate + " gate not met for " + in
	}
}

// qualityGateEntity identifies the gate an event is about, as gate:locale.
func qualityGateEntity(data map[string]string) string {
	if data["gate_name"] == "" || data["locale"] == "" {
		return ""
	}
	return data["gate_name"] + ":" + data["locale"]
}
