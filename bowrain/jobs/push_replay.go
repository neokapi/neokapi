package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	"github.com/neokapi/neokapi/bowrain/termspush"
	"github.com/neokapi/neokapi/core/venue"
)

// errPushAlreadyApplied rolls back a transition whose job an earlier run
// already applied (PushApplier.ClaimPushApply).
var errPushAlreadyApplied = errors.New("sync: this push job was already applied")

// pushApplyRecord is what one push job applied, stored in the transaction
// that applied it. A job redelivered after that transaction committed applies
// nothing again; it finishes from this record, publishing the same events and
// recording the same report as the run that applied it.
//
// Stored counts the blocks the apply wrote, and Unchanged the blocks the push
// carried that the venue already held as they arrived. Pruned counts the
// blocks removed because the declared tree no longer lists them.
type pushApplyRecord struct {
	Parts       venue.PushParts            `json:"parts"`
	Governance  venue.PushGovernance       `json:"governance"`
	Stored      int                        `json:"stored"`
	Items       []string                   `json:"items,omitempty"`
	Removed     int                        `json:"removed,omitempty"`
	Returned    int                        `json:"returned,omitempty"`
	Unchanged   int                        `json:"unchanged,omitempty"`
	Pruned      int                        `json:"pruned,omitempty"`
	Collections int                        `json:"collections,omitempty"`
	Undeclared  []string                   `json:"undeclared,omitempty"`
	TermsEvents []knowledge.MergeEvent     `json:"terms_events,omitempty"`
	Digest      *knowledge.ChangeSetDigest `json:"digest,omitempty"`
	SubmittedID string                     `json:"submitted_id,omitempty"`
	// Correlation is the id the push's block history and change log rows
	// carry, which the push.completed record names.
	Correlation string `json:"correlation,omitempty"`
	// ContextEvent is the data of the context change the push made
	// (contextEventData), empty when it made none.
	ContextEvent map[string]string `json:"context_event,omitempty"`
	// Settled reports that the push's answers took changes out of review
	// (storedLedger.Settled).
	Settled bool `json:"settled,omitempty"`
}

func newPushApplyRecord(parts venue.PushParts, outcome *pushOutcome, ctxResult *contextReconcileResult, terms *termspush.Result) pushApplyRecord {
	rec := pushApplyRecord{Parts: parts}
	if outcome != nil {
		rec.Governance = outcome.Governance
		rec.Stored = outcome.Stored
		rec.Items = outcome.ItemNames
		rec.Removed = len(outcome.Retired)
		rec.Returned = len(outcome.Returned)
		rec.Unchanged = outcome.Unchanged
		rec.Pruned = outcome.Pruned
	}
	if ctxResult != nil {
		rec.Collections = ctxResult.total()
		rec.Undeclared = ctxResult.Undeclared
	}
	if terms != nil {
		rec.TermsEvents = terms.Events
		rec.Digest = terms.Digest
		if terms.Submitted != nil {
			rec.SubmittedID = terms.Submitted.ID
		}
	}
	return rec
}

// changedBlocks reports whether the push wrote or pruned a block. A push whose
// blocks the venue already held as they arrived changed no content, so it
// leaves the diff cache as it is and announces nothing.
func (r pushApplyRecord) changedBlocks() bool { return r.Stored > 0 || r.Pruned > 0 || r.Returned > 0 }

// termsResult is the record's terminology part as Apply returned it, for the
// events publishPushParts sends.
func (r pushApplyRecord) termsResult() *termspush.Result {
	if len(r.TermsEvents) == 0 {
		return nil
	}
	res := &termspush.Result{Outcome: r.Parts.Terms, Events: r.TermsEvents, Digest: r.Digest}
	if r.SubmittedID != "" {
		res.Submitted = &knowledge.ChangeSet{ID: r.SubmittedID}
	}
	return res
}

// finishReplayedPush completes a push job an earlier run applied: it records
// the report the producer reads, marks the job completed, reclaims the staging
// blobs and publishes the events the push owes. Events are delivered at least
// once: a run that died after publishing them publishes them again here.
func finishReplayedPush(ctx context.Context, deps *WorkerDeps, job *TranslationJob, manifest *syncPushManifest, stream, manifestKey string, raw []byte) error {
	var rec pushApplyRecord
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &rec); err != nil {
			markJobFailed(ctx, deps, job.ID, "push apply record unreadable")
			return fmt.Errorf("read the push apply record: %w", err)
		}
	}
	emitLog(deps, job.StepID, "info", "This push was already applied; finishing it", nil)
	recordPushParts(ctx, deps, job.ID, rec.Parts)
	recordPushGovernance(ctx, deps, job.ID, rec.Governance)
	if (rec.changedBlocks() || rec.Removed > 0) && deps.SyncCache != nil {
		deps.SyncCache.InvalidateProject(ctx, job.ProjectID)
	}
	if err := deps.JobStore.UpdateJobStatus(ctx, job.ID, StatusCompleted, ""); err != nil {
		return fmt.Errorf("mark sync push job completed: %w", err)
	}
	workspaceID := ""
	if p, err := deps.ContentStore.GetProject(ctx, job.ProjectID); err == nil && p != nil {
		workspaceID = p.WorkspaceID
		reclaimPushBlobs(ctx, deps, job.ID, manifestKey, manifest.Chunks, projectChunkKeys(p))
	} else {
		slog.Warn("could not read the project of a replayed push; its chunk blobs are left to expire",
			"job_id", job.ID, "project_id", job.ProjectID, "error", err)
	}
	publishPushCompleted(deps, job.ProjectID, stream, job.PushID, manifest, rec)
	publishPushParts(deps, job.ProjectID, workspaceID, manifest.WorkspaceSlug, manifest.ActorID, rec)
	return nil
}

// projectChunkKeys returns the staging key of each chunk hash for a project
// (staging.ChunkKey), the key the push's grant and upload wrote the chunk to.
func projectChunkKeys(p *store.Project) func(hash string) string {
	return func(hash string) string { return staging.ChunkKey(p.WorkspaceID, p.ID, hash) }
}

// reclaimPushBlobs deletes the manifest and every chunk blob it referenced,
// at the chunk's staging key. A failed delete orphans a blob rather than
// losing content, so it warns.
func reclaimPushBlobs(ctx context.Context, deps *WorkerDeps, jobID, manifestKey string, chunks []syncChunkRef, chunkKey func(hash string) string) {
	if err := deps.BlobStore.Delete(ctx, manifestKey); err != nil {
		slog.Warn("could not delete sync push manifest blob",
			"job_id", jobID, "manifest_key", manifestKey, "error", err)
	}
	for _, chunkRef := range chunks {
		if err := deps.BlobStore.Delete(ctx, chunkKey(chunkRef.Hash)); err != nil {
			slog.Warn("could not delete sync push chunk blob",
				"job_id", jobID, "chunk_hash", chunkRef.Hash, "error", err)
		}
	}
}

// publishPushCompleted publishes EventPushCompleted for a push that wrote or
// pruned a block, or declared collections. A push that did neither and sent
// source approvals for review publishes EventPushSentForReview instead, so
// the feed still counts them. A push that did none of these publishes nothing.
//
// A push that lands only context (a recipe declaring a new collection, moving
// a point, renaming a channel) stores no blocks, and the consumers that care
// are exactly the ones a context change is for: the workspace context graph,
// and the channel-slug equivalence the workspace observes across its projects.
func publishPushCompleted(deps *WorkerDeps, projectID, stream, pushID string, manifest *syncPushManifest, rec pushApplyRecord) {
	if deps.EventBus == nil {
		return
	}
	if !rec.changedBlocks() && rec.Collections == 0 {
		if !manifest.Preview {
			publishPushSentForReview(deps, projectID, stream, pushID, manifest, rec)
		}
		return
	}
	// The full item list rides on "items" because downstream consumers
	// (per-locale automations in server/automation.go) fan out by item name.
	// The activity summary is built from the structured counts.
	data := map[string]string{
		"stream":       stream,
		"items":        strings.Join(rec.Items, ","),
		"items_sample": strings.Join(sampleItemNames(rec.Items, 3), ","),
		"files_count":  strconv.Itoa(len(rec.Items)),
		"blocks_count": strconv.Itoa(rec.Stored),
		// Files the source no longer has, which the push retired and
		// removed_items names, files that came back, and the collections the
		// recipe declared.
		"files_removed":     strconv.Itoa(rec.Removed),
		"removed_items":     strings.Join(rec.Parts.Retired, ","),
		"files_returned":    strconv.Itoa(rec.Returned),
		"collections_count": strconv.Itoa(rec.Collections),
		"push_id":           pushID,
		// Collections the recipe stopped declaring. Reported, never acted
		// on: the server keeps them and their content.
		"undeclared_collections": strings.Join(rec.Undeclared, ","),
		"workspace_slug":         manifest.WorkspaceSlug,
		// The id the push's change log rows carry, so the audit trail
		// names the content the push wrote.
		"correlation_id": rec.Correlation,
	}
	// The source approvals the push sent for review rather than applying.
	if n := proposedCount(rec.Governance); n > 0 {
		data["source_proposed"] = strconv.Itoa(n)
	}
	// A preview landed in an overlay: it goes out under its own type, which
	// the consumers that start AI drafts, automations and scans do not hear.
	typ := platev.EventPushCompleted
	if manifest.Preview {
		typ = platev.EventPreviewPushed
		data[platev.DataStreamKind] = platev.StreamKindOverlay
		if o := manifest.Origin; o != nil {
			data[platev.DataOverlayOriginKind] = o.Kind
			data[platev.DataOverlayOriginRef] = o.Ref
		}
	}
	deps.EventBus.Publish(platev.Event{
		Type:      typ,
		Source:    "sync-worker",
		ProjectID: projectID,
		Actor:     manifest.ActorID,
		Data:      manifest.tool().Stamp(data),
	})
}

// publishPushSentForReview publishes EventPushSentForReview for a push that
// changed no content and sent source approvals for review. It is a separate
// event because the consumers of EventPushCompleted start work on new
// content, and this push brought none.
func publishPushSentForReview(deps *WorkerDeps, projectID, stream, pushID string, manifest *syncPushManifest, rec pushApplyRecord) {
	n := proposedCount(rec.Governance)
	if n == 0 {
		return
	}
	deps.EventBus.Publish(platev.Event{
		Type:      platev.EventPushSentForReview,
		Source:    "sync-worker",
		ProjectID: projectID,
		Actor:     manifest.ActorID,
		Data: manifest.tool().Stamp(map[string]string{
			"stream":          stream,
			"push_id":         pushID,
			"workspace_slug":  manifest.WorkspaceSlug,
			"correlation_id":  rec.Correlation,
			"source_proposed": strconv.Itoa(n),
		}),
	})
}

// proposedCount is how many source approvals a push sent for review, over
// every language.
func proposedCount(g venue.PushGovernance) int {
	n := 0
	for _, p := range g.Proposed {
		n += p.Count
	}
	return n
}

// tool is the tool whose token made the push, the zero value for a person's
// push.
func (m *syncPushManifest) tool() platev.Tool {
	return platev.Tool{Name: m.ActorTool, TokenID: m.ActorTokenID}
}
