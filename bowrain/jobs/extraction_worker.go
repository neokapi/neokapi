package jobs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/changes"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/credentials"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/core/ai/ner"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/venue"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// KnownTermsLoader loads known terms for a project and locale.
// Used to avoid re-proposing already-approved terms during extraction.
type KnownTermsLoader interface {
	LoadKnownTerms(ctx context.Context, projectID string, locale string) ([]string, error)
}

// ExtractionWorkerDeps holds dependencies for the extraction worker.
type ExtractionWorkerDeps struct {
	ExtractionJobStore ExtractionJobStore
	ContentStore       bstore.ContentStore
	CredStore          *credentials.Store
	Queue              Queue
	ReviewQueueCreator ReviewQueueCreator
	KnownTermsLoader   KnownTermsLoader        // optional; nil disables known term filtering
	NERProvider        ner.Provider            // optional; nil disables NER pass
	Platform           *PlatformProviderConfig // optional; nil disables platform provider
	PlatformResolver   PlatformResolver        // optional; consulted at job time for runtime config changes (overrides Platform)
	// ProviderStore finds the AI provider config a workspace has saved for its
	// own key. A job whose project names no extraction_provider runs on the
	// workspace's most recently updated config when it has one, and on the
	// platform provider otherwise. Optional; nil always uses the platform.
	ProviderStore WorkspaceProviderStore
	// PseudoAI lists the workspaces allowed a provider config of type
	// pseudo-ai ($BOWRAIN_PSEUDO_AI_WORKSPACES).
	PseudoAI PseudoAIAccess
	// BillingHooks deducts platform credits for what an extraction spends.
	// Optional; nil (self-hosted / unbilled) disables credit deduction.
	BillingHooks *billing.UsageHooks
	// QuotaStore is the internal AI abuse cap (ai_usage / ai_quotas):
	// extractions check the hard monthly token ceiling before the first model
	// call and record what they spend, exactly like translation jobs, so an
	// extraction is never invisible to abuse detection. Distinct from the
	// credit ledger (BillingHooks). Optional; nil disables quota enforcement.
	QuotaStore QuotaStore
	LogFunc    func(stepID, level, message string, data map[string]string) // optional (Bowrain AD-013)
	// EventBus publishes flow.failed when an extraction job fails, so the
	// failure reaches the people waiting on it rather than only the job row.
	// Optional; nil records the failure and summons nobody.
	EventBus platev.EventBus
	// Outage records a suspected AI outage when an extraction fails on the
	// platform's AI account. Optional; nil records nothing.
	Outage *AIOutageStore
	// MaxJobAttempts bounds transient-failure retries before a job is failed.
	// Zero uses defaultMaxJobAttempts.
	MaxJobAttempts int
	// DrainGrace bounds how long a job already running when shutdown is
	// signalled may keep running. Zero uses defaultDrainGrace.
	DrainGrace time.Duration
	// ScanTokenBudget bounds the metered tokens one extraction job spends.
	// A job that reaches it stores what it extracted, holds the file, and
	// the held-extraction releaser queues the rest on a later round. Zero
	// uses defaultScanTokenBudget.
	ScanTokenBudget int
}

// defaultScanTokenBudget is the tokens one extraction job may spend before it
// stops and holds the rest of its file for a later round.
const defaultScanTokenBudget = 500_000

// scanTokenBudget returns the configured per-job budget or the default.
func (d *ExtractionWorkerDeps) scanTokenBudget() int {
	if d.ScanTokenBudget > 0 {
		return d.ScanTokenBudget
	}
	return defaultScanTokenBudget
}

// maxJobAttempts returns the configured retry budget or the default.
func (d *ExtractionWorkerDeps) maxJobAttempts() int {
	if d.MaxJobAttempts > 0 {
		return d.MaxJobAttempts
	}
	return defaultMaxJobAttempts
}

// drainGrace returns the configured shutdown grace or the default.
func (d *ExtractionWorkerDeps) drainGrace() time.Duration {
	if d.DrainGrace > 0 {
		return d.DrainGrace
	}
	return defaultDrainGrace
}

// ReviewQueueCreator creates review queue items from extraction results.
// This is implemented by the review queue store.
type ReviewQueueCreator interface {
	CreateReviewItem(ctx context.Context, item *ReviewQueueItem) error
}

// ReviewQueueItem is a lightweight struct for creating review items from the worker.
// It maps to bstore.ReviewItem but avoids importing the bowrain/store package.
type ReviewQueueItem struct {
	ProjectID   string
	Type        string // "entity_review"
	PushID      string
	Data        json.RawMessage
	Occurrences json.RawMessage
	Confidence  float64
	Locale      string
}

// RunExtractionWorker processes extraction jobs until ctx is canceled. It uses
// the translation worker's acknowledgement and retry policy so transient failures
// remain eligible for retry.
func RunExtractionWorker(ctx context.Context, deps *ExtractionWorkerDeps) error {
	slog.Info("extraction worker started")
	defer slog.Info("extraction worker stopped")

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		jobID, ack, nack, err := deps.Queue.Dequeue(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Info("extraction dequeue error", "error", err)
			sleepCtx(ctx, 2*time.Second)
			continue
		}

		// The loop's context gates Dequeue; the job body runs detached from
		// the shutdown signal and bounded by the drain grace.
		// One transaction per job, named by the queue so it aggregates; the job
		// id rides as the correlation tag, which is also what puts request_id
		// on this job's log lines.
		runCtx, stopDrain := drainableJobContext(ctx, deps.drainGrace())
		traceCtx, endTrace := observe.Transaction(observe.WithRequestID(runCtx, jobID), "queue.task", "extraction")
		processErr := containWork(traceCtx, "extraction", func(ctx context.Context) error {
			return processExtractionJob(ctx, deps, jobID)
		})
		endTrace(processErr)
		stopDrain()
		postCtx := context.WithoutCancel(ctx)

		if processErr != nil {
			if _, ok := errors.AsType[*transientError](processErr); ok {
				// The row is back in 'queued'. Publish a FRESH message rather
				// than trusting nack() to reproduce a delivery whose visibility
				// may already have lapsed; ClaimExtractionJob dedups a stray
				// concurrent redelivery.
				if eqErr := enqueueAfter(postCtx, deps.Queue, jobID, retryDelay(processErr)); eqErr != nil {
					slog.Warn("extraction transient failure; re-enqueue failed, nacking instead",
						"job_id", jobID, "error", processErr, "enqueue_error", eqErr)
					nack()
				} else {
					slog.Warn("extraction transient failure; re-enqueued fresh message for retry",
						"job_id", jobID, "error", processErr)
					ack()
				}
				continue
			}
			slog.Error("extraction job failed", "job_id", jobID, "error", processErr)
		}
		ack()
	}
}

func processExtractionJob(ctx context.Context, deps *ExtractionWorkerDeps, jobID string) error {
	// Atomically claim the job (queued → processing) and take the lease.
	claimed, epoch, err := deps.ExtractionJobStore.ClaimExtractionJob(ctx, jobID)
	if err != nil {
		return fmt.Errorf("claim extraction job: %w", err)
	}
	if !claimed {
		// Either another worker has it, or another job of the same file is
		// running. The running job's worker enqueues this one when it ends.
		slog.Info("extraction job already claimed or its file is being extracted, skipping", "job_id", jobID)
		return nil
	}

	job, err := deps.ExtractionJobStore.GetExtractionJob(ctx, jobID)
	if err != nil {
		return fmt.Errorf("load extraction job: %w", err)
	}
	// A job of the same file that was queued while this one ran could not be
	// claimed, so it is enqueued once this one has ended.
	defer enqueueQueuedSibling(context.WithoutCancel(ctx), deps, job)

	// Lease heartbeat: a long extraction must not be swept out from under
	// itself while it is making progress.
	stopHeartbeat := startLeaseHeartbeat(ctx, deps.ExtractionJobStore, jobID, epoch)
	defer stopHeartbeat()

	emitExtractionLog(deps, job.StepID, "info",
		"Extracting entities from "+job.ItemName,
		map[string]string{"item": job.ItemName, "locale": job.Locale})

	if err := containWork(ctx, "extraction", func(ctx context.Context) error {
		return executeExtraction(ctx, deps, job, epoch)
	}); err != nil {
		// A cancellation or the sweeper's re-claim took the lease mid-run.
		// Abandon quietly: do NOT mark failed (that would clobber the reason a
		// person's cancel wrote, or the fresh owner's run) and do NOT retry.
		if errors.Is(err, errLeaseLost) {
			slog.InfoContext(ctx, "extraction lease lost mid-run; abandoning",
				"job_id", jobID)
			return nil
		}
		// Shutdown reached the job before it finished: nothing the job did, so
		// put it back rather than failing it. Bookkeeping runs detached,
		// because the context that carried the cancellation cannot write.
		if ctx.Err() != nil {
			book := context.WithoutCancel(ctx)
			if _, rerr := deps.ExtractionJobStore.RetryOrFail(book, jobID, epoch, deps.maxJobAttempts(),
				"interrupted by worker shutdown"); rerr != nil {
				slog.Warn("extraction shutdown bookkeeping failed", "job_id", jobID, "error", rerr)
			}
			return &transientError{err: err}
		}
		if isTransientError(err) {
			retry, rerr := deps.ExtractionJobStore.RetryOrFail(ctx, jobID, epoch, deps.maxJobAttempts(), err.Error())
			if rerr != nil {
				slog.Warn("extraction retry bookkeeping failed", "job_id", jobID, "error", rerr)
			}
			if retry {
				emitExtractionLog(deps, job.StepID, "warn",
					"Transient error, retrying: "+err.Error(),
					map[string]string{"item": job.ItemName})
				return &transientError{err: err}
			}
			if rerr == nil && supersededNow(ctx, deps, jobID) {
				slog.InfoContext(ctx, "extraction superseded by a queued job of the same file", "job_id", jobID)
				return nil
			}
			// Retry budget exhausted: RetryOrFail marked the job failed.
			suspectOutageOfTermWork(ctx, deps.Outage, jobID, err)
			emitExtractionLog(deps, job.StepID, "error",
				"Extraction failed after retries: "+err.Error(),
				map[string]string{"item": job.ItemName})
			publishExtractionJobFailed(deps.EventBus, job, err)
			return err
		}
		// A workspace over its AI usage limit runs nothing now. The file is
		// held, once, and the releaser queues one job for it when the limit
		// allows, which reads the file as it is then.
		if errors.Is(err, errExtractionQuotaExceeded) {
			if holdFile(ctx, deps, job, "") {
				err = fmt.Errorf("%w; the file is queued again when the limit allows it", err)
			}
		}
		// The file of a read-only workspace is held too, until its owner
		// subscribes.
		if errors.Is(err, resilience.ErrReadOnly) {
			holdFile(ctx, deps, job, "")
		}
		owner, ferr := deps.ExtractionJobStore.FailExtractionJob(ctx, jobID, epoch, err.Error())
		if ferr != nil {
			slog.Warn("extraction failure bookkeeping failed", "job_id", jobID, "error", ferr)
		} else if !owner {
			slog.Info("extraction lease lost; leaving fresh owner's run untouched", "job_id", jobID)
			return nil
		}
		suspectOutageOfTermWork(ctx, deps.Outage, jobID, err)
		if errors.Is(err, resilience.ErrReadOnly) {
			// The workspace's own state, which its pages show: no failure to
			// report, and nobody is told about each file.
			emitExtractionLog(deps, job.StepID, "warn", err.Error(), map[string]string{"item": job.ItemName})
			slog.InfoContext(ctx, "extraction stopped: the workspace is read-only", "job_id", jobID)
			return nil
		}
		emitExtractionLog(deps, job.StepID, "error",
			"Extraction failed: "+err.Error(),
			map[string]string{"item": job.ItemName})
		// The permanent branch has ruled out retry, so this failure is the only
		// one this job will ever have: publishing here is publishing once.
		publishExtractionJobFailed(deps.EventBus, job, err)
		return err
	}

	// Completion is lease-guarded, so a job cancelled while this worker was
	// running it stays cancelled: without the guard the worker wrote
	// 'completed' over the cancellation and the extraction it was stopped for
	// counted as having finished.
	owner, err := deps.ExtractionJobStore.CompleteExtractionJob(ctx, jobID, epoch)
	if err != nil {
		return fmt.Errorf("set completed: %w", err)
	}
	if !owner {
		slog.InfoContext(ctx, "extraction lease lost before completion; leaving the record as it stands",
			"job_id", jobID)
		return nil
	}

	if job.waits {
		return nil
	}
	emitExtractionLog(deps, job.StepID, "info",
		fmt.Sprintf("Extraction completed: %s, %d review items created, %d blocks skipped as already read",
			job.ItemName, job.ItemsCreated, job.SkippedBlocks),
		map[string]string{"item": job.ItemName, "items_created": strconv.Itoa(job.ItemsCreated),
			"skipped_blocks": strconv.Itoa(job.SkippedBlocks)})
	return nil
}

func executeExtraction(ctx context.Context, deps *ExtractionWorkerDeps, job *ExtractionJob, epoch int64) error {
	if err := deps.BillingHooks.ReadOnly(ctx, job.WorkspaceID); err != nil {
		return err
	}
	proj, err := deps.ContentStore.GetProject(ctx, job.ProjectID)
	if err != nil {
		return fmt.Errorf("get project: %w", err)
	}

	storedBlocks, err := deps.ContentStore.GetBlocks(ctx, bstore.BlockQuery{
		ProjectID: job.ProjectID,
		Stream:    "main",
		ItemName:  job.ItemName,
	})
	if err != nil {
		return fmt.Errorf("get blocks: %w", err)
	}

	totalBlocks := len(storedBlocks)
	if totalBlocks == 0 {
		return nil
	}

	locale := model.LocaleID(job.Locale)
	if locale == "" {
		locale = proj.DefaultSourceLanguage
	}

	// A block an earlier extraction already read, with the same text and
	// under the same settings, is not sent to the model again. Its
	// annotations are on the block and its review items were filed then.
	scans, _ := deps.ExtractionJobStore.(ExtractionScanStore)
	settings := extractionSettings(locale, extractionModelName(job, proj), deps.NERProvider != nil)
	keys := make([]string, totalBlocks)
	for i, sb := range storedBlocks {
		keys[i] = scannedBlockKey(sb)
	}
	toScan, toScanKeys := storedBlocks, keys

	// The annotations go through the stream's change service, as the tool:
	// the state each block was read in is recorded before the tool runs.
	producer := changes.NewProducer(deps.ContentStore, proj, "main", nil, deps.publishChange)
	producer.Read(storedBlocks)
	if scans != nil {
		scanned, err := scans.ScannedBlocks(ctx, job.ProjectID, job.ItemName, settings, keys)
		if err != nil {
			return fmt.Errorf("read scanned blocks: %w", err)
		}
		toScan, toScanKeys = nil, nil
		for i, sb := range storedBlocks {
			if !scanned[keys[i]] {
				toScan = append(toScan, sb)
				toScanKeys = append(toScanKeys, keys[i])
			}
		}
		if len(scanned) == 0 {
			moved, err := copyMoved(ctx, deps.ContentStore, scans, job, settings, storedBlocks, keys)
			if err != nil {
				return err
			}
			if moved {
				if err := storeMoved(ctx, deps, producer, scans, job, epoch, settings, storedBlocks, keys); err != nil {
					return err
				}
				toScan, toScanKeys = nil, nil
			}
		}
		job.SkippedBlocks = totalBlocks - len(toScan)
		if err := scans.RecordSkippedBlocks(ctx, job.ID, job.SkippedBlocks); err != nil {
			slog.Warn("extraction: record skipped blocks failed", "job_id", job.ID, "error", err)
		}
	}
	skipped := totalBlocks - len(toScan)
	if err := deps.ExtractionJobStore.UpdateExtractionJobProgress(ctx, job.ID, skipped, totalBlocks, 0); err != nil {
		return fmt.Errorf("set total blocks: %w", err)
	}
	if len(toScan) == 0 {
		return nil
	}

	// Resolve AI provider.
	resolved, err := resolveExtractionProvider(ctx, deps, job, proj)
	if err != nil {
		return fmt.Errorf("resolve provider: %w", err)
	}

	// The metering scope of this job: every model call the extract tool makes
	// lands in it. Each chunk settles what it used, also when it fails, because
	// the tokens are spent either way. The deferred calls cover a chunk that
	// panics: it is charged, and then its credits are released.
	var credits *billing.CreditReservation
	defer func() { credits.Release(ctx) }()
	aiRun := service.NewAIRun(accountantFor(deps, job), job.WorkspaceID, job.ProjectID, job.ID)
	defer aiRun.Settle(context.WithoutCancel(ctx))

	// The usage limit is checked before the first model call. A provider that
	// costs nothing spends nothing, so it is not asked.
	source := spendSourceOf(resolved.Source)
	if resolved.Metered() {
		if err := aiRun.Admit(ctx, source); err != nil {
			return err
		}
	}
	prov := aiRun.Meter(resolved.LLM, usageOpEntityExtract, source)

	// Collect known terms from the project's terms to avoid re-proposing.
	var knownTerms []string
	if deps.KnownTermsLoader != nil {
		loaded, err := deps.KnownTermsLoader.LoadKnownTerms(ctx, job.ProjectID, string(locale))
		if err != nil {
			slog.Info("extraction: failed to load known terms for", "id", job.ProjectID, "error", err)
		} else {
			knownTerms = loaded
		}
	}

	extractTool := tools.NewAIEntityExtractTool(prov, deps.NERProvider, tools.AIEntityExtractConfig{
		Locale:      locale,
		KnownTerms:  knownTerms,
		BatchSize:   10,
		Concurrency: 3,
	})

	// Process blocks through extraction tool.
	const progressChunk = 50
	var itemsCreated int
	// The blocks each chunk came back annotated with, kept for the single
	// write-back below. One pass over the item both creates the review items
	// and produces the annotations that are stored.
	annotated := make([]*model.Block, 0, len(toScan))
	// read counts the blocks of toScan the chunks have sent to the model.
	read := 0
	// overBudget is set when the job has spent its token budget with blocks
	// still to read, and stopped is the error of a chunk that ended the job.
	// Both leave the rest of the file unread, and what was read is stored.
	overBudget := false
	var stopped error
	// lastTokens is what the last chunk used. The next one reserves at least that.
	lastTokens := 0

	for i := 0; i < len(toScan); i += progressChunk {
		// The budget needs the scanned-block record: without it the next job
		// would read the file from its first block again.
		if scans != nil && aiRun.SpentTokens() >= deps.scanTokenBudget() {
			overBudget = true
			break
		}
		end := min(i+progressChunk, len(toScan))
		chunk := toScan[i:end]

		// The chunk boundary is where a cancellation reaches this worker: a
		// cancel bumps claim_epoch, so the renewal reports !owner and the run
		// stops here rather than extracting to the end and creating the items
		// it was stopped for. It also refreshes updated_at, so a job making
		// steady progress never looks stale to the sweeper.
		owner, lerr := deps.ExtractionJobStore.RenewLease(ctx, job.ID, epoch)
		if lerr != nil {
			return fmt.Errorf("renew lease: %w", lerr)
		}
		if !owner {
			return errLeaseLost
		}

		// The credits of the chunk are reserved before it is read, so several
		// files that are read at once do not all use the same last credits.
		if resolved.SpendsCredits() {
			credits, stopped = deps.BillingHooks.ReserveTokens(ctx, job.WorkspaceID, job.ID, max(lastTokens, extractionReserveTokens(chunk)))
			if stopped != nil {
				break
			}
		}

		before := aiRun.SpentTokens()
		parts := storedBlocksToParts(chunk)
		outParts, err := runToolOnParts(ctx, extractTool, parts)
		lastTokens = aiRun.SpentTokens() - before
		aiRun.SettleAs(context.WithoutCancel(ctx), chunkBillingRef(job.ID, chunk, i))
		credits.Release(ctx)
		if err != nil {
			if resolved.Source == ProviderSourceBYO {
				err = ownProviderFailure(err)
			}
			stopped = fmt.Errorf("extract chunk %d-%d: %w", i, end, err)
			break
		}

		blocks := partsToBlocks(outParts)
		for _, b := range blocks {
			// This mark is for a redact step later in the same run.
			b.DelAnno(redaction.EntitiesUnreadKey)
		}
		annotated = append(annotated, blocks...)

		// Create review queue items from annotations.
		created, err := createReviewItemsFromParts(ctx, deps, job, outParts, string(locale))
		if err != nil {
			slog.Warn("create review items for chunk failed", "start", i, "end", end, "error", err)
		}
		itemsCreated += created
		read = end

		if err := deps.ExtractionJobStore.UpdateExtractionJobProgress(ctx, job.ID, skipped+end, totalBlocks, itemsCreated); err != nil {
			slog.Info("warning: update extraction progress for", "id", job.ID, "error", err)
		}
	}

	// A worker that shuts down stores nothing. The job runs again and reads the
	// same chunks, which are charged once.
	if ctx.Err() != nil {
		return cmp.Or(stopped, ctx.Err())
	}

	// The last checkpoint before the annotated blocks are written back, which
	// is the one write a cancelled run must not make.
	owner, lerr := deps.ExtractionJobStore.RenewLease(ctx, job.ID, epoch)
	if lerr != nil {
		return fmt.Errorf("renew lease: %w", lerr)
	}
	if !owner {
		return errLeaseLost
	}

	// Commit the annotations through the stream's change service, as the
	// extraction tool. A block whose item a push removed, or whose source it
	// changed, since the read keeps what the push left.
	stored := true
	if len(annotated) > 0 {
		if _, storeErr := producer.Commit(ctx, "extract", annotated); storeErr != nil {
			slog.Warn("store annotated blocks failed", "error", storeErr)
			stored = false
		}
	}
	// The blocks read are recorded once their annotations are stored, so a
	// later extraction of the file skips them while their text stays the same.
	if scans != nil && stored {
		if err := scans.MarkBlocksScanned(ctx, job.ProjectID, job.ItemName, settings, toScanKeys[:read], keys); err != nil {
			slog.Warn("extraction: record scanned blocks failed", "job_id", job.ID, "error", err)
		}
	}
	// A file whose workspace has no credits left waits for them, and the rest is
	// read when there are some (HeldExtractionReleaser).
	if errors.Is(stopped, resilience.ErrNeedsCredits) && holdFile(ctx, deps, job, WaitsForCredits) {
		job.waits = true
		emitExtractionLog(deps, job.StepID, "warn",
			fmt.Sprintf("The workspace has no AI credits left. %s waits for them after %d of %d blocks",
				job.ItemName, skipped+read, totalBlocks),
			map[string]string{"item": job.ItemName, "waits_for": WaitsForCredits})
		return nil
	}
	if stopped != nil {
		return stopped
	}
	// A job that spent its budget holds the file, and the releaser queues it
	// on a later round, when the next job reads the blocks this one did not.
	if overBudget {
		holdFile(ctx, deps, job, "")
		job.waits = true
		emitExtractionLog(deps, job.StepID, "info",
			fmt.Sprintf("Extraction of %s reached its token budget after %d of %d blocks; the rest is left for a later round",
				job.ItemName, skipped+read, totalBlocks),
			map[string]string{"item": job.ItemName})
	}

	return nil
}

// createReviewItemsFromParts creates an entity review item for each entity the
// processed parts carry. A name a person marked needs no review. The term
// candidates the run found stay on the blocks as overlay spans and file no
// review item.
func createReviewItemsFromParts(ctx context.Context, deps *ExtractionWorkerDeps, job *ExtractionJob, parts []*model.Part, locale string) (int, error) {
	if deps.ReviewQueueCreator == nil {
		return 0, nil
	}

	var created int
	for _, pt := range parts {
		if pt.Type != model.PartBlock {
			continue
		}
		block, ok := pt.Resource.(*model.Block)
		if !ok {
			continue
		}
		// Entity spans are anchored in the edition the block was read in.
		src, _ := block.Edition(model.EditionKey{})

		// Entities (overlay spans).
		if f := block.OverlayOf(model.OverlayEntity); f != nil {
			for _, span := range f.Spans {
				a, ok := span.Value.(*model.EntityAnnotation)
				if !ok || a.Source == model.ExtractionSourceManual {
					continue
				}

				data, _ := json.Marshal(a)
				ps, pe := span.Range.ByteSpan(src.Runs)
				occ, _ := json.Marshal([]map[string]any{{
					"block_id": block.ID,
					"start":    ps,
					"end":      pe,
					"context":  block.SourceText(),
				}})

				if err := deps.ReviewQueueCreator.CreateReviewItem(ctx, &ReviewQueueItem{
					ProjectID:   job.ProjectID,
					Type:        "entity_review",
					PushID:      job.PushID,
					Data:        data,
					Occurrences: occ,
					Confidence:  0.9, // entities from LLM/NER are high-confidence
					Locale:      locale,
				}); err != nil {
					slog.Info("warning: create entity review item", "error", err)
					continue
				}
				created++
			}
		}
	}

	return created, nil
}

// extractionModelName is the model a job extracts with: the job's own, the
// project's extraction_model, or the default.
func extractionModelName(job *ExtractionJob, proj *bstore.Project) string {
	if job.Model != "" {
		return job.Model
	}
	if proj.Properties != nil && proj.Properties["extraction_model"] != "" {
		return proj.Properties["extraction_model"]
	}
	return "gpt-4o-mini"
}

// extractionPromptOverhead is the tokens that the instructions and the known
// terms of a chunk's requests use beside its text.
const extractionPromptOverhead = 5_000

// extractionReserveTokens is how many tokens a chunk reserves: more than it is
// expected to use, so its charge stays within the reservation.
func extractionReserveTokens(chunk []*venue.StoredBlock) int {
	return 2*estimateTokens(chunk) + extractionPromptOverhead
}

// holdFile holds the job's file for a later extraction, once per file and
// locale, and reports whether the file is held. waitsFor is what it waits for
// (ExtractionJob.WaitsFor). A store that keeps nothing held reports false.
func holdFile(ctx context.Context, deps *ExtractionWorkerDeps, job *ExtractionJob, waitsFor string) bool {
	holder, ok := deps.ExtractionJobStore.(HeldExtractionStore)
	if !ok {
		return false
	}
	held := *job
	held.ID, held.WaitsFor = id.New(), waitsFor
	if _, err := holder.HoldExtractionJob(context.WithoutCancel(ctx), &held); err != nil {
		slog.WarnContext(ctx, "extraction: could not hold a file for later", "job_id", job.ID, "error", err)
		return false
	}
	return true
}

// enqueueQueuedSibling enqueues the job queued for the same file as job, if
// there is one. Its claim was refused while job ran.
func enqueueQueuedSibling(ctx context.Context, deps *ExtractionWorkerDeps, job *ExtractionJob) {
	scans, ok := deps.ExtractionJobStore.(ExtractionScanStore)
	if !ok || deps.Queue == nil {
		return
	}
	next, err := scans.QueuedExtractionOf(ctx, job)
	if err != nil {
		slog.WarnContext(ctx, "extraction: could not find the next job of the same file", "job_id", job.ID, "error", err)
		return
	}
	if next == "" {
		return
	}
	if err := deps.Queue.Enqueue(ctx, next); err != nil {
		// The sweeper re-enqueues a queued job that waited past its threshold.
		slog.WarnContext(ctx, "extraction: could not enqueue the next job of the same file", "job_id", next, "error", err)
	}
}

// supersededNow reports whether the job was closed as superseded by a queued
// job of the same file.
func supersededNow(ctx context.Context, deps *ExtractionWorkerDeps, jobID string) bool {
	j, err := deps.ExtractionJobStore.GetExtractionJob(context.WithoutCancel(ctx), jobID)
	return err == nil && j.Status == ExtractionStatusCompleted && j.Error == supersededExtraction
}

func resolveExtractionProvider(ctx context.Context, deps *ExtractionWorkerDeps, job *ExtractionJob, proj *bstore.Project) (ResolvedProvider, error) {
	// Check for project-level AI provider config.
	providerConfigID := "platform"
	if proj.Properties != nil && proj.Properties["extraction_provider"] != "" {
		providerConfigID = proj.Properties["extraction_provider"]
	}

	modelName := extractionModelName(job, proj)

	if providerConfigID == "" || providerConfigID == "platform" {
		own, ok, err := ownWorkspaceProvider(ctx, deps.ProviderStore, deps.PseudoAI, job.WorkspaceID)
		if err != nil || ok {
			return own.ResolvedProvider, err
		}
		// Extraction is not translation: it stays on the platform default model
		// (a workspace's chosen translation model must not silently raise
		// extraction cost), so it resolves with no workspace scope.
		platform := activePlatform(ctx, "", deps.Platform, deps.PlatformResolver)
		if platform == nil {
			return ResolvedProvider{}, errNoPlatformProvider
		}
		// Build resolves the generic (e.g. bedrock) or Azure path from the same
		// config; the operator-configured Model wins over the Azure-centric
		// modelName default for non-Azure providers.
		prov, _, err := platform.Build(modelName)
		if err != nil {
			return ResolvedProvider{}, err
		}
		return ResolvedProvider{
			LLM:      prov,
			Source:   ProviderSourcePlatform,
			Provider: aiprovider.ProviderID(platform.Provider),
		}, nil
	}

	prov, err := credentials.NewProvider(deps.CredStore, providerConfigID)
	if err != nil {
		return ResolvedProvider{}, err
	}
	return ResolvedProvider{
		LLM:      prov,
		Source:   ProviderSourceBYO,
		Provider: prov.Name(),
	}, nil
}

func emitExtractionLog(deps *ExtractionWorkerDeps, stepID, level, message string, data map[string]string) {
	if deps.LogFunc != nil && stepID != "" {
		deps.LogFunc(stepID, level, message, data)
	}
}

// publishChange announces a change set an extraction committed on the event
// bus, when the worker has one.
func (d *ExtractionWorkerDeps) publishChange(_ context.Context, ev platev.Event) {
	if d.EventBus != nil {
		d.EventBus.Publish(ev)
	}
}
