package jobs

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/analytics"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	blockwire "github.com/neokapi/neokapi/bowrain/store/blockstore"
	"github.com/neokapi/neokapi/bowrain/termspush"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/memory"
)

// syncPushManifest matches the JSON manifest written by HandleSyncPushCommit.
type syncPushManifest struct {
	UploadID  string          `json:"upload_id"`
	ProjectID string          `json:"project_id"`
	Stream    string          `json:"stream"`
	Chunks    []syncChunkRef  `json:"chunks"`
	Items     json.RawMessage `json:"items"`
	ActorID   string          `json:"actor_id"`
	// ActorName is the name the pusher is shown by, for the events the push
	// publishes. The commit handler set it from the signed-in caller.
	ActorName string `json:"actor_name"`
	// ActorTool and ActorTokenID name the tool and its token when a tool
	// token made the push; ActorID is then the member who issued it.
	ActorTool    string `json:"actor_tool"`
	ActorTokenID string `json:"actor_token_id"`
	// ActorClaim is the unclaimed project whose claim token made the push,
	// which names no member: ActorID is then empty.
	ActorClaim string `json:"actor_claim,omitempty"`
	// Principal is who committed the push and what they may do, as the
	// server resolved it for that request. The review gate judges what the
	// push stores by it.
	Principal *principal.Principal `json:"principal,omitempty"`
	// ActorReview is what the request that committed the push could review,
	// which the commit handler records and no client sets. Absent on a push
	// committed by a server older than the record.
	ActorReview   *PushReviewReach `json:"actor_review,omitempty"`
	WorkspaceSlug string           `json:"workspace_slug"`
	ConnectorID   string           `json:"connector_id"`
	// Contexts is the context content type: the collections the recipe
	// declares. It rides in the manifest so the structure lands in the same
	// transaction as the items stored into it (see worker_context.go).
	Contexts json.RawMessage `json:"contexts"`
	// Decisions is the decisions content type: the client's committed decision
	// record (core/state), upserted idempotently into the unit_decisions
	// ledger after the chunks are stored, so decisions arriving with the
	// content they judge can resolve their rows and project their status.
	Decisions json.RawMessage `json:"decisions"`
	// Writes are the edition writes the client sent beside its decisions
	// (venue.EditionWrite): for each translation its project holds, the
	// source it was made from and who wrote it. Recorded after the
	// decisions, in the same transaction.
	Writes json.RawMessage `json:"writes"`
	// ExpectedRef is the compare-and-swap assertion the client sent: the
	// governance components it last observed. The commit handler checks it too,
	// so a waiting client is told at once. But the handler answers before the
	// work is queued, and this is where the write actually happens, so the
	// assertion is re-made here against the state it is about to change.
	ExpectedRef ref.Ref `json:"expected_ref"`
	// BlockPropertyKeys is what the producer declared its readers record. It
	// scopes deletion: a property key outside this set was written by someone
	// this push knows nothing about, and survives it. See keepUndeclaredProperties.
	BlockPropertyKeys []string `json:"block_property_keys"`
	// Preview makes the push a preview (#4487): the content only, into an
	// overlay stream over main. The worker creates the overlay on the first
	// one, and the push publishes EventPreviewPushed, which nothing that
	// drafts with AI hears.
	Preview bool `json:"preview,omitempty"`
	// Origin is where a preview's overlay came from. The worker records it
	// on the overlay it creates.
	Origin *venue.OverlayOrigin `json:"origin,omitempty"`
	// Head is the commit a preview's content was built from, or "". The
	// worker clears the overlay's content head before the content lands
	// and records this once it has (store.Stream.Drafts).
	Head string `json:"head,omitempty"`
	// Scope is the set of paths this push is authoritative over: the recipe's
	// globs (with its exclusions negated), or the resolved paths of a scoped
	// push. Within it the declared tree is exactly what the project holds;
	// outside it nothing is touched. A push declaring no scope removes no
	// item: an older producer makes no claim about what is missing.
	Scope venue.Scope `json:"scope"`

	// Tree is what the producer read: per item, the block keys it holds now and
	// the content hash of each, in document order.
	//
	// It carries both halves of what a payload cannot say. The keys say which
	// blocks an item still has, so the rest can go. The content hashes say what
	// a document IS, so a file that moved is recognised as the same document
	// and keeps the approvals hanging off it rather than being read as one file
	// deleted and another created.
	Tree venue.Tree `json:"tree"`

	// WholeRecipe says the scope is the recipe's own rather than the paths of
	// a scoped push, so an item no pattern mentions is one the recipe leaves
	// out.
	WholeRecipe bool `json:"whole_recipe,omitempty"`

	// ContentModelEpoch is the content model this push wrote
	// (core/venue.ContentModelEpoch), recorded on the stream with its content.
	// 0 when the producer states none.
	ContentModelEpoch int `json:"content_model_epoch"`

	// Terms is the terminology part (host/venue/client.TermsEdits), applied
	// after the content inside the transition. TermsAuthor and
	// TermsOnBehalfOf are who the commit handler attributed the edits to.
	Terms           json.RawMessage `json:"terms"`
	TermsAuthor     string          `json:"terms_author"`
	TermsOnBehalfOf string          `json:"terms_on_behalf_of"`

	// ContextObjects are the context ledger objects the project did not hold,
	// stored inside the transition. The commit handler checked their reach and
	// set ContextKey (the key to bind, when the project was unbound) and
	// ContextOperations (how many operations the project did not hold).
	ContextObjects    []apiclient.ContextObjectWire `json:"context_objects"`
	ContextKey        string                        `json:"context_key"`
	ContextOperations int                           `json:"context_operations"`
}

type syncChunkRef struct {
	Index       int    `json:"index"`
	ContentType string `json:"content_type"`
	Hash        string `json:"hash"`
	RecordCount int    `json:"record_count"`
	ByteSize    int64  `json:"byte_size"`
}

// PushChunks returns the digests of the parts that the manifest of a push lists.
// It returns none for a file that is no manifest.
func PushChunks(manifest []byte) []string {
	var m struct {
		Chunks []syncChunkRef `json:"chunks"`
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		return nil
	}
	digests := make([]string, len(m.Chunks))
	for i, chunk := range m.Chunks {
		digests[i] = chunk.Hash
	}
	return digests
}

// markJobFailed records why a sync job failed, on the way to returning the
// error that actually stops it.
//
// The status write is best-effort: the caller is already returning the real
// error, and there is nothing useful to do if the store is also unreachable.
// It is still observed. A job left in-flight
// because this write failed looks, to anyone reading the job table, exactly
// like a job that is still running, so the failure is logged rather than
// discarded.
func markJobFailed(ctx context.Context, deps *WorkerDeps, jobID, reason string) {
	if err := deps.JobStore.UpdateJobStatus(ctx, jobID, StatusFailed, reason); err != nil {
		slog.Error("could not record sync job failure", "job_id", jobID, "reason", reason, "error", err)
	}
}

// pushFailure is why a push's transition failed, as `kapi push` shows it to
// the person who pushed. A kapi.yaml that another push changed first says
// what to do on its own, so it stands without the steps that led to it.
func pushFailure(err error) string {
	if ae, ok := errors.AsType[*contextop.AdmitError](err); ok && ae.Reason == contextop.RefusedStale {
		return ae.Error()
	}
	return err.Error()
}

// pushStream returns the stream a push lands on. It creates a stream the project
// does not have, as an overlay of the push's origin for a preview, and reads it
// back: a push beside this one may have created it first, with another kind.
func pushStream(ctx context.Context, cs store.ContentStore, bs store.StreamBranchStore, projectID, name string, manifest *syncPushManifest) (*store.Stream, error) {
	existing, err := cs.GetStream(ctx, projectID, name)
	if !errors.Is(err, sql.ErrNoRows) {
		return existing, err
	}
	created := &store.Stream{
		ProjectID: projectID,
		Name:      name,
		Parent:    "main",
	}
	if created.BaseCursor, err = cs.LatestCursor(ctx, projectID, "main"); err != nil {
		return nil, fmt.Errorf("read the cursor of main: %w", err)
	}
	if manifest.Preview {
		created.Kind = store.StreamKindOverlay
		if manifest.Origin != nil {
			created.SetOrigin(*manifest.Origin)
		}
	}
	createErr := bs.CreateStream(ctx, created)
	existing, err = cs.GetStream(ctx, projectID, name)
	if err != nil {
		return nil, errors.Join(createErr, err)
	}
	return existing, nil
}

// processSyncPushJob handles the sync protocol push (Bowrain AD-009).
// It reads the manifest, downloads chunks, deserializes protobuf,
// and stores content via the full model.
func processSyncPushJob(ctx context.Context, deps *WorkerDeps, job *TranslationJob, epoch int64) error {
	// A push of a large file is applied in one transaction that can outlast the
	// stale-job sweeper's threshold. Renewing the hold keeps the sweeper from
	// handing the job to a second worker, which would wait for the first, and
	// from marking it failed while it runs.
	stopHeartbeat := startLeaseHeartbeatEvery(ctx, deps.JobStore, job.ID, epoch, cmp.Or(deps.HeartbeatInterval, jobHeartbeatInterval))
	defer stopHeartbeat()

	manifestKey := job.Model
	projectID := job.ProjectID
	pushID := job.PushID

	if deps.BlobStore == nil {
		markJobFailed(ctx, deps, job.ID, "blob store not configured")
		return errors.New("blob store not configured")
	}

	emitLog(deps, job.StepID, "info", "Processing sync push",
		map[string]string{"project": projectID, "push_id": pushID})

	// 1. Download and parse manifest.
	reader, err := deps.BlobStore.Download(ctx, manifestKey)
	if err != nil {
		markJobFailed(ctx, deps, job.ID, "manifest download failed")
		return fmt.Errorf("download manifest: %w", err)
	}
	manifestData, err := io.ReadAll(reader)
	reader.Close()
	if err != nil {
		markJobFailed(ctx, deps, job.ID, "manifest read failed")
		return fmt.Errorf("read manifest: %w", err)
	}

	var manifest syncPushManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		markJobFailed(ctx, deps, job.ID, "invalid manifest")
		return fmt.Errorf("parse manifest: %w", err)
	}
	// What a tool's push stores and records names the tool, on behalf of
	// manifest.ActorID.
	ctx = platev.WithTool(ctx, manifest.tool())
	// What a claim token's push stores names the claim, never nobody.
	ctx = withClaim(ctx, manifest.ActorClaim)
	// The push is judged by the principal the server resolved for the request
	// that committed it, never by one worked out again here from the role.
	if p := manifest.Principal; p != nil && p.UserID != "" && p.UserID == manifest.ActorID {
		ctx = principal.WithContext(ctx, *p)
	}
	// The decisions this push records in the content memory's history name
	// the pushing user as their recorder.
	ctx = memory.WithRecorder(ctx, manifest.ActorID)

	stream := manifest.Stream
	if stream == "" {
		stream = "main"
	}
	if store.ReservedStream(stream) {
		markJobFailed(ctx, deps, job.ID, store.ErrReservedStream.Error())
		return store.ErrReservedStream
	}

	// A job redelivered after its transaction committed (the completion write
	// failed, or the worker died) applies nothing again: it finishes from what
	// the committed run recorded.
	if applier, ok := deps.ContentStore.(store.PushApplyStore); ok {
		raw, applied, err := applier.PushApplied(ctx, job.ID)
		if err != nil {
			markJobFailed(ctx, deps, job.ID, "push apply marker unreadable")
			return err
		}
		if applied {
			return finishReplayedPush(ctx, deps, job, &manifest, stream, manifestKey, raw)
		}
	}

	// A stream keeps the kind it was made with. The commit handler refused a
	// mismatch already; this refuses the one a push committed beside it could
	// have made since. A stream that cannot be read is judged on the next run,
	// and nothing is written before it.
	bs, canBranch := deps.ContentStore.(store.StreamBranchStore)
	if manifest.Preview && (!canBranch || stream == "main") {
		markJobFailed(ctx, deps, job.ID, "a preview push needs an overlay stream, which this server cannot make here")
		return fmt.Errorf("preview push to %q: no overlay stream", stream)
	}
	if canBranch && stream != "main" {
		existing, err := pushStream(ctx, deps.ContentStore, bs, projectID, stream, &manifest)
		if err != nil {
			return retryOrFail(ctx, deps, job, epoch, fmt.Sprintf("stream %q could not be read; push again", stream),
				fmt.Errorf("push to %q: %w", stream, err))
		}
		if existing.IsOverlay() != manifest.Preview {
			reason := fmt.Sprintf("stream %q is a branch stream, and a preview push lands only in an overlay", stream)
			if existing.IsOverlay() {
				reason = fmt.Sprintf("stream %q is an overlay, which takes only a preview push", stream)
			}
			markJobFailed(ctx, deps, job.ID, reason)
			return errors.New(reason)
		}
		// A create that lost a race to a preview of another origin made that
		// origin's overlay, which this preview may not write.
		if manifest.Preview && manifest.Origin != nil && existing.Origin() != *manifest.Origin {
			reason := fmt.Sprintf("stream %q is the overlay of %s, and this preview is for %s", stream, existing.Origin(), *manifest.Origin)
			markJobFailed(ctx, deps, job.ID, reason)
			return errors.New(reason)
		}
	}

	// Parse item metadata. This carries each item's format, block index,
	// preview and collection, so parsing it as far as the first bad byte and
	// carrying on would store the items with default metadata and nothing to
	// say the rest was ever there. Fail the push instead.
	var itemMetas []pb.SyncItemMeta
	if len(manifest.Items) > 0 {
		if err := json.Unmarshal(manifest.Items, &itemMetas); err != nil {
			markJobFailed(ctx, deps, job.ID, "invalid item metadata")
			return fmt.Errorf("parse manifest item metadata: %w", err)
		}
	}
	itemMetaMap := map[string]*pb.SyncItemMeta{}
	for i := range itemMetas {
		itemMetaMap[itemMetas[i].Name] = &itemMetas[i]
	}

	// Read the project once. Its source language is the language every source
	// revision this push stores and judges is taken under: the governance below
	// tells a withdrawal of an approval from an edit by comparing them. It also
	// seeds the content memory, and its workspace is the brand hub the context
	// reconcile binds voices in. A push to a project that cannot be read is
	// refused, so no withdrawal goes unjudged.
	projectRow, err := deps.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		markJobFailed(ctx, deps, job.ID, "project could not be read")
		return fmt.Errorf("read project %s: %w", projectID, err)
	}
	chunkKey := projectChunkKeys(projectRow)

	// The context content type reconciles inside the transition below, and
	// before the chunks are stored within it. The collections are the
	// structure the items are stored into. An item naming a collection that
	// has not been created yet would fall to the project's default collection
	// and be governed by it until the next push binds it again. See the
	// binding in processBlockChunk.
	contextEntries, err := parseContextEntries(manifest.Contexts)
	if err != nil {
		markJobFailed(ctx, deps, job.ID, "invalid context entries")
		return err
	}
	workspaceID := projectRow.WorkspaceID
	if len(contextEntries) > 0 {
		if err := assertContextRef(ctx, deps, projectID, stream, manifest.ExpectedRef); err != nil {
			markJobFailed(ctx, deps, job.ID, err.Error())
			return err
		}
	}

	// Resolve the project content memory (optional) and source language once, so
	// the decisions this push carries can promote the wording they approve into
	// the memory once they commit. The push's own targets are not admitted: a
	// decision is the only door in. A missing content memory or source language
	// disables promotion, and is never an error on the push path.
	var seedMemory memory.Store
	var sourceLocale model.LocaleID
	if deps.MemoryResolver != nil {
		if tm, terr := deps.MemoryResolver.GetMemory(workspaceID); terr == nil {
			seedMemory = tm
		}
		sourceLocale = projectRow.DefaultSourceLanguage
	}

	// A pattern the push read no file under removes nothing. This reads the
	// whole declared tree, so it runs before a preview narrows the tree to what
	// differs from main.
	manifest.Scope = manifest.Scope.Enumerated(manifest.Tree)

	// 2. Stage every chunk. Nothing is written here: the chunks are
	// downloaded, verified against the hashes the manifest promised, decoded,
	// and checked against the state the push started from.
	// A preview writes only what differs from main into its overlay
	// (worker_sync_overlay.go).
	var overlay *overlayChange
	if manifest.Preview {
		if err := clearContentHead(ctx, deps, projectID, stream); err != nil {
			markJobFailed(ctx, deps, job.ID, "the overlay's content head could not be cleared")
			return fmt.Errorf("preview push to %q: %w", stream, err)
		}
		overlay, err = overlayDifferences(ctx, deps, projectID, stream, &manifest)
		if err != nil {
			markJobFailed(ctx, deps, job.ID, "the overlay could not be compared with main")
			return fmt.Errorf("preview push to %q: %w", stream, err)
		}
	}

	staged, translations, err := stagePush(ctx, deps, job, &manifest, projectID, stream, itemMetaMap, chunkKey)
	if err != nil {
		return err
	}
	if overlay != nil {
		staged = overlay.keep(staged)
	}

	// Which document each declared entry IS, resolved against what the project
	// holds now. It reads pre-push state alongside the staging checks, and the
	// transition acts on it.
	plan, err := planIdentity(ctx, deps, projectID, stream, manifest.Scope, manifest.Tree)
	if err != nil {
		markJobFailed(ctx, deps, job.ID, err.Error())
		return err
	}

	// Reject malformed decisions rather than discard authored state. An empty
	// decoded payload, including JSON null, does not assert or update the
	// decision component.
	var decisions []venue.UnitDecision
	if len(manifest.Decisions) > 0 {
		if err := json.Unmarshal(manifest.Decisions, &decisions); err != nil {
			markJobFailed(ctx, deps, job.ID, "invalid decisions payload")
			return fmt.Errorf("parse manifest decisions: %w", err)
		}
		if err := canonicalDecisionVariants(decisions); err != nil {
			markJobFailed(ctx, deps, job.ID, "invalid decisions payload")
			return fmt.Errorf("parse manifest decisions: %w", err)
		}
		decisions = standingDecisions(decisions)
	}

	var termsEdits *apiclient.TermsEdits
	if len(manifest.Terms) > 0 && string(manifest.Terms) != "null" {
		termsEdits = &apiclient.TermsEdits{}
		if err := json.Unmarshal(manifest.Terms, termsEdits); err != nil {
			markJobFailed(ctx, deps, job.ID, "invalid terms payload")
			return fmt.Errorf("parse manifest terms: %w", err)
		}
	}
	ledger := pushLedger{
		Objects:    manifest.ContextObjects,
		Key:        manifest.ContextKey,
		Operations: manifest.ContextOperations,
	}

	var writes []venue.EditionWrite
	if len(manifest.Writes) > 0 {
		if err := json.Unmarshal(manifest.Writes, &writes); err != nil {
			markJobFailed(ctx, deps, job.ID, "invalid edition writes payload")
			return fmt.Errorf("parse manifest edition writes: %w", err)
		}
		canonicalWriteVariants(writes)
	}
	// A preview carries content only. The commit refuses one that carries
	// decisions or writes; the worker refuses it again, so no decision record
	// a client names, decider included, reaches an overlay through a push.
	// Main's translations stand under an overlay, so a preview brings none.
	if manifest.Preview && (len(decisions) > 0 || len(writes) > 0 || len(translations) > 0) {
		markJobFailed(ctx, deps, job.ID, "a preview push contains content only")
		return fmt.Errorf("preview push to %q contains decisions, writes or translations", stream)
	}

	// The platform is authoritative for review governance. The workspace
	// policy and the pusher's review permission for each language the push
	// names are looked up here, before the transition opens. The rest of what
	// the gate needs is read in the transition, once the push has moved and
	// returned its files (pushGovernor.judge).
	gov := preparePushGovernor(ctx, deps, projectID, workspaceID, projectRow.DefaultSourceLanguage, manifest.ActorID, manifest.ActorReview, staged, decisions, languagesOf(translations))

	// 3. Apply the whole transition on one transaction. Blocks, items, the
	// prune and the decisions ledger land together or not at all; a worker that
	// dies partway leaves the project exactly as the push found it.
	applier, ok := deps.ContentStore.(store.PushApplyStore)
	if !ok {
		err := errors.New("sync: this content store cannot apply a push atomically")
		markJobFailed(ctx, deps, job.ID, err.Error())
		return err
	}
	// The proposed source approvals this push's source writes lapse, for the
	// audit trail once the transition has committed.
	lapses := &store.SourceApprovalLapses{Writer: manifest.ActorID}
	ctx = store.WithSourceApprovalLapses(ctx, lapses)
	var outcome *pushOutcome
	var contextResult *contextReconcileResult
	var parts venue.PushParts
	var termsResult *termspush.Result
	// correlation is the id the push's change log rows carry.
	var correlation string
	// contextEvent is the data of the context change the ledger part made, and
	// answered is storedLedger.Answered.
	var contextEvent map[string]string
	var answered bool
	apply := func(st PushStores) error {
		tx := st.Content
		claimed, cerr := tx.ClaimPushApply(ctx, job.ID)
		if cerr != nil {
			return cerr
		}
		if !claimed {
			return errPushAlreadyApplied
		}
		// The stream's lock first: a voice profile the push carries takes the
		// workspace's context lock below, before the content's writes would
		// take the stream's.
		if err := tx.HoldStream(ctx, projectID, stream); err != nil {
			return err
		}
		// Collections first, and on this transaction: an item naming a
		// collection that does not exist yet falls to the project's default
		// collection, and a reconcile that outlived a failed push would leave
		// the project governed by a declaration that never landed.
		var rerr error
		voiceLedger := newPushVoiceLedger(ctx, deps, tx, projectID, manifest.ActorID, ledger)
		voiceLedger.bindProjection(st, workspaceID)
		contextResult, rerr = reconcileContext(ctx, tx, st.Voice,
			projectID, stream, workspaceID, manifest.ActorID,
			voiceLedger, contextEntries)
		if rerr != nil {
			return rerr
		}
		var aerr error
		outcome, aerr = applyStagedPush(ctx, tx, deps, job, projectID, stream,
			staged, translations, plan, manifest.Tree, decisions, writes, manifest.ExpectedRef, gov)
		if aerr != nil {
			return aerr
		}
		// The context ledger and the terminology after the content, on the
		// same transaction: either failing rolls the content back with it.
		stored, aerr := applyPushLedger(ctx, tx, projectID, manifest.ActorID, deps.People, deps.Others, ledger)
		if aerr != nil {
			return fmt.Errorf("context ledger: %w", aerr)
		}
		parts.Ledger = stored.Outcome
		contextEvent, answered = contextEventData(ctx, stored.Change, manifest.WorkspaceSlug, manifest.ActorName), stored.Answered
		// The project's governance document and recipe settings follow the
		// head of its governance writes, on the same transaction.
		if aerr = gov.materializeGovernance(ctx, tx, projectID, workspaceID, ledger); aerr != nil {
			return fmt.Errorf("governance: %w", aerr)
		}
		// What of the project's log waits for this pusher's review travels in
		// the change-set the push proposes.
		var release func(context.Context) (*knowledge.LogReleasePayload, error)
		if !ledger.empty() {
			release = func(ctx context.Context) (*knowledge.LogReleasePayload, error) {
				return pushRelease(ctx, tx, projectID, manifest.ActorID)
			}
		}
		termsResult, aerr = applyPushTerms(ctx, st, workspaceID, projectID, stream, pushTerms{
			Edits: termsEdits, Author: cmp.Or(manifest.TermsAuthor, manifest.ActorID), OnBehalfOf: manifest.TermsOnBehalfOf, Actor: manifest.ActorID,
			Carried: stored.Carried, Release: release, Ledger: !ledger.empty(),
		})
		if aerr != nil {
			return fmt.Errorf("terms: %w", aerr)
		}
		if termsResult != nil {
			parts.Terms = termsResult.Outcome
		}
		// The voice operations the push carried reach the workspace's voice
		// profiles through the review gate, on the same transaction.
		if !ledger.empty() {
			if err := voiceLedger.materialize(ctx); err != nil {
				return fmt.Errorf("voice: %w", err)
			}
		}
		parts.VoiceLeft = contextResult.VoiceLeft
		parts.Retired, parts.Returned = outcome.Retired, outcome.Returned
		parts.Merges = outcome.Merges
		parts.Translations = outcome.Translations
		if manifest.WholeRecipe {
			parts.Outside = plan.Outside
		}
		// The audit trail of what the push decided, on the same transaction,
		// so it commits with the push.
		if pc, ok := tx.(pushCorrelation); ok {
			correlation = pc.CorrelationID()
		}
		applied := newPushApplyRecord(parts, outcome, contextResult, termsResult)
		applied.Correlation, applied.ContextEvent, applied.Answered = correlation, contextEvent, answered
		gov.retired = retiredEvents(projectID, manifest.ActorID, pushID, manifest.WorkspaceSlug, correlation,
			outcome.Retired, !applied.changedBlocks() && applied.Collections == 0)
		if err := gov.stageAudit(ctx, tx, deps, projectID, stream, lapses); err != nil {
			return err
		}
		record, merr := json.Marshal(applied)
		if merr != nil {
			return fmt.Errorf("record the push apply: %w", merr)
		}
		// With the content and never before it: a push that is not applied
		// must not close a stream to producers whose content it never held.
		if err := tx.RaiseContentModel(ctx, projectID, stream, manifest.ContentModelEpoch); err != nil {
			return err
		}
		return tx.RecordPushApply(ctx, job.ID, record)
	}

	transition := func() error {
		if deps.PushTransition != nil {
			return deps.PushTransition(ctx, apply)
		}
		return applier.ApplyPush(ctx, func(tx store.PushApplier) error {
			// No shared-pool transition: the voice store cannot join this
			// transaction. It is read, so collections still bind the profile
			// they name, and a voice write is refused rather than made through
			// the pool while this transaction holds its locks. Content,
			// collections and the context ledger still land together;
			// terminology edits are refused for the same reason.
			var voice coreprofile.Store
			if deps.VoiceStore != nil {
				voice = readOnlyVoice{deps.VoiceStore}
			}
			return apply(PushStores{Content: tx, Voice: voice})
		})
	}
	aerr := transition()
	if errors.Is(aerr, errPushAlreadyApplied) {
		// Another run of this job committed between the marker read above and
		// this transaction. Finish from its record.
		raw, _, rerr := applier.PushApplied(ctx, job.ID)
		if rerr != nil {
			markJobFailed(ctx, deps, job.ID, "push apply marker unreadable")
			return rerr
		}
		return finishReplayedPush(ctx, deps, job, &manifest, stream, manifestKey, raw)
	}
	if aerr != nil {
		markJobFailed(ctx, deps, job.ID, pushFailure(aerr))
		return aerr
	}
	recordPushParts(ctx, deps, job.ID, parts)
	refreshStatistics(ctx, deps.ContentStore, projectID, outcome.Stored)
	// The point each file sits at, resolved under the governance document
	// the stream holds now, for the project map. Derived rows: a failure
	// leaves the map resolving each file's point when asked.
	if cerr := blockwire.RefreshItemCoordinates(ctx, deps.ContentStore, projectID, stream); cerr != nil {
		slog.Warn("sync: record where each file sits", "project_id", projectID, "stream", stream, "error", cerr)
	}
	if parts.Ledger != nil {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Stored %d context ledger object(s) with %d new operation(s)",
				parts.Ledger.Objects, parts.Ledger.Operations), nil)
	}
	if !parts.Terms.Empty() {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Terminology: %d concept(s) and %d relation(s) applied, %d operation(s) proposed",
				parts.Terms.ConceptsApplied, parts.Terms.RelationsApplied, parts.Terms.ConceptsProposed), nil)
	}
	if contextResult.total() > 0 {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Reconciled %d collection(s): %d created, %d updated, %d claimed, %d unchanged",
				contextResult.total(), len(contextResult.Created), len(contextResult.Updated),
				len(contextResult.Claimed), len(contextResult.Unchanged)),
			nil)
	}
	totalStored := outcome.Stored
	allItemNames := outcome.ItemNames
	if outcome.Decisions > 0 {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Recorded %d decision(s) in the ledger", outcome.Decisions), nil)
	}
	if outcome.Writes > 0 {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Recorded how %d translation(s) were written", outcome.Writes), nil)
	}

	// What the review gate refused, said in every place it has to be said:
	// the venue's log, the audit trail, the push's own run log, and the job
	// row the producer reads back through the status endpoint.
	gov.logRefusals(ctx, projectID, stream)
	gov.emitAudit(ctx, deps, projectID, stream)
	gov.recordSoDViolations(deps, projectID)
	gov.recordSelfReviews(deps, projectID)
	gov.emitProposals(ctx, deps, projectID, stream, lapses)
	if summary := gov.summary(); summary != "" {
		emitLog(deps, job.StepID, "info", summary, nil)
	}
	recordPushGovernance(ctx, deps, job.ID, outcome.Governance)
	if outcome.Renamed > 0 {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Followed %d file(s) to a new path, keeping their translations and approvals", outcome.Renamed), nil)
	}
	if len(outcome.Retired) > 0 {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Removed %d file(s) the source no longer has, keeping their translations: %s",
				len(outcome.Retired), strings.Join(outcome.Retired, ", ")), nil)
	}
	if len(outcome.Returned) > 0 {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Brought back %d file(s) with their translations: %s",
				len(outcome.Returned), strings.Join(outcome.Returned, ", ")), nil)
	}
	if t := outcome.Translations; !t.Empty() {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Stored %d translation(s) the project's files already had and %d correction(s) made in them; %d correction(s) not taken; %d refused",
				venue.CountTranslations(t.Taken), venue.CountTranslations(t.Corrected), venue.CountTranslations(t.Kept), venue.CountTranslations(t.Refused)), nil)
	}
	if summary := mergeSummary(outcome.Merges); summary != "" {
		emitLog(deps, job.StepID, "info", summary, nil)
	}

	// The corpus follows the decisions, once they have committed: approvals
	// promote their wording into the content memory, rejections evict it. The
	// content memory is a different store, so it cannot join the transition,
	// and it runs after it. It takes the decisions the ledger took
	// (vetDecisions): a verdict the review gate refused is a basis there and
	// moves no wording, and an accepted one names the pusher, never a decider
	// the payload claims. A decision the ledger already held passes the gate,
	// so a push that re-sends it heals a memory reset apart from the ledger.
	vetted := outcome.vetted
	pm, promotable := seedMemory.(PromotionMemory)
	if len(vetted) > 0 && seedMemory != nil && !promotable {
		slog.WarnContext(ctx, "memory promotion skipped: the workspace memory cannot record an approval as one writer among others",
			"project", projectID)
	}
	if len(vetted) > 0 && promotable {
		if promotedN, evictedN := PromoteDecisionsToMemory(ctx, deps.ContentStore, pm,
			projectID, stream, sourceLocale, vetted, RecordHistoryFor(func(d venue.UnitDecision) bool {
				return outcome.newVerdicts[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}]
			})); promotedN+evictedN > 0 {
			emitLog(deps, job.StepID, "info",
				fmt.Sprintf("Content memory followed the decisions: %d promoted, %d evicted", promotedN, evictedN), nil)
		}
	}

	// The stored content just diverged from whatever the diff cache holds, so
	// drop the project's cached hashes before the job reads as done. Skipping
	// this is not a staleness nicety: the next push inside the cache TTL is
	// diffed against pre-apply hashes, concludes its changed blocks are already
	// on the server, and silently uploads nothing.
	if outcome.changedHeld() && deps.SyncCache != nil {
		deps.SyncCache.InvalidateProject(ctx, projectID)
	}

	// Auto-set project default stream. Convenience, not correctness: the
	// content is already stored, and the next push will try again. A
	// context-only push counts: it landed this project's collections on this
	// stream, which is exactly what the field names.
	if totalStored+outcome.Unchanged > 0 || contextResult.total() > 0 {
		_, _, err := deps.ContentStore.EditProject(ctx, projectID, func(proj *store.Project) (bool, error) {
			if proj.DefaultStream != "" {
				return false, nil
			}
			proj.DefaultStream = stream
			return true, nil
		})
		if err != nil {
			slog.WarnContext(ctx, "could not set project default stream", "project_id", projectID, "stream", stream, "error", err)
		}
	}

	// Mark completed. The content is stored either way, but a job whose
	// completion never lands stays in-flight forever and is indistinguishable
	// from one still running, so this one the caller does hear about.
	if err := deps.JobStore.UpdateJobStatus(ctx, job.ID, StatusCompleted, ""); err != nil {
		return fmt.Errorf("mark sync push job completed: %w", err)
	}

	// Reclaim the manifest and every chunk blob it referenced. Ingested content
	// now lives in the store, so the staging blobs are spent; without this sweep
	// they are never reclaimed (only the manifest was, before), and an
	// authenticated client grows blob storage without bound at 2 MiB/chunk. A
	// failed delete orphans a blob rather than losing content, so it warns
	// rather than failing the job. The bucket-lifecycle backstop (a TTL rule on
	// the staging prefix) lives in bowrain-infra.
	reclaimPushBlobs(ctx, deps, job.ID, manifestKey, manifest.Chunks, chunkKey)

	if overlay != nil {
		if err := recordOverlay(ctx, deps, projectID, stream, overlay.Removed, manifest.Head, time.Now()); err != nil {
			slog.Warn("sync push: recording the overlay's removals failed; the next preview records them",
				"project_id", projectID, "stream", stream, "error", err)
		}
	}

	completed := newPushApplyRecord(parts, outcome, contextResult, termsResult)
	completed.Correlation, completed.ContextEvent, completed.Answered = correlation, contextEvent, answered
	publishPushCompleted(deps, projectID, stream, pushID, &manifest, completed)

	// What the terminology and ledger parts changed, now that the push has
	// committed.
	publishPushParts(deps, projectID, workspaceID, manifest.WorkspaceSlug, manifest.ActorID, completed)

	// The collections this push added or moved, as one recipe change with
	// the coordinates before and after.
	if len(contextResult.Changes) > 0 && deps.EventBus != nil {
		deps.EventBus.Publish(platev.Event{
			Type:      platev.EventRecipeChanged,
			Source:    "sync-worker",
			ProjectID: projectID,
			Actor:     manifest.ActorID,
			Data: manifest.tool().Stamp(platev.RecipeChange{
				WorkspaceSlug: manifest.WorkspaceSlug,
				Source:        "push",
				Stream:        stream,
				Collections:   contextResult.Changes,
			}.Data()),
		})
	}

	// Fire-and-forget analytics after the push succeeded (epic 018 workstream
	// D). Counts are bucketed; item names and content never leave the server.
	if deps.Tracker != nil {
		props := analytics.Props("", projectID)
		props["item_count"] = len(allItemNames)
		props["block_count_bucket"] = analytics.CountBucket(totalStored)
		trackPushed(ctx, deps.Tracker, manifest.ActorID, props)
	}

	emitLog(deps, job.StepID, "info",
		fmt.Sprintf("Sync push completed: %d blocks written across %d items, %d unchanged",
			totalStored, len(allItemNames), outcome.Unchanged),
		nil)

	return nil
}

// trackPushed captures content_pushed. A push of a person, from an app or with
// a token of theirs, is an event of that person, and one without a person, such
// as a push with a claim token, is an event of the server.
func trackPushed(ctx context.Context, t EventTracker, personID string, props map[string]any) {
	if personID == "" {
		t.CaptureEvent("server", analytics.EventContentPushed, props)
		return
	}
	t.CapturePersonEvent(ctx, personID, analytics.EventContentPushed, props)
}

// sampleItemNames returns at most n item names, for a compact preview stored
// on the push activity (e.g. the first few files) without carrying the whole
// list into the human-facing summary.
func sampleItemNames(names []string, n int) []string {
	if len(names) <= n {
		return names
	}
	return names[:n]
}

// itemSourcePath is the file an item's content was lifted out of, when every
// block it holds agrees on one.
//
// Most items are their own source: a Markdown page's name is the page. The
// exception is a generated catalog. A KBF bundle extracted from `App.tsx` is
// stored as `…/App.kbf.json`, and that name is the item's identity: the
// recipe's glob claimed it, a push addresses it, the target file is keyed by
// it.
//
// The source is on the blocks. A reader that lifts content out of a source
// file records that file on every block it produces. Reading it here lets a
// surface show the item as its source with nothing renamed and no document
// fetched.
//
// Disagreement records nothing. A bundle holding two source files has no
// single source, and naming it after whichever block sorted first would be a
// guess.
func itemSourcePath(blocks []*model.Block) string {
	src := ""
	for _, b := range blocks {
		if b == nil {
			continue
		}
		file := b.Properties["file"]
		if file == "" {
			continue
		}
		if src == "" {
			src = file
			continue
		}
		if src != file {
			return ""
		}
	}
	return src
}

// pruneDeclaredItems removes, from each item this push described, the blocks the
// source no longer has.
//
// A push carries what CHANGED, and a deleted paragraph or a removed `t()` call
// stops being sent. A store that only upserts what arrives would keep the
// block for good. The producer declares what each item it read now holds
// (core/venue.ItemBlockKeys), and the rest is removed here.
//
// An item absent from the declaration was not read by this push (a scoped
// `kapi push <path>`, an older producer that sends no declaration) and is left
// as it is. An item present with an empty set IS an answer: its last string
// was deleted.
//
// A failure here fails the push. The blocks this push carried and the blocks
// it removed are one statement about what the source now holds, and they land
// together. The client retries and declares the same thing again.
func pruneDeclaredItems(
	ctx context.Context,
	tx store.PushApplier,
	deps *WorkerDeps,
	job *TranslationJob,
	projectID, stream string,
	itemBlocks map[string][]string,
) (int, error) {
	if len(itemBlocks) == 0 {
		return 0, nil
	}
	names := make([]string, 0, len(itemBlocks))
	for itemName := range itemBlocks {
		if itemName != "" {
			names = append(names, itemName)
		}
	}
	sort.Strings(names)

	pruned, items := 0, 0
	for _, itemName := range names {
		n, err := tx.PruneItemBlocks(ctx, projectID, stream, itemName, itemBlocks[itemName])
		if err != nil {
			return 0, fmt.Errorf("prune item %s of the blocks its source no longer has: %w", itemName, err)
		}
		if n > 0 {
			pruned += n
			items++
		}
	}
	if pruned > 0 {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Removed %d block(s) across %d item(s) the source no longer has", pruned, items), nil)
	}
	return pruned, nil
}

// keepUndeclaredProperties preserves stored properties that a push does not
// declare. Different client versions may emit different property sets.
//
// The push declares reader-produced keys through core/venue.BlockPropertyKeys,
// computed over all read blocks. A missing value for a declared key deletes the
// stored property; an undeclared key is preserved. With no declared keys, the
// push only adds or updates properties.
//
// rows are the item's stored rows as the push's transaction reads them, once
// every file has moved and returned (checkStoredRows), so a row the push
// brings back keeps its properties too.
//
// Derived locators are excluded because preserving an old location could point
// to content the current reader no longer identifies. The venue's own stamps
// are excluded too: the store hashes the block's properties, and a stamp the
// producer never had would make the stored hash differ from the producer's on
// every later push.
func keepUndeclaredProperties(rows []*venue.StoredBlock, arriving []*model.Block, declared []string) {
	authoritative := map[string]bool{}
	for _, key := range declared {
		authoritative[key] = true
	}
	// The keys the payload carries are authoritative whatever was declared: a
	// block that arrived with a property plainly knows about it.
	for _, b := range arriving {
		for key := range b.Properties {
			authoritative[key] = true
		}
	}

	// Joined both ways, like the expected-hash check (checkExpectedHashes): a
	// block that came out of this store names its row directly, and one read
	// from a local file carries the key the store files as source_id.
	byRowID := map[string]*venue.StoredBlock{}
	byKey := map[string]*venue.StoredBlock{}
	for _, row := range rows {
		byRowID[row.ID] = row
		if row.SourceID != "" {
			byKey[row.SourceID] = row
		}
	}

	for _, b := range arriving {
		row, found := byRowID[b.ID]
		if !found {
			row, found = byKey[convergence.BlockKey(b)]
		}
		if !found || row.Block == nil {
			continue
		}
		for key, value := range row.Block.Properties {
			if authoritative[key] || model.IsAdvisoryProperty(key) || store.VenueOwnedProperty(key) {
				continue
			}
			if b.Properties == nil {
				b.Properties = map[string]string{}
			}
			b.Properties[key] = value
		}
	}
}

// largePush is how many written blocks make the statistics of the database too
// old to plan the reads that follow the push. The database takes them by itself
// within a few minutes, and a read of a smaller project does not need them.
const largePush = 2000

// refreshStatistics takes the statistics of the database anew after a push that
// wrote many blocks, before anything reads what it wrote.
func refreshStatistics(ctx context.Context, cs store.ContentStore, projectID string, written int) {
	st, ok := store.Capability[store.StatisticsStore](cs)
	if !ok || written < largePush {
		return
	}
	if err := st.RefreshStatistics(ctx, projectID); err != nil {
		slog.WarnContext(ctx, "sync: the statistics of the database were not refreshed after a large push", "project_id", projectID, "error", err)
	}
}
