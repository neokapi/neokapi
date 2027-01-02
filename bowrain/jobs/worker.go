package jobs

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/changes"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/credentials"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/review"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	diffcache "github.com/neokapi/neokapi/bowrain/sync"
	"github.com/neokapi/neokapi/bowrain/voicelog"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	corestorage "github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/neokapi/neokapi/terms"
)

// PushTransitionFunc runs fn against one transaction, handing it each store
// bound to that transaction. An error from fn rolls the whole thing back.
type PushTransitionFunc func(ctx context.Context, fn func(PushStores) error) error

// PushStores are the stores one push writes, each bound to the push's
// transaction.
type PushStores struct {
	// Content stores the items, blocks, collections, decisions and context
	// ledger objects.
	Content store.PushApplier
	// Voice holds the workspace's voice profiles the context reconcile writes.
	Voice coreprofile.Store
	// Terms opens the terms store of the workspace with the id, which the
	// caller read from the project's own row, on the transaction. Its writes
	// are recorded in the logs of the workspace's projects. Nil when the
	// deployment cannot put terms in the transaction, in which case a push
	// carrying terminology edits is refused.
	Terms func(ctx context.Context, workspaceID string) (terms.Store, error)
	// Knowledge records the change-set a push proposes. Nil like Terms.
	Knowledge knowledge.Store
	// VoiceLog is the voice read model of a workspace, over the logs on the
	// transaction (voicelog). Nil when the voice store cannot join the
	// transaction, in which case the voice rows are left as they are.
	VoiceLog func(workspaceID string) *voicelog.Log
}

// WorkerDeps holds all dependencies for the translation worker.
//
// QueueName is a bounded metric label for this worker's queue
// (translation|extraction|brand-scan). Empty defaults to "translation".
type WorkerDeps struct {
	QueueName    string
	JobStore     JobStore
	ContentStore store.ContentStore
	// PushTransition runs one push's writes on a single transaction spanning
	// every store the push touches, the content store AND the voice store the
	// context reconcile writes profiles to. Both are built from one PgDB, so
	// one transaction covers both.
	//
	// It exists because the reconcile does more than create empty collections:
	// it moves existing collections' coordinates and voice bindings, and it
	// creates and updates the workspace's voice profiles from what the push
	// declared. Run outside the transition, a push that failed afterwards had
	// already changed what governs the workspace on the strength of content
	// that never landed.
	//
	// nil means the stores are not known to share a pool, a test double, or a
	// deployment that cannot, and the push falls back to the content store's
	// own transaction with the reconcile in front of it, which is what it did
	// before this existed.
	PushTransition PushTransitionFunc
	// People answers whether a name a pushed context operation records is
	// an account, so admission refuses one recorded as another account's
	// work. Nil accepts no recorded name but the pusher's.
	People admission.People
	// Others lists the members besides the owner of a workspace who review, so
	// that the owner's push takes effect where nobody else could approve it.
	// Nil has every change to a governed rule wait for approval.
	Others    admission.Others
	CredStore *credentials.Store
	// ProviderStore resolves per-workspace BYO AI provider configs from Postgres
	// (Epic 004). It replaces the machine-global keychain/file CredStore for
	// worker translation jobs that carry a saved ProviderConfigID. Optional; when
	// nil, a job that names a saved config cannot be resolved.
	ProviderStore WorkspaceProviderStore
	// PseudoAI lists the workspaces allowed a provider config of type
	// pseudo-ai ($BOWRAIN_PSEUDO_AI_WORKSPACES). A job on such a config from
	// any other workspace fails before the provider is built.
	PseudoAI   PseudoAIAccess
	Queue      Queue
	QuotaStore QuotaStore // optional; nil disables quota enforcement
	// DraftWork counts the drafts of an item and language that left it owing
	// work, and names the ones that need a person (draftAttempt). Optional;
	// nil counts nothing and drafts every item.
	DraftWork DraftWorkStore
	// Outage records the platform's AI outage when a job fails on it
	// (resilience.FailurePlatformAI). Optional; nil records nothing.
	Outage   *AIOutageStore
	Platform *PlatformProviderConfig // optional; nil disables platform provider
	// PlatformResolver, when set, is consulted at job time for the current
	// platform provider config so a runtime change (admin switching provider/model
	// in ctrl) takes effect without restarting the worker. Overrides Platform when
	// it returns non-nil.
	PlatformResolver PlatformResolver
	BillingHooks     *billing.UsageHooks // optional; nil disables billing credit deduction
	// LogFunc is called to emit structured automation logs (Bowrain AD-013).
	// Signature: func(stepID, level, message string, data map[string]string).
	// Optional; nil disables run logging.
	LogFunc func(stepID, level, message string, data map[string]string)
	// BlobStore provides access to push payloads for sync processing.
	BlobStore corestorage.BlobStore
	// Decompressor for zstd-compressed sync chunks (Bowrain AD-009). Optional.
	Decompressor interface {
		Decompress(data []byte) ([]byte, error)
	}
	// EventBus publishes events after sync push processing.
	EventBus platev.EventBus
	// SyncCache is the server's diff-negotiation hash cache (Bowrain AD-009).
	// The worker is what changes stored source content, so the worker is what
	// must invalidate: with nobody invalidating, a second push inside the TTL
	// was diffed against pre-apply hashes and its changed blocks were silently
	// skipped. Optional; nil when the deployment runs without Redis.
	SyncCache diffcache.HashCache
	// Tracker captures product analytics events (content_pushed). Optional;
	// nil disables capture. Fire-and-forget, never blocks job processing.
	Tracker EventTracker
	// MaxJobAttempts bounds transient-failure retries before a job is failed.
	// Zero uses defaultMaxJobAttempts.
	MaxJobAttempts int
	// MaxJobDeferrals bounds how many times a job may be parked on an
	// unavailable dependency before it is failed. Zero uses
	// defaultMaxJobDeferrals.
	MaxJobDeferrals int
	// DrainGrace bounds how long a job already running when shutdown is
	// signalled may keep running. Zero uses defaultDrainGrace. It must stay
	// under the orchestrator's stop timeout, or the task is killed mid-job and
	// the grace buys nothing.
	DrainGrace time.Duration
	// Concurrency is how many jobs this worker runs at once. Zero uses
	// defaultWorkerConcurrency. The calls the jobs make are held to the
	// providers' limits by the shared AIRateLimiter, whatever the number.
	Concurrency int
	// WorkspaceShare is the fraction of the AI jobs running across every task
	// that one workspace may hold while another workspace has AI jobs waiting
	// (fair_share.go). Zero uses defaultWorkspaceShare; 1 turns it off.
	WorkspaceShare float64
	// HeartbeatInterval is how often a running push renews its hold on its job.
	// Zero uses jobHeartbeatInterval.
	HeartbeatInterval time.Duration
	// requests is where jobs that run at the same time put the blocks of small files
	// in one request (shareRequests). RunWorkerWithDeps sets it; nil shares none.
	requests *tools.SharedRequests
	// ShareHoldDelay is how long a job its workspace's share held waits before
	// its next delivery. Zero uses fairShareHoldDelay.
	ShareHoldDelay time.Duration
	// MemoryResolver returns the project's server content memory for a workspace, so a
	// convergence translation job can recycle exact/near-exact matches before
	// paying for AI (content memory-first convergence). Optional; when nil the job falls
	// back to the previous AI-only behavior. Mirrors the server's per-workspace
	// workspaceStores.getMemory.
	MemoryResolver MemoryResolver
	// VoiceStore reads voice profiles so a translation job carries the
	// project's voice into the AI prompt, parity with the CLI flow's
	// brand binding. Optional; nil translates without voice.
	VoiceStore coreprofile.Store
	// WorkspaceDefault resolves the workspace-level default voice
	// profile, the base rung of the voicescope resolution ladder that a
	// project/stream/collection binding overrides. Optional; nil skips the
	// workspace rung.
	WorkspaceDefault voicescope.WorkspaceDefault
	// TermsResolver returns the workspace terms so a translation job carries
	// the project's terminology as prompt term rules, parity with the CLI
	// flow's terms binding. Optional; nil translates without terminology.
	TermsResolver TermsResolver
	// ConnectorFetcher performs the fetch+store for durable forge-ingest jobs
	// (webhook/bind-triggered source ingests enqueued by the server). The
	// worker wires a store-backed fetcher that instantiates connectors on
	// demand from their persisted config. Nil fails ingest jobs permanently,
	// a worker without connector wiring must not silently eat them.
	ConnectorFetcher ConnectorFetcher
	// ConnectorConfigs reads persisted (decrypted) connector configs and
	// records ingest outcomes (last-sync / last-error) on the row. Required
	// alongside ConnectorFetcher for forge-ingest jobs.
	ConnectorConfigs ConnectorConfigSource
	// ExtractionJobStore records the files a forge-ingest job leaves out of the
	// reading for names and terms (LeaveFilesOut). Optional; nil records none.
	ExtractionJobStore ExtractionJobStore
	// SweepStore persists model recommendation sweep measurements (measured
	// steerability). Required for model-sweep jobs; nil fails them permanently.
	SweepStore ModelSweepStore
	// SweepSettings exposes the model_sweeps.enabled gate and the candidate
	// model list from platform config. Required for model-sweep jobs.
	SweepSettings ModelSweepSettings
	// ModelRecommender, when set, lets platform model resolution prefer a
	// fresh measured recommendation for the job's project+locale, but only
	// when the workspace has not pinned a model (PlatformProviderConfig.
	// ModelPinned) and the recommender's own gates pass (flag on, fresh, model
	// still enabled). Optional; nil keeps the previous resolution exactly.
	ModelRecommender ModelRecommender
	// ReviewAuthority answers, for a push, what an echo context answers for a
	// request: whether the pusher holds review permission for a language in a
	// project, and what the workspace separation-of-duties policy is. The
	// platform is authoritative for review governance, and a push arrives long
	// after the request that carried it, so the worker asks the same questions
	// the review endpoint asks rather than trusting the rungs and verdicts the
	// payload states.
	//
	// Nil fails any push that carries a verdict, and only such a push: a
	// deployment that cannot check review permissions must not store approvals
	// it cannot justify, and must not silently drop them either.
	ReviewAuthority review.Authority
}

// EventTracker captures product analytics events (implemented by
// *analytics.PostHogClient).
type EventTracker interface {
	// CaptureEvent takes an event that belongs to no person.
	CaptureEvent(distinctID, event string, properties map[string]any)
	// CapturePersonEvent takes what a person did, and drops it unless they
	// said yes to usage data.
	CapturePersonEvent(ctx context.Context, personID, event string, properties map[string]any)
}

// maxJobAttempts returns the configured retry budget or the default.
func (d *WorkerDeps) maxJobAttempts() int {
	if d.MaxJobAttempts > 0 {
		return d.MaxJobAttempts
	}
	return defaultMaxJobAttempts
}

// maxJobDeferrals returns how many times a job may be parked on an unavailable
// dependency before it is failed. Separate from the retry budget by design:
// waiting out an outage must not consume the attempts the job needs once the
// dependency is back.
func (d *WorkerDeps) maxJobDeferrals() int {
	if d.MaxJobDeferrals > 0 {
		return d.MaxJobDeferrals
	}
	return defaultMaxJobDeferrals
}

// drainGrace returns the configured shutdown grace or the default.
func (d *WorkerDeps) drainGrace() time.Duration {
	if d.DrainGrace > 0 {
		return d.DrainGrace
	}
	return defaultDrainGrace
}

// defaultWorkerConcurrency is how many jobs a worker runs at once when
// nothing sets it. A drafting job spends most of its time waiting on the
// model, so a task runs many side by side; the providers' limits, not this
// number, bound what reaches them.
const defaultWorkerConcurrency = 16

// LanguagesTogether is how many languages of a project a run drafts at the same
// time.
const LanguagesTogether = 4

// filesTogether is how many files of one language a worker translates at the same
// time, when a run drafts into this many languages: at the least, as while another
// workspace has jobs too (defaultWorkspaceShare). The jobs of the languages are in
// one queue, so each language has an equal part of them.
func filesTogether(languages int) int {
	return int(defaultWorkerConcurrency*defaultWorkspaceShare) / min(max(languages, 1), LanguagesTogether)
}

// concurrency returns the configured number of jobs run at once, or the
// default.
func (d *WorkerDeps) concurrency() int {
	if d.Concurrency > 0 {
		return d.Concurrency
	}
	return defaultWorkerConcurrency
}

// queueLabel is this worker's bounded metric label.
func (d *WorkerDeps) queueLabel() string {
	if d.QueueName == "" {
		return "translation"
	}
	return d.QueueName
}

// jobHeartbeatInterval is how often a running translation refreshes its job's
// updated_at while it still holds the lease. It sits comfortably below the
// stale-job sweeper threshold (defaultStaleJobThreshold, 15m) so a slow-but-live
// job, e.g. one chunk stuck behind a rate-limited model, is never mistaken for
// a crashed worker and swept out from under itself.
const jobHeartbeatInterval = 2 * time.Minute

// translationRequestBlocks is the most blocks of one translation request. A
// request repeats the instructions, the voice and the terms, so many small
// requests cost more than a few large ones. The model needs longer for a large
// one, because it writes the translations of a request one after another.
const translationRequestBlocks = 50

// translationProgressChunk is how many blocks a translation bills, persists and
// reports progress for at a time. It is also the unit a retry resumes on. It is
// two requests, which are sent at the same time, so that a large file takes no
// longer than with small requests.
const translationProgressChunk = 2 * translationRequestBlocks

// sharedRequestWait is the longest time that a small file waits for the blocks of
// other files before its request is sent. The jobs of a run start together, so
// most requests are sent as soon as each job has prepared its file.
const sharedRequestWait = 2 * time.Second

// defaultDrainGrace is how long a job in flight when SIGTERM arrives may keep
// running. It sits just under the orchestrator's stop timeout, so the job
// either finishes or is parked deliberately, rather than being killed with
// the task and left for the fifteen-minute stale sweeper on another instance.
const defaultDrainGrace = 25 * time.Second

// drainableJobContext allows a job to finish within a bounded period after
// shutdown begins. The returned stop function cancels the watchdog and context,
// then waits for the watchdog to exit.
func drainableJobContext(parent context.Context, grace time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
			return
		case <-parent.Done():
		}
		t := time.NewTimer(grace)
		defer t.Stop()
		select {
		case <-ctx.Done():
		case <-t.C:
			cancel()
		}
	}()
	return ctx, func() {
		cancel()
		<-done
	}
}

// errLeaseLost signals that the worker lost ownership of a job mid-run: the
// stale-job sweeper reset it to 'queued' and a fresh worker re-claimed it
// (bumping claim_epoch). The abandoned worker returns this to stop translating,
// billing, and persisting, so the fresh owner's work is not duplicated or
// overwritten. processJobWithDeps treats it as a clean hand-off (no failure).
var errLeaseLost = errors.New("job lease lost (resurrected by stale-job sweeper)")

// RunWorkerWithDeps runs the translation worker loop with full dependency injection.
func RunWorkerWithDeps(ctx context.Context, deps *WorkerDeps) error {
	slog.InfoContext(ctx, "translation worker started")
	if p := activePlatform(ctx, "", deps.Platform, deps.PlatformResolver); p != nil {
		if p.Provider != "" {
			slog.InfoContext(ctx, "platform AI provider enabled", "provider", p.Provider, "model", p.Model)
		}
	}
	if deps.QuotaStore != nil {
		slog.InfoContext(ctx, "AI quota enforcement enabled")
	}
	defer slog.InfoContext(ctx, "translation worker stopped")

	// Each loop takes a job only when it has none, so no message waits in a
	// busy worker while another task could run it, and on shutdown every
	// loop stops taking jobs and drains the one it holds.
	n := deps.concurrency()
	slog.InfoContext(ctx, "translation worker running jobs at once", "concurrency", n)
	deps.requests = tools.NewSharedRequests(sharedRequestWait)
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() { runWorkerLoop(ctx, deps) })
	}
	wg.Wait()
	return ctx.Err()
}

// runWorkerLoop takes jobs from the queue one at a time and runs each to its
// end, until ctx ends. RunWorkerWithDeps runs several side by side; the claim
// (ClaimJob) admits one loop of any task per job.
func runWorkerLoop(ctx context.Context, deps *WorkerDeps) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		jobID, ack, nack, err := deps.Queue.Dequeue(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.WarnContext(ctx, "dequeue error", "error", err)
			sleepCtx(ctx, 2*time.Second)
			continue
		}

		// The loop's context gates Dequeue and nothing else. A job already in
		// flight runs on its own context, detached from the shutdown signal and
		// bounded by the drain grace, so SIGTERM lets it finish rather than
		// failing it with context.Canceled and leaving the row for the
		// fifteen-minute sweeper on another instance.
		//
		// Seed the job ID as the correlation ID so every log line emitted while
		// processing this job carries request_id=<jobID>, the same ID a user
		// sees for the job/run, and any Sentry capture is tagged with it.
		runCtx, stopDrain := drainableJobContext(ctx, deps.drainGrace())
		jobCtx := observe.WithRequestID(runCtx, jobID)
		// Bookkeeping outlives the shutdown signal too: the row, the broker
		// message and the summons must agree even as the process goes away.
		postCtx := observe.WithRequestID(context.WithoutCancel(ctx), jobID)

		queueLabel := deps.QueueName
		if queueLabel == "" {
			queueLabel = "translation"
		}
		jobStart := time.Now()
		observe.JobsInFlight.WithLabelValues(queueLabel).Inc()
		// One transaction per job. The worker carries the same traces sample
		// rate as the server and, until this, produced nothing: a convergence
		// run that took an hour was exactly as invisible as the 22-second
		// dashboard that prompted instrumenting the HTTP side (#2105, #2109).
		//
		// Named by the QUEUE, not the job: the id is already the correlation
		// tag Transaction reads off the context, and a per-job name would
		// aggregate nothing.
		traceCtx, endTrace := observe.Transaction(jobCtx, "queue.task", queueLabel)
		// A panic in the job's own work is handled inside, as a failure of the
		// job. One raised outside it, around the claim or the bookkeeping, ends
		// here, and the stale-job sweeper picks the row up.
		processErr := containWork(traceCtx, queueLabel, func(ctx context.Context) error {
			return processJobWithDeps(ctx, deps, jobID)
		})
		endTrace(processErr)
		observe.JobsInFlight.WithLabelValues(queueLabel).Dec()
		stopDrain()
		if processErr != nil {
			if errors.Is(processErr, errHeldByShare) {
				observe.JobsProcessedTotal.WithLabelValues(queueLabel, "held").Inc()
				// Held by the workspace's share: the row is still queued and
				// nothing was spent. Send the job again after a short delay as
				// a fresh message and delete this one, so the hold counts
				// nothing towards the queue's dead-letter limit and the
				// message is not hidden for the visibility timeout.
				if eqErr := enqueueAfter(postCtx, deps.Queue, jobID, deps.holdDelay()); eqErr != nil {
					slog.WarnContext(postCtx, "job held at its workspace's share; re-enqueue failed, nacking instead",
						"job_id", jobID, "enqueue_error", eqErr)
					nack()
				} else {
					slog.DebugContext(postCtx, "job held at its workspace's share", "job_id", jobID)
					ack()
				}
				continue
			}
			if errors.Is(processErr, errSkippedInBatch) {
				observe.JobsProcessedTotal.WithLabelValues(queueLabel, "skipped").Inc()
				// Stopped before its AI step for another job's refusal: the
				// row is failed with that refusal's class, and the run that
				// queued it reports the refusal once.
				ack()
				continue
			}
			if de, ok := errors.AsType[*deferredError](processErr); ok {
				observe.JobsProcessedTotal.WithLabelValues(queueLabel, "deferred").Inc()
				// Parked on a known-down dependency. Re-enqueue with a delay
				// matched to the breaker's cooldown, so the redelivery arrives
				// when a probe is due rather than immediately, an outage must
				// not turn into a queue-spinning hot loop. Same fresh-message
				// rationale as the transient path: never trust nack() to
				// reproduce a delivery whose visibility may already have lapsed.
				if eqErr := enqueueAfter(postCtx, deps.Queue, jobID, de.retryAfter); eqErr != nil {
					slog.WarnContext(postCtx, "job deferred; re-enqueue failed, nacking instead",
						"job_id", jobID, "dependency", de.dependency, "enqueue_error", eqErr)
					nack()
				} else {
					slog.InfoContext(postCtx, "job deferred until dependency recovers",
						"job_id", jobID, "dependency", de.dependency,
						"retry_after", de.retryAfter.Round(time.Second).String())
					ack()
				}
				continue
			}
			if _, ok := errors.AsType[*transientError](processErr); ok {
				observe.JobsProcessedTotal.WithLabelValues(queueLabel, "transient").Inc()
				// Transient upstream failure with retry budget left:
				// processJobWithDeps has already reset the row to 'queued'.
				//
				// A job that ran past the broker AckWait may already have been
				// redelivered to a peer worker, which saw 'processing' and ACKed
				// the message away. A nack() then strands the row in 'queued'
				// with no message, and the sweeper recovers only 'processing'
				// rows. So publish a FRESH message and ACK this one; ClaimJob
				// dedups a stray redelivery. nack() is the fallback when the
				// enqueue fails.
				if eqErr := enqueueAfter(postCtx, deps.Queue, jobID, retryDelay(processErr)); eqErr != nil {
					slog.WarnContext(postCtx, "job transient failure; re-enqueue failed, nacking instead",
						"job_id", jobID, "error", processErr, "enqueue_error", eqErr)
					nack()
				} else {
					slog.WarnContext(postCtx, "job transient failure; re-enqueued fresh message for retry",
						"job_id", jobID, "error", processErr)
					ack()
				}
				continue
			}
			if resilience.ClassifyFailure(processErr, true) == resilience.FailurePlatformAI {
				// The AI service refused it for a reason that is no item's:
				// every job meets it, so it is the outage's alert (one per
				// outage, AIOutageStore.ClaimAlert), not one event per job.
				slog.WarnContext(postCtx, "job failed: the AI service is unavailable", "job_id", jobID, "error", processErr)
			} else if errors.Is(processErr, resilience.ErrNeedsCredits) {
				// The workspace's credits are spent: its own state, not a
				// fault. The run holds the rest of the work.
				slog.InfoContext(postCtx, "job stopped: the workspace is out of credits", "job_id", jobID)
			} else if errors.Is(processErr, resilience.ErrReadOnly) {
				slog.InfoContext(postCtx, "job stopped: the workspace is read-only", "job_id", jobID)
			} else {
				slog.ErrorContext(postCtx, "job failed", "job_id", jobID, "error", processErr)
				// Permanent failure (or exhausted retries): report to Sentry, tagged
				// with the job ID so it resolves from the client-visible reference.
				// A panic was reported with its stack when it was caught.
				if !panicked(processErr) {
					observe.CaptureError(processErr, jobID, map[string]string{"kind": "job", "job_id": jobID})
				}
			}
			observe.ObserveJob(queueLabel, "failed", jobStart)
			// …and tell the people waiting on it. This is the one branch that
			// has ruled out both retry and deferral, so it fires once per job
			// rather than once per attempt, the difference between a summons
			// and a burst of mail on a flaky provider.
			_ = observe.Contain(postCtx, "job failure event", func() error {
				announceJobFailure(postCtx, deps, jobID, processErr)
				return nil
			})
		} else {
			observe.ObserveJob(queueLabel, "success", jobStart)
		}
		// Success, permanent failure, or exhausted retries: processJobWithDeps
		// has recorded the terminal status in the DB, so ACK to drop the
		// message. Nacking here would cause infinite redelivery of a job that
		// will never succeed.
		ack()
	}
}

func processJobWithDeps(ctx context.Context, deps *WorkerDeps, jobID string) error {
	// Atomically claim the job (queued → processing) and take the lease. If
	// another worker already claimed it, skip without error. This prevents
	// double-processing when multiple workers dequeue the same job ID. The
	// returned epoch is our lease token: it invalidates our writes if the job is
	// later swept and re-claimed by a fresh worker.
	//
	// The claim also keeps the job's workspace to its share of the workers
	// while another workspace waits (fair_share.go); a held job is sent again.
	share, err := deps.JobStore.ClaimJobWithinShare(ctx, jobID, deps.workspaceShare())
	if err != nil {
		return fmt.Errorf("claim job: %w", err)
	}
	if share.Held {
		if share.Resend != "" {
			// A job of another workspace held this claim and has not been
			// seen for a while: its message may be missing, so send it
			// again. A duplicate finds the job taken.
			if eqErr := deps.Queue.Enqueue(context.WithoutCancel(ctx), share.Resend); eqErr != nil {
				slog.WarnContext(ctx, "sending a waiting job again failed", "job_id", share.Resend, "error", eqErr)
			}
		}
		return errHeldByShare
	}
	claimed, epoch := share.Claimed, share.Epoch
	if !claimed {
		slog.DebugContext(ctx, "job already claimed, skipping", "job_id", jobID)
		return nil
	}

	job, err := deps.JobStore.GetJob(ctx, jobID)
	if err != nil {
		return fmt.Errorf("load job: %w", err)
	}

	// Route sync-push jobs to the dedicated handler.
	if job.ItemName == "__sync_push__" {
		return containHandler(ctx, deps, job, epoch, func(ctx context.Context) error {
			return processSyncPushJob(ctx, deps, job, epoch)
		})
	}

	// Route durable forge-ingest jobs (webhook/bind-triggered source ingests)
	// to the dedicated handler. They carry no AI work, so the quota check and
	// translation pipeline below do not apply.
	if job.IsForgeIngest() {
		return containHandler(ctx, deps, job, epoch, func(ctx context.Context) error {
			return processForgeIngestJob(ctx, deps, job, epoch)
		})
	}

	// Route model recommendation sweeps (measured steerability) to the
	// dedicated handler. Sweeps are platform QC on the platform key: their
	// usage is recorded (operation "model_sweep") but they bypass the
	// customer-facing quota gate below and never deduct credits.
	if job.IsModelSweep() {
		return containHandler(ctx, deps, job, epoch, func(ctx context.Context) error {
			return processModelSweepJob(ctx, deps, job, epoch)
		})
	}

	// Route project-wide checks to their handler. They run no AI work, so
	// the quota check below does not apply.
	if job.IsProjectCheck() {
		return containHandler(ctx, deps, job, epoch, func(ctx context.Context) error {
			return processProjectCheckJob(ctx, deps, job, epoch)
		})
	}

	// A draft job of the same item and language that tried to start while
	// this one ran waited; it starts once this one has ended.
	defer enqueueQueuedDraftSiblings(context.WithoutCancel(ctx), deps, job)

	emitLog(deps, job.StepID, "info",
		fmt.Sprintf("Translating %s for %s", job.ItemName, job.TargetLocale),
		map[string]string{"item": job.ItemName, "locale": job.TargetLocale, "model": job.Model})

	// Run the translation. Classify failures: a transient upstream error
	// (provider 5xx/429/529, timeout, network) is retried via the broker; a
	// permanent error (auth/validation/config, missing content) is failed now.
	if err := containWork(ctx, job.Kind(), func(ctx context.Context) error {
		return executeTranslationWithDeps(ctx, deps, job, epoch)
	}); err != nil {
		if errors.Is(err, errLeaseLost) {
			// The sweeper resurrected this job and a fresh worker owns it now.
			// Abandon quietly: do NOT mark failed (that would clobber the new
			// owner) and do NOT retry (the fresh delivery drives it). The loop
			// ACKs this stale delivery.
			slog.InfoContext(ctx, "job lease lost mid-run; abandoning to fresh owner",
				"job_id", jobID)
			return nil
		}
		// The drain grace ran out before the job finished. The provider call
		// comes back context.Canceled, which is permanent everywhere else, but
		// here it says only that this process is going away, which is nothing
		// the job did. Park it exactly like a dependency outage: back to
		// 'queued' without spending an attempt, re-enqueued as a fresh message,
		// and resumed by the next worker at the chunk it reached.
		if ctx.Err() != nil {
			return deferInterruptedJob(ctx, deps, job, epoch)
		}
		if skip, ok := errors.AsType[*skippedInBatch](err); ok {
			return stopSkippedInBatch(ctx, deps, job, epoch, skip)
		}
		if errors.Is(err, errOverUsageLimit) {
			// The limit is the workspace's budget, so the failure carries its
			// class: nothing downstream reads it as the work's own.
			if cerr := deps.JobStore.SetErrorClass(ctx, jobID, string(resilience.FailureUsageLimit), false); cerr != nil {
				slog.WarnContext(ctx, "recording the failure's class failed", "job_id", jobID, "error", cerr)
			}
			_, _ = deps.JobStore.FailJob(ctx, jobID, epoch, "workspace AI quota exceeded")
			return fmt.Errorf("workspace %s quota exceeded: %w", job.WorkspaceSlug, resilience.ErrUsageLimit)
		}
		// Whose the failure is, decided here from the error's types while
		// they are still in hand, and written before any write below can make
		// the job failed, so whoever reads the failure reads its class too.
		class := resilience.ClassifyFailure(err, job.IsPlatformProvider())
		if cerr := deps.JobStore.SetErrorClass(ctx, jobID, string(class), resilience.IsProviderQuota(err)); cerr != nil {
			slog.WarnContext(ctx, "recording the failure's class failed", "job_id", jobID, "error", cerr)
		}
		// A circuit breaker rejected the call before it reached the provider.
		// Defer the job without consuming a retry attempt.
		if d := deferralFor(err); d != nil {
			deferred, derr := deps.JobStore.DeferJob(ctx, jobID, epoch, deps.maxJobDeferrals(),
				"deferred: "+d.dependency+" unavailable")
			if derr != nil {
				slog.WarnContext(ctx, "defer bookkeeping failed", "job_id", jobID, "error", derr)
			}
			if !deferred && supersededMeanwhile(ctx, deps, jobID) {
				return nil // a newer job of the item and language is queued
			}
			if deferred {
				observe.JobsDeferredTotal.WithLabelValues(deps.queueLabel(), d.dependency).Inc()
				emitLog(deps, job.StepID, "warn",
					"Waiting for "+d.dependency+" to recover; this job is queued and will resume automatically.",
					map[string]string{"item": job.ItemName, "locale": job.TargetLocale, "dependency": d.dependency})
				return d
			}
			// Deferral budget exhausted: DeferJob marked the job failed.
			suspectOutage(ctx, deps.Outage, job.ID, class, err)
			emitLog(deps, job.StepID, "error",
				d.dependency+" did not recover; giving up on this job.",
				map[string]string{"item": job.ItemName, "locale": job.TargetLocale, "dependency": d.dependency})
			return err
		}
		if isTransientError(err) {
			retry, rerr := deps.JobStore.RetryOrFail(ctx, jobID, epoch, deps.maxJobAttempts(), err.Error())
			if rerr != nil {
				slog.WarnContext(ctx, "retry bookkeeping failed", "job_id", jobID, "error", rerr)
			}
			if !retry && supersededMeanwhile(ctx, deps, jobID) {
				return nil // a newer job of the item and language is queued
			}
			if retry {
				emitLog(deps, job.StepID, "warn",
					"Transient error, retrying: "+err.Error(),
					map[string]string{"item": job.ItemName, "locale": job.TargetLocale})
				// Signal the loop to NAK; the row is back in 'queued'.
				return &transientError{err: err}
			}
			// Retry budget exhausted: RetryOrFail marked the job failed.
			suspectOutage(ctx, deps.Outage, job.ID, class, err)
			emitLog(deps, job.StepID, "error",
				"Translation failed after retries: "+err.Error(),
				map[string]string{"item": job.ItemName, "locale": job.TargetLocale})
			return err
		}
		// Epoch-guarded terminal write: a stale worker's permanent error must
		// not overwrite a fresh owner's run.
		owner, ferr := deps.JobStore.FailJob(ctx, jobID, epoch, err.Error())
		if ferr != nil {
			slog.WarnContext(ctx, "failure bookkeeping failed", "job_id", jobID, "error", ferr)
		} else if !owner {
			slog.InfoContext(ctx, "job lease lost; leaving fresh owner's run untouched",
				"job_id", jobID)
			return nil
		}
		suspectOutage(ctx, deps.Outage, job.ID, class, err)
		if class == resilience.FailureNeedsCredits {
			emitLog(deps, job.StepID, "warn", resilience.ReasonNeedsCredits,
				map[string]string{"item": job.ItemName, "locale": job.TargetLocale})
			return err
		}
		if class == resilience.FailureReadOnly {
			emitLog(deps, job.StepID, "warn", err.Error(),
				map[string]string{"item": job.ItemName, "locale": job.TargetLocale})
			return err
		}
		emitLog(deps, job.StepID, "error",
			"Translation failed: "+err.Error(),
			map[string]string{"item": job.ItemName, "locale": job.TargetLocale})
		return err
	}

	// Mark as completed, under the lease, like every other terminal write. A
	// worker whose lease was taken must not report success: the sweeper's fresh
	// owner is still running the job, and a cancellation is a decision this
	// write would quietly undo.
	owner, err := deps.JobStore.CompleteJob(ctx, jobID, epoch)
	if err != nil {
		return fmt.Errorf("set completed: %w", err)
	}
	if !owner {
		slog.InfoContext(ctx, "job lease lost before completion; leaving the row as it stands",
			"job_id", jobID)
		return nil
	}

	emitLog(deps, job.StepID, "info",
		fmt.Sprintf("Completed %s for %s: %d blocks, %d tokens",
			job.ItemName, job.TargetLocale, job.DoneBlocks, job.TokensUsed),
		map[string]string{"item": job.ItemName, "locale": job.TargetLocale,
			"blocks": strconv.Itoa(job.DoneBlocks), "tokens": strconv.Itoa(job.TokensUsed)})

	return nil
}

// suspectOutage asks for a probe of the platform's AI service when a job has
// failed for good on an account-level refusal of the platform's key. It is
// called only once the retries and deferrals are spent, and it opens nothing
// itself: one job is one tenant's request, and only the probe the service
// refuses the same way opens the outage (see AIOutageStore).
func suspectOutage(ctx context.Context, outage *AIOutageStore, jobID string, class resilience.FailureClass, err error) {
	if class != resilience.FailurePlatformAI || outage == nil {
		return
	}
	if serr := outage.Suspect(context.WithoutCancel(ctx), err.Error()); serr != nil {
		slog.WarnContext(ctx, "recording a suspected AI outage failed", "job_id", jobID, "error", serr)
	}
}

// suspectOutageOfTermWork is suspectOutage for an extraction, a scan or a job that
// proposes terms. Their failures on the workspace's own provider are marked
// (ownProviderFailure), and every other provider failure is the platform's.
func suspectOutageOfTermWork(ctx context.Context, outage *AIOutageStore, jobID string, err error) {
	if _, own := ownProviderClass(err); own {
		return
	}
	suspectOutage(ctx, outage, jobID, resilience.ClassifyFailure(err, true), err)
}

// deferInterruptedJob parks a job whose worker was told to stop mid-run. The
// bookkeeping runs on a context detached from the one that carried the
// cancellation, because that one can no longer write.
func deferInterruptedJob(ctx context.Context, deps *WorkerDeps, job *TranslationJob, epoch int64) error {
	book := context.WithoutCancel(ctx)
	cause := errors.New("worker shutting down; job deferred to the next worker")
	deferred, derr := deps.JobStore.DeferJob(book, job.ID, epoch, deps.maxJobDeferrals(),
		"deferred: "+cause.Error())
	if derr != nil {
		slog.WarnContext(book, "shutdown defer bookkeeping failed", "job_id", job.ID, "error", derr)
	}
	if !deferred && supersededMeanwhile(book, deps, job.ID) {
		return nil // a newer job of the item and language is queued
	}
	if !deferred {
		// Out of deferral budget: DeferJob marked the job failed.
		emitLog(deps, job.StepID, "error",
			"Repeatedly interrupted by worker restarts; giving up on this job.",
			map[string]string{"item": job.ItemName, "locale": job.TargetLocale})
		return cause
	}
	observe.JobsDeferredTotal.WithLabelValues(deps.queueLabel(), "worker-shutdown").Inc()
	slog.InfoContext(book, "job parked by worker shutdown; re-enqueued for the next worker",
		"job_id", job.ID, "done_blocks", job.DoneBlocks, "total_blocks", job.TotalBlocks)
	emitLog(deps, job.StepID, "warn",
		"Paused by a worker restart; this job is queued and will resume automatically.",
		map[string]string{"item": job.ItemName, "locale": job.TargetLocale})
	return &deferredError{err: cause, dependency: "worker-shutdown"}
}

// maxRefusedListed bounds how many refused drafts a log line names, and
// maxRefusalRunes how much of each reason it carries. A job over a large
// document can refuse hundreds of units for one cause; the first few name it.
const (
	maxRefusedListed = 10
	maxRefusalRunes  = 200
)

// refusedDrafts names the first refused drafts with their reasons, for the run
// log by unit key and for the service log by block id, each bounded.
func refusedDrafts(failed []tools.FailedDraft) (units string, blocks []string) {
	shown := failed[:min(len(failed), maxRefusedListed)]
	unitList := make([]string, 0, len(shown)+1)
	blocks = make([]string, 0, len(shown)+1)
	for _, f := range shown {
		reason := f.Reason
		if r := []rune(reason); len(r) > maxRefusalRunes {
			reason = string(r[:maxRefusalRunes]) + "…"
		}
		unitList = append(unitList, f.UnitKey+": "+reason)
		blocks = append(blocks, f.BlockID+": "+reason)
	}
	if more := len(failed) - len(shown); more > 0 {
		unitList = append(unitList, fmt.Sprintf("and %d more", more))
		blocks = append(blocks, fmt.Sprintf("and %d more", more))
	}
	return strings.Join(unitList, "; "), blocks
}

func emitLog(deps *WorkerDeps, stepID, level, message string, data map[string]string) {
	if deps.LogFunc != nil && stepID != "" {
		deps.LogFunc(stepID, level, message, data)
	}
}

// errNoItem refuses a translation job that names no item and no block. Its
// read would be every block of the stream in one query, which no bound limits.
var errNoItem = errors.New("the translation job names no item")

func executeTranslationWithDeps(ctx context.Context, deps *WorkerDeps, job *TranslationJob, epoch int64) error {
	if job.ItemName == "" && job.RedraftBlock == "" {
		return errNoItem
	}
	if err := deps.BillingHooks.ReadOnly(ctx, job.WorkspaceID); err != nil {
		return err
	}
	// Lease heartbeat: while we translate, periodically refresh updated_at so a
	// slow-but-live job is never swept as stale (the primary defense against a
	// duplicate run). Runs until the function returns; a lost lease is caught
	// authoritatively by the per-chunk gate below (which stops before billing).
	stopHeartbeat := startLeaseHeartbeat(ctx, deps.JobStore, job.ID, epoch)
	defer stopHeartbeat()

	// The other jobs wait for this one's blocks from here until it sends them or
	// ends.
	shared := shareRequests(deps, job)
	defer shared.Leave()

	proj, err := deps.ContentStore.GetProject(ctx, job.ProjectID)
	if err != nil {
		return fmt.Errorf("get project: %w", err)
	}

	// The job's stream scopes both the read (target overlays hydrate from it)
	// and the writes below. Empty means "main", so stream-naive callers and
	// pre-stream rows keep their behavior.
	jobStream := job.Stream
	if jobStream == "" {
		jobStream = "main"
	}

	query := store.BlockQuery{
		ProjectID: job.ProjectID,
		Stream:    jobStream,
		ItemName:  job.ItemName,
		// A request then translates blocks that belong together.
		Order: store.BlockOrderDocument,
	}
	if err := checkRedraftAccess(ctx, deps.ContentStore, job, jobStream); err != nil {
		return err
	}
	// A re-draft reads its one block.
	if job.RedraftBlock != "" {
		query.IDs = []string{job.RedraftBlock}
	}
	storedBlocks, err := deps.ContentStore.GetBlocks(ctx, query)
	if err != nil {
		return fmt.Errorf("get blocks: %w", err)
	}

	// The requests show the blocks of the file beside those they translate.
	file := storedBlocks
	if job.RedraftBlock != "" {
		if file, err = aroundRedraft(ctx, deps.ContentStore, query, storedBlocks); err != nil {
			return err
		}
	}

	// The orchestrator spawns no job for an item with nothing to translate; this
	// is the hold of each text in it.
	if file, err = readyToDraft(ctx, deps.CheckBinding(proj.WorkspaceID), proj, jobStream, file); err != nil {
		return err
	}
	storedBlocks = file
	if job.RedraftBlock != "" {
		storedBlocks = slices.DeleteFunc(slices.Clone(file), func(sb *venue.StoredBlock) bool {
			return sb == nil || sb.Block == nil || sb.Block.ID != job.RedraftBlock
		})
	}

	srcLocale := proj.DefaultSourceLanguage
	tgtLocale := model.LocaleID(job.TargetLocale)

	// The item's decisions and draft marks in this language, read once for the
	// job. With the derivation each translation records, they decide which
	// blocks this locale still owes a draft (decisionLedger.needsDraft) and
	// which units this job stamps a draft mark on once it has written one.
	//
	// The filter sits here rather than inside the recycle pass because it holds
	// whether or not the project has a content memory: a job with no corpus to
	// recycle from still pays only for the units that are genuinely owed work.
	ledger := loadItemLedger(ctx, deps.ContentStore, job.ProjectID, jobStream, storedBlocks, tgtLocale)
	// A model's draft that fails the checks at its point is owed one
	// redraft per source revision, beside what the ledger owes.
	scope, scoped := readDraftScope(ctx, deps, job, jobStream)
	checkRedraft := newCheckRedrafts(ctx, deps, job, jobStream, tgtLocale)
	// An AI translation made with an older prompt is owed a new draft when
	// the project translates those again (OlderPromptRedraftBelow).
	olderPromptBelow := OlderPromptRedraftBelow(proj.Properties)
	unitByBlockID := make(map[string]*venue.StoredBlock, len(storedBlocks))
	owed := make([]*venue.StoredBlock, 0, len(storedBlocks))
	// The blocks owed a draft for a reason other than their source: a failed
	// check, an older prompt, a draft that changed protected text. They are
	// no content-memory candidates, which would hand back what they hold, and
	// go to the translator as they are.
	var redrafts []*model.Block
	for _, sb := range storedBlocks {
		// A block with no text to translate never holds a target, so the
		// ledger would read it as owed on every job, and the translator
		// skips it.
		if sb == nil || sb.Block == nil || !sb.Block.AsksForTranslation() {
			continue
		}
		// A re-draft is a person's request for a new draft of a block whose
		// decision may say it owes none.
		if job.RedraftBlock == "" && !ledger.needsDraft(sb, tgtLocale) {
			if !checkRedraft.owes(ctx, sb) && !madeWithOlderPrompt(sb.Block, tgtLocale, olderPromptBelow) &&
				!ChangedProtectedText(sb.Block, tgtLocale) {
				continue
			}
			redrafts = append(redrafts, sb.Block)
		}
		unitByBlockID[sb.Block.ID] = sb
		owed = append(owed, sb)
	}
	// A block whose source is inline codes alone gives the translator nothing
	// to draft. Its source is kept as its translation, as kapi keeps it, so
	// it is owed nothing more and counts toward no draft attempt.
	owed, nothing := splitNothingToDraft(owed)
	if err := writeSourceAsTarget(ctx, deps, job, proj, jobStream, nothing, tgtLocale); err != nil {
		return err
	}
	storedBlocks = owed

	// An overlay (#4487) whose drafting is off recycles from content memory
	// and drafts nothing: no AI provider is called for it, whatever queued
	// the job. Its recycling is no draft attempt. A recycle-only job, queued
	// while an AI budget gate refused drafting, is handled the same way.
	overlay, err := DraftsNothing(ctx, deps.ContentStore, job.ProjectID, jobStream)
	if err != nil {
		return fmt.Errorf("read the job's stream: %w", err)
	}
	recycleOnly := overlay || job.RecycleOnly

	// An item and language whose drafts kept leaving it owing work is left to
	// a person: this job drafts nothing. Otherwise the job is one attempt,
	// recorded when it has drafted (attempt.finish).
	attempt := beginDraftAttempt(deps, job, jobStream, scope, scoped && !recycleOnly, len(owed))
	if attempt.needsPerson {
		emitLog(deps, job.StepID, "info",
			"This file is left for a person to translate in this language, so no draft was made.",
			map[string]string{"item": job.ItemName, "locale": job.TargetLocale})
		return nil
	}
	if n := len(checkRedraft.failing); n > 0 {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("%d translations fail the checks, so each is drafted once more with what failed.", n),
			map[string]string{"rechecked": strconv.Itoa(n)})
	}
	if checkRedraft.blocked > 0 {
		emitLog(deps, job.StepID, "warn",
			fmt.Sprintf("%d translations fail the checks only because %s. A new draft cannot change that, so they are not drafted again.", checkRedraft.blocked, checkRedraft.checks.VoiceUnresolved),
			map[string]string{"item": job.ItemName, "locale": job.TargetLocale, "blocked": strconv.Itoa(checkRedraft.blocked)})
	}

	// What governs the translation, read once before the job recycles or drafts
	// anything (GoverningContext). A context that cannot be read ends the
	// attempt here: what earlier attempts wrote stays, no model is called, and
	// the queue delivers the job again.
	var binding TranslateBinding
	var governs GoverningContext
	if len(storedBlocks) > 0 {
		if binding, governs, err = jobGoverningContext(ctx, deps, job, proj); err != nil {
			return fmt.Errorf("%w, so the job stopped before it drafted anything; try again", err)
		}
	}

	// The drafts this job writes go through the stream's change service, as
	// the tool that produced them: the state each block was read in is
	// recorded before the recycle pass and the translate tool change it.
	producer := changes.NewProducer(deps.ContentStore, proj, jobStream, nil, deps.publishChange)
	producer.Read(storedBlocks)
	holdRedraftAccess(producer, job)
	// A re-draft cleared for review permission may replace the approved
	// wording of the one edition it names, at translated at most. Any other
	// re-draft keeps an approved translation, as every tool draft does.
	if job.RedraftBlock != "" && job.RedraftCleared {
		if k, err := model.ParseEditionKey(job.RedraftEdition); err == nil && k.Locale != "" {
			producer.Redraft(job.RedraftBlock, k)
		}
	}

	toDraft := storedBlocks
	var recycled []*model.Block

	totalBlocks := len(storedBlocks)
	if err := deps.JobStore.UpdateJobProgress(ctx, job.ID, epoch, 0, totalBlocks); err != nil {
		return fmt.Errorf("set total blocks: %w", err)
	}

	// Reuse eligible exact and near-exact content-memory matches before AI
	// translation, matching the built-in translate flow. Persist reused targets
	// immediately and pass the remaining blocks to AI. memoryFilled records the
	// reused block count.
	memoryFilled := 0
	tm := resolveJobMemory(deps, job)
	// A re-draft asks for a new answer: recycling would hand back the one the
	// block holds.
	if tm != nil && job.RedraftBlock == "" {
		res, rerr := recycleBlocks(ctx, tm, storedBlocks, srcLocale, tgtLocale, ledger, governs.TermRules)
		if rerr != nil {
			// A content memory failure must never block the paid translation path: fall
			// back to translating everything, exactly as before.
			slog.WarnContext(ctx, "content memory recycle failed; falling back to AI-only", "job_id", job.ID, "error", rerr)
		} else {
			memoryFilled, recycled = res.memoryCount, res.filled
			if len(res.filled) > 0 {
				filled, err := producer.Commit(ctx, "memory-translate", res.filled)
				if err != nil {
					return fmt.Errorf("store recycled blocks: %w", err)
				}
				recordDraftMarks(ctx, deps.ContentStore, job.ProjectID, jobStream, ledger, unitByBlockID, filled, tgtLocale)
				emitLog(deps, job.StepID, "info",
					fmt.Sprintf("Recycled %d block(s) from content memory (skipping AI)", memoryFilled),
					map[string]string{"via_memory": strconv.Itoa(memoryFilled)})
			}
			// Rebuild the stored-block slice for the AI loop as the remainder,
			// only genuinely-new segments cost credits. StoredBlock carries more
			// than the Block, so re-query the remainder by ID to keep the slice
			// shape (StoredBlock) the chunk loop expects.
			// The redrafts are no recycle candidates: they go to the
			// translator as they are.
			storedBlocks = filterStoredByRemainder(storedBlocks, append(res.remainder, redrafts...))
			totalBlocks = len(storedBlocks)
		}
	}

	// An overlay's job, and a recycle-only one, ends with its recycling: what
	// content memory did not cover stays untranslated, and no provider is
	// called. The job's total_blocks, recorded before recycling, less its
	// via_memory is what memory could not answer.
	if recycleOnly {
		if err := deps.JobStore.UpdateJobMemorySplit(ctx, job.ID, epoch, memoryFilled, 0); err != nil {
			slog.WarnContext(ctx, "record content memory/AI split failed", "job_id", job.ID, "error", err)
		}
		if totalBlocks > 0 {
			why := "this stream is an overlay whose drafting is off"
			if !overlay {
				why = "drafting waits for the workspace's AI budget"
			}
			emitLog(deps, job.StepID, "info",
				fmt.Sprintf("%d block(s) are left untranslated: %s.", totalBlocks, why),
				map[string]string{"item": job.ItemName, "locale": job.TargetLocale, "untranslated": strconv.Itoa(totalBlocks)})
		}
		return nil
	}

	// Which provider the job runs on is known before anything below depends
	// on it.
	if totalBlocks > 0 {
		if err := settleProvider(ctx, deps, job); err != nil {
			return err
		}
	}

	// The monthly token quota is checked once content memory has recycled
	// what it holds, so a workspace over its limit still receives that. This
	// is the internal abuse cap (see jobs.QuotaStore), a hard ceiling to bound
	// runaway usage, not the user-facing credit ledger (bowrain/billing). It
	// applies to platform and BYO jobs alike; credit deduction (below, per
	// chunk) is platform-only. A job on a provider that costs nothing is not
	// refused.
	if totalBlocks > 0 && overUsageLimit(ctx, deps, job) {
		if err := deps.JobStore.UpdateJobMemorySplit(ctx, job.ID, epoch, memoryFilled, 0); err != nil {
			slog.WarnContext(ctx, "record content memory/AI split failed", "job_id", job.ID, "error", err)
		}
		return errOverUsageLimit
	}

	// Another job of the batch was refused for a reason this job would meet
	// too: what content memory held is kept, and no provider is called.
	if totalBlocks > 0 {
		if skip := refusedInBatch(ctx, deps.JobStore, job); skip != nil {
			if err := deps.JobStore.UpdateJobMemorySplit(ctx, job.ID, epoch, memoryFilled, 0); err != nil {
				slog.WarnContext(ctx, "record content memory/AI split failed", "job_id", job.ID, "error", err)
			}
			return skip
		}
	}

	// Each redraft for a failed check is recorded before it is drafted, so a
	// translation gets one per source revision however the job ends.
	checkRedraft.record(ctx)

	// Record content-memory and AI block counts for convergence progress.
	// aiFilled is the remainder processed by the AI loop below.
	if err := deps.JobStore.UpdateJobMemorySplit(ctx, job.ID, epoch, memoryFilled, totalBlocks); err != nil {
		slog.WarnContext(ctx, "record content memory/AI split failed", "job_id", job.ID, "error", err)
	}

	// Nothing left for AI (everything recycled or already translated): done.
	if totalBlocks == 0 {
		attempt.finish(ctx, false)
		return nil
	}

	// A voice or rules bound here that cannot be used leave the drafts without
	// them. The job's row says so, and the run that waits for the job says it
	// once for all of its jobs (LeftOutLine).
	if !slices.Equal(governs.LeftOut, job.LeftOut) {
		if err := deps.JobStore.UpdateJobLeftOut(ctx, job.ID, epoch, governs.LeftOut); err != nil {
			slog.WarnContext(ctx, "record what a job's drafts leave out failed", "job_id", job.ID, "error", err)
		}
	}

	// Where this attempt starts. Chunks persist as they complete, so an attempt
	// that died partway left finished translations behind and a done_blocks that
	// says how many, resuming there is what stops a retry from paying to
	// translate them again. Only a remainder of the same size can be resumed
	// into: the blocks are in the order of the file and the recycle pass
	// reshapes the slice, so a different total means the offsets no longer name
	// the same blocks, and the attempt starts over rather than guess.
	resumeFrom := 0
	if job.DoneBlocks > 0 && job.DoneBlocks < totalBlocks && job.TotalBlocks == totalBlocks {
		resumeFrom = job.DoneBlocks - job.DoneBlocks%translationProgressChunk
	}
	if resumeFrom > 0 {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Resuming at block %d of %d", resumeFrom+1, totalBlocks),
			map[string]string{"done": strconv.Itoa(resumeFrom), "total": strconv.Itoa(totalBlocks)})
	}

	// Reset the progress denominator to the AI remainder so a run that recycled
	// most of its blocks doesn't look stuck at N/original.
	if err := deps.JobStore.UpdateJobProgress(ctx, job.ID, epoch, resumeFrom, totalBlocks); err != nil {
		return fmt.Errorf("reset total blocks: %w", err)
	}

	// Resolve AI provider. resolved.Source (platform vs byo) is the hybrid-AI
	// billing gate consumed at the credit-deduction site below.
	resolved, err := resolveProvider(ctx, deps, job)
	if err != nil {
		return fmt.Errorf("resolve provider: %w", err)
	}
	prov := resolved.LLM

	cfg := jobTranslateConfig(ctx, job, binding, governs, storedBlocks)
	cfg.Document = documentOf(file, toDraft, recycled, ledger, tgtLocale)
	cfg.Shared = shared
	repeats := watchRepeats(&cfg.ReviewFeedback)
	checkRedraft.feedback(&cfg.ReviewFeedback, unitByBlockID)
	if n := len(cfg.ReviewFeedback.Units); n > 0 {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Drafting %d rejected units with the reviewers' reasons and notes", n),
			map[string]string{"rejected_units": strconv.Itoa(n)})
	}
	if cfg.Profile != nil || len(cfg.TermRules) > 0 {
		profileName := ""
		if cfg.Profile != nil {
			profileName = cfg.Profile.Name
		}
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Applying context: voice=%q, term rules=%d", profileName, len(cfg.TermRules)),
			map[string]string{"voice": profileName, "term_rules": strconv.Itoa(len(cfg.TermRules))})
	}
	translateTool := tools.NewAITranslateTool(prov, cfg)
	cfg.Document = nil // it has every block of the file
	revisions := shownRevisions(translateTool, file, storedBlocks, srcLocale)

	// Process blocks in progress-reporting chunks. The tool handles
	// internal batching + concurrency; we chunk for progress updates.
	const progressChunk = translationProgressChunk
	prevUsage := translateTool.TotalUsage()

	// What the chunk in hand has set aside of the workspace's quota. The
	// deferred release covers a chunk that panics.
	var reservation *chunkReservation
	defer func() { reservation.release(ctx) }()
	// And of its credits, which are released once the chunk is charged, or
	// when the job stops.
	var credits *billing.CreditReservation
	defer func() { credits.Release(ctx) }()
	// lastTokens is what the last chunk used, and the next one reserves at least
	// that: with a long voice or many terms a chunk uses more than its text suggests.
	lastTokens := 0

	for i := resumeFrom; i < totalBlocks; i += progressChunk {
		end := min(i+progressChunk, totalBlocks)
		chunk := storedBlocks[i:end]

		// A block whose source a push moved or removed since the job read it
		// is not sent, to translate or beside another. Its draft would not land,
		// because the commit requires the source it was read at, and the block
		// stays owed for the next pass.
		chunk, err = currentChunk(ctx, deps.ContentStore, query, translateTool, chunk, revisions, srcLocale)
		if err != nil {
			return fmt.Errorf("re-read chunk %d-%d: %w", i, end, err)
		}
		if len(chunk) == 0 {
			if err := deps.JobStore.UpdateJobProgress(ctx, job.ID, epoch, end, totalBlocks); err != nil {
				slog.WarnContext(ctx, "update progress failed", "job_id", job.ID, "error", err)
			}
			job.DoneBlocks = end
			job.TotalBlocks = totalBlocks
			continue
		}

		parts := storedBlocksToParts(chunk)
		_, beside := translateTool.BlocksAround(partsToBlocks(parts))
		reserve := quotaReserveTokens(chunk, beside)

		// A trial can end while the job runs.
		if err := deps.BillingHooks.ReadOnly(ctx, job.WorkspaceID); err != nil {
			return err
		}
		// A chunk on the platform's account is drafted only while the
		// workspace has credits that no other running work has reserved. The
		// chunks already drafted stay; the job stops here, and the run holds
		// the rest until credits are added.
		if resolved.SpendsCredits() {
			credits, err = deps.BillingHooks.ReserveTokens(ctx, job.WorkspaceID, job.ID, max(lastTokens, int(reserve)))
			if err != nil {
				return err
			}
		}

		// Set the chunk's tokens aside against the workspace's ceiling before
		// they are spent, so the jobs running at once cannot each spend the
		// same remainder. Given back once the chunk's usage is recorded. A
		// provider that costs nothing spends nothing to set aside.
		if resolved.Metered() {
			reservation, err = reserveChunkQuota(ctx, deps, job, reserve)
			if err != nil {
				return err
			}
		}

		outParts, err := runToolOnParts(ctx, translateTool, parts)
		if err != nil {
			reservation.release(ctx)
			return fmt.Errorf("translate chunk %d-%d: %w", i, end, err)
		}

		// Lease gate: only bill + persist this chunk while we still own the job.
		// If a (possibly slow) chunk let the sweeper resurrect the job and a
		// fresh worker re-claimed it (claim_epoch advanced), RenewLease reports
		// !owner: abandon before RecordUsage/DeductTokens so the fresh owner is
		// not double-charged. RenewLease also refreshes updated_at, so a live job
		// making steady chunk progress additionally never looks stale.
		owner, lerr := deps.JobStore.RenewLease(ctx, job.ID, epoch)
		if lerr != nil {
			reservation.release(ctx)
			return fmt.Errorf("renew lease: %w", lerr)
		}
		if !owner {
			reservation.release(ctx)
			return errLeaseLost
		}

		// Read actual token usage from the provider (via tool accumulator).
		// Fall back to estimate if the provider returned zero usage.
		currentUsage := translateTool.TotalUsage()
		chunkTokens := currentUsage.TotalTokens() - prevUsage.TotalTokens()
		chunkInput := currentUsage.InputTokens - prevUsage.InputTokens
		chunkOutput := currentUsage.OutputTokens - prevUsage.OutputTokens
		chunkReasoning := currentUsage.ReasoningTokens - prevUsage.ReasoningTokens
		prevUsage = currentUsage
		if chunkTokens <= 0 {
			chunkTokens = estimateTokens(chunk)
		}
		lastTokens = chunkTokens
		job.TokensUsed += chunkTokens
		if err := deps.JobStore.AddJobTokens(ctx, job.ID, chunkTokens); err != nil {
			slog.WarnContext(ctx, "the tokens of a job could not be recorded",
				"job_id", job.ID, "tokens", chunkTokens, "error", err)
		}

		// Record usage per chunk so quota is updated incrementally.
		//
		// Fail-open by policy: the tokens are already spent by the time this
		// runs, so a meter that is down must not also cost the customer the
		// translation. Fail-open is not fail-silent, though: the discarded
		// record is the only trace this spend ever leaves, so it is logged and
		// counted rather than dropped.
		//
		// A provider that costs nothing is not recorded: its tokens are
		// simulated or local, and counting them would spend the workspace's
		// quota on work that cost nobody anything.
		if deps.QuotaStore != nil && resolved.Metered() {
			if err := deps.QuotaStore.RecordUsage(ctx, AIUsageRecord{
				WorkspaceID:     job.WorkspaceID,
				ProjectID:       job.ProjectID,
				JobID:           job.ID,
				Model:           resolved.Model,
				Operation:       "translate",
				PromptTokens:    chunkInput,
				OutputTokens:    chunkOutput,
				TotalTokens:     chunkTokens,
				ReasoningTokens: chunkReasoning,
				NoCredits:       !resolved.SpendsCredits(),
			}); err != nil {
				observe.MeteringDiscarded(ctx, observe.MeterAITokens, float64(chunkTokens), err,
					"operation", "translate", "job_id", job.ID,
					"workspace", job.WorkspaceSlug, "model", resolved.Model)
			}
		}
		// The chunk's usage is recorded, so its reservation is given back;
		// in between the tokens counted twice, never not at all.
		reservation.release(ctx)

		// Deduct billing credits and report to Stripe Meters, but only for the
		// platform-held key (resolved.Source, the shared hybrid-AI gate from
		// resolveProvider). A workspace bring-your-own key still recorded usage
		// above (the ai_usage abuse cap) but burns NO credits (Epic 004).
		//
		// The reference id names the work: "<jobID>:<first block id of the
		// chunk>". A retried attempt covers whatever the job still owes, so
		// the same offset names other blocks the second time. Keyed on the
		// block, a chunk that is redone dedupes and a new one bills.
		if deps.BillingHooks != nil && job.WorkspaceID != "" && resolved.SpendsCredits() {
			deps.BillingHooks.DeductTokens(ctx, job.WorkspaceID, chunkTokens, "ai_translation",
				chunkBillingRef(job.ID, chunk, i))
		}
		credits.Release(ctx)

		// Commit this chunk's translations before its progress is recorded, so
		// done_blocks never claims more than the stream holds and a resumed
		// attempt cannot skip a block it never wrote.
		blocks := partsToBlocks(outParts)
		if len(blocks) > 0 {
			blocks, err = producer.Commit(ctx, "ai-translate", blocks)
			if err != nil {
				return fmt.Errorf("store blocks: %w", err)
			}
			if producer.AccessMoved() {
				return errRedraftAccess
			}
			// The stream home stamped each draft's basis on its edition; a
			// decided unit's row also gets the mark of the source it was
			// drafted against, so it waits on a reviewer rather than being
			// drafted again. A unit whose draft repeated a rejected one was
			// not drafted, and stays owed.
			recordDraftMarks(ctx, deps.ContentStore, job.ProjectID, jobStream, ledger, unitByBlockID,
				withoutFailedDrafts(repeats.without(blocks, unitByBlockID, tgtLocale), translateTool.FailedDrafts()), tgtLocale)
			checkRedraft.stillFailing(ctx, blocks)
			checkRedraft.draftedAgain(ctx, deps.DraftWork, blocks)
			// AI drafts do NOT enter the content memory. The corpus has one door
			// in, wording a decision approved (PromoteDecisionsToMemory), so a
			// guess can never be offered back as approved wording. Draft reuse
			// within a run is the block store's job: identical source means an
			// identical content hash, exact-match only, labeled for what it is.
		}

		// Update progress.
		if err := deps.JobStore.UpdateJobProgress(ctx, job.ID, epoch, end, totalBlocks); err != nil {
			slog.WarnContext(ctx, "update progress failed", "job_id", job.ID, "error", err)
		}
		job.DoneBlocks = end
		job.TotalBlocks = totalBlocks

		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Translated blocks %d-%d of %d (%d tokens)", i+1, end, totalBlocks, chunkTokens),
			map[string]string{"done": strconv.Itoa(end), "total": strconv.Itoa(totalBlocks)})
	}

	if failed := translateTool.FailedDrafts(); len(failed) > 0 {
		units, blocks := refusedDrafts(failed)
		emitLog(deps, job.StepID, "warn",
			fmt.Sprintf("No usable translation for %d blocks, which still need one: %s", len(failed), units),
			map[string]string{"failed_drafts": strconv.Itoa(len(failed))})
		slog.WarnContext(ctx, "translation drafts refused",
			"job_id", job.ID, "step_id", job.StepID, "project_id", job.ProjectID,
			"item", job.ItemName, "locale", job.TargetLocale,
			"refused", len(failed), "blocks", blocks)
	}

	if n := repeats.count(); n > 0 {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("%d drafts came back in wording a reviewer had rejected, so none of them was kept. Those units stay owed, and each such draft counts towards the stop after %d rejections.", n, tool.MaxRejections),
			map[string]string{"repeated_drafts": strconv.Itoa(n)})
	}

	if checkRedraft.failedAgain > 0 {
		emitLog(deps, job.StepID, "warn",
			fmt.Sprintf("%d translations were drafted once more and still fail %s, so they wait for review. A change to their source returns them to the loop.", checkRedraft.failedAgain, checkRedraft.failedCheck),
			map[string]string{"item": job.ItemName, "locale": job.TargetLocale, "check": checkRedraft.failedCheck, "held": strconv.Itoa(checkRedraft.failedAgain)})
	}

	attempt.finish(ctx, len(translateTool.FailedDrafts())+repeats.count() > 0)
	return nil
}

// sourceRevisionOf is the revision of the block's source: the one the store
// stamped, or, on a row that carries none, the one it would stamp. The project's
// source language keys it, as in the store, and not the language on the block,
// which the job sets on the blocks it holds.
func sourceRevisionOf(sb *venue.StoredBlock, source model.LocaleID) string {
	if sb.SourceRevision != "" {
		return sb.SourceRevision
	}
	return venue.SourceRevision(sb.Block, source)
}

// leaseRenewer is the lease-heartbeat surface shared by every leased job
// store (translation, context scan).
type leaseRenewer interface {
	RenewLease(ctx context.Context, id string, epoch int64) (owner bool, err error)
}

// startLeaseHeartbeat launches a goroutine that refreshes the job's updated_at
// on jobHeartbeatInterval while the caller holds the lease (epoch). It keeps a
// slow-but-live job from being swept as stale. The returned stop func blocks
// until the goroutine has fully exited, so the worker's goleak check stays
// green. Ownership loss is not acted on here (it only stops the heartbeat and
// logs), the per-chunk RenewLease gate is the authoritative place that halts
// billing/persistence, so cancellation semantics stay simple.
func startLeaseHeartbeat(ctx context.Context, store leaseRenewer, jobID string, epoch int64) func() {
	return startLeaseHeartbeatEvery(ctx, store, jobID, epoch, jobHeartbeatInterval)
}

// startLeaseHeartbeatEvery is startLeaseHeartbeat at an interval of its own.
func startLeaseHeartbeatEvery(ctx context.Context, store leaseRenewer, jobID string, epoch int64, every time.Duration) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				var owner bool
				err := observe.Contain(ctx, "lease heartbeat", func() (err error) {
					owner, err = store.RenewLease(ctx, jobID, epoch)
					return err
				})
				if err != nil {
					slog.WarnContext(ctx, "job lease heartbeat failed", "job_id", jobID, "error", err)
					continue
				}
				if !owner {
					// Lost the lease; stop refreshing. The per-chunk gate will
					// return errLeaseLost at the next boundary.
					slog.WarnContext(ctx, "job lease lost (heartbeat); will abandon at next chunk boundary",
						"job_id", jobID)
					return
				}
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

// jobProviderMetered reports, before the provider is built, whether a
// translation job runs on a provider whose calls count against the quota
// (aiprovider.IsMetered). Whatever cannot be read answers yes, so a lookup
// that fails leaves the quota check in place.
func jobProviderMetered(ctx context.Context, deps *WorkerDeps, job *TranslationJob) bool {
	if job.IsPlatformProvider() {
		platform := activePlatform(ctx, job.WorkspaceID, deps.Platform, deps.PlatformResolver)
		return platform == nil || aiprovider.IsMetered(aiprovider.ProviderID(platform.Provider))
	}
	if deps.ProviderStore == nil {
		return true
	}
	cfg, err := deps.ProviderStore.Resolve(ctx, job.WorkspaceID, job.ProviderConfigID)
	if err != nil {
		return true
	}
	return aiprovider.IsMetered(aiprovider.ProviderID(cfg.Type))
}

// settleProvider reads which provider a job runs on, for a job created while
// the server could not read it (WorkspaceProviderConfig). The job then has the
// provider config and the model it would have been created with: the
// workspace's own, or the platform's when the workspace saved none. A lookup
// that fails again is *ProviderUnreadError, and the job is tried again.
func settleProvider(ctx context.Context, deps *WorkerDeps, job *TranslationJob) error {
	if job.ProviderConfigID != WorkspaceProviderConfig || deps.ProviderStore == nil {
		return nil
	}
	cfg, err := deps.ProviderStore.Latest(ctx, job.WorkspaceID)
	switch {
	case errors.Is(err, bstore.ErrProviderConfigNotFound):
		job.ProviderConfigID = "platform"
	case err != nil:
		return providerUnread(ctx, job.WorkspaceID, err)
	default:
		job.ProviderConfigID, job.Model = cfg.ID, BYOModel(cfg)
	}
	return nil
}

// resolveProvider selects the job's LLM provider and billing source. An empty or
// platform ProviderConfigID uses the configured platform provider and consumes
// credits. A saved config is resolved within the job's workspace and uses its
// BYO key without consuming credits. Saved keys come from the workspace store.
func resolveProvider(ctx context.Context, deps *WorkerDeps, job *TranslationJob) (*ResolvedProvider, error) {
	if job.IsPlatformProvider() {
		platform := activePlatform(ctx, job.WorkspaceID, deps.Platform, deps.PlatformResolver)
		if platform == nil {
			return nil, errNoPlatformProvider
		}
		// Measured steerability (EV-4): when the workspace has NOT pinned a
		// model (customer model choice), prefer a fresh, qualifying measured
		// recommendation for this job's project+locale over the platform
		// default. The recommender itself enforces the model_sweeps.enabled
		// flag, the freshness bound, the adherence floor, and that the model is
		// still ctrl-enabled, all disabled paths fall through to the previous
		// resolution unchanged.
		if deps.ModelRecommender != nil && !platform.ModelPinned {
			if rec, ok := deps.ModelRecommender.RecommendedModel(ctx, job.ProjectID, job.TargetLocale); ok && rec != "" {
				p := *platform
				p.Model = rec
				platform = &p
				slog.DebugContext(ctx, "platform model resolved from measured recommendation",
					"job_id", job.ID, "project", job.ProjectID, "locale", job.TargetLocale, "model", rec)
			}
		}
		prov, _, err := platform.Build(job.Model)
		if err != nil {
			return nil, err
		}
		return &ResolvedProvider{
			LLM:      prov,
			Source:   ProviderSourcePlatform,
			Provider: aiprovider.ProviderID(platform.Provider),
			Model:    platform.ModelFor(job.Model),
		}, nil
	}

	// Per-workspace BYO provider: resolve the saved config (with its sealed key
	// decrypted) from Postgres, scoped strictly to this job's durable billing
	// workspace id (now persisted on the job). Slug is deliberately not used: it
	// is mutable and reusable, so it must never authorize secret retrieval.
	if deps.ProviderStore == nil {
		return nil, errors.New("per-workspace provider store not configured; " +
			"cannot resolve saved provider config " + job.ProviderConfigID)
	}
	cfg, err := deps.ProviderStore.Resolve(ctx, job.WorkspaceID, job.ProviderConfigID)
	if errors.Is(err, bstore.ErrProviderConfigNotFound) {
		return nil, fmt.Errorf("resolve provider config %q: %w", job.ProviderConfigID, err)
	}
	if err != nil {
		return nil, providerUnread(ctx, job.WorkspaceID, fmt.Errorf("resolve provider config %q: %w", job.ProviderConfigID, err))
	}
	if err := deps.PseudoAI.CheckProvider(cfg.Type, job.WorkspaceID); err != nil {
		return nil, err
	}

	model := cmp.Or(cfg.Model, job.Model, defaultModelOf(aiprovider.ProviderID(cfg.Type)))
	// The workspace's own key is paced under limits of its own, never the
	// platform's.
	prov, err := newLimitedProvider(aiprovider.ProviderID(cfg.Type), aiprovider.Config{
		APIKey:  cfg.APIKey,
		Model:   model,
		BaseURL: cfg.BaseURL,
	}, BYORateKey(cfg.ID))
	if err != nil {
		return nil, fmt.Errorf("build provider %q: %w", cfg.Type, err)
	}
	return &ResolvedProvider{
		LLM:      prov,
		Source:   ProviderSourceBYO,
		Provider: aiprovider.ProviderID(cfg.Type),
		Model:    model,
	}, nil
}

// estimateTokens provides a rough token count estimate for a batch of blocks.
// Uses ~4 characters per token as a heuristic (covers source + target).
func estimateTokens(blocks []*venue.StoredBlock) int {
	totalChars := 0
	for _, sb := range blocks {
		if sb.Block == nil {
			continue
		}
		if src, _ := sb.Block.Edition(sb.Block.Authoritative(model.AuthorityPolicy{})); len(src.Runs) > 0 {
			totalChars += len(sb.Block.SourceText()) * 2 // source + target estimate
		}
	}
	return totalChars / 4
}

// jobTranslateConfig builds the AI translate tool config for a translation job:
// the locale/batching plumbing this queue decides, and the governing context
// the job resolved, through the shared assembly (BuildTranslateConfig), so a
// queued translation and an interactive one carry the same voice, terminology,
// protected terms, content memory, neighbourhood and point.
func jobTranslateConfig(ctx context.Context, job *TranslationJob, b TranslateBinding, g GoverningContext, blocks []*venue.StoredBlock) tools.AITranslateConfig {
	concurrency := 5
	if job.Concurrency > 0 {
		concurrency = job.Concurrency
	}

	b.BatchSize = job.BatchSize
	b.BatchConcurrency = concurrency
	b.Blocks = blocks
	cfg := BuildTranslateConfig(ctx, b, g)
	// A request has as many blocks as the model can reply to, up to this number,
	// unless the job sets how many.
	cfg.MaxBlocks = translationRequestBlocks
	return cfg
}

// shareRequests adds the job to those that can put their blocks in one request:
// the jobs of a stream and language that run at the same time on the same
// provider. The translate tool compares the voice, the terms and the limits
// (tools.SharedRequests).
//
// A re-draft shares none, because a person waits for it. Neither does a job whose
// provider is not known yet (settleProvider).
func shareRequests(deps *WorkerDeps, job *TranslationJob) *tools.SharedFile {
	if job.RedraftBlock != "" || job.ProviderConfigID == WorkspaceProviderConfig {
		return nil
	}
	provider := job.ProviderConfigID
	if job.IsPlatformProvider() {
		provider = "platform"
	}
	return deps.requests.Join(tools.SharedPlace{
		Workspace: job.WorkspaceID,
		Project:   job.ProjectID,
		Stream:    jobStreamName(job),
		Language:  job.TargetLocale,
		Provider:  provider,
		Model:     job.Model,
	})
}

// jobGoverningContext is what a job's translation is bound to, and what governs
// it, resolved once.
func jobGoverningContext(ctx context.Context, deps *WorkerDeps, job *TranslationJob, proj *store.Project) (TranslateBinding, GoverningContext, error) {
	b, err := jobTranslateBinding(ctx, deps, job, proj)
	if err != nil {
		return b, GoverningContext{}, err
	}
	g, err := b.Resolve(ctx)
	return b, g, err
}

// jobTranslateBinding gathers what a job's translation is governed by: the
// stores the worker was wired with, the project it runs over, and the item
// whose collection places the content.
func jobTranslateBinding(ctx context.Context, deps *WorkerDeps, job *TranslationJob, proj *store.Project) (TranslateBinding, error) {
	b := TranslateBinding{
		Project:      proj,
		WorkspaceID:  job.WorkspaceID,
		ProjectID:    job.ProjectID,
		Stream:       jobStreamName(job),
		ItemName:     job.ItemName,
		TargetLocale: model.LocaleID(job.TargetLocale),
	}
	if deps == nil {
		return b, nil
	}
	b.Store = deps.ContentStore
	b.Voice = deps.VoiceStore
	b.WorkspaceDefault = deps.WorkspaceDefault
	b.Memory = resolveJobMemory(deps, job)
	tb, err := resolveJobTerms(deps, job)
	if err != nil {
		return b, b.TermsUnread(ctx, err)
	}
	b.Terms = tb
	return b, nil
}

// jobStreamName is the stream a job reads and writes. Empty means "main", so an
// old row and a stream-naive caller keep their behavior.
func jobStreamName(job *TranslationJob) string {
	if job == nil || job.Stream == "" {
		return "main"
	}
	return job.Stream
}

// ProjectDNTTerms reads the project's do-not-translate terms from settings
// (comma-separated in Properties["dnt_terms"]), product names, trademarks, and
// code identifiers that must survive verbatim into every target. The AI
// translate tool masks and restores these spans so they cannot be translated.
// Empty when unset.
//
// It is the single derivation shared by every server-side translation
// surface, the worker's jobs (jobTranslateConfig) and the synchronous editor
// translate in bowrain/server, so both protect identical terms.
func ProjectDNTTerms(proj *store.Project) []string {
	if proj == nil || proj.Properties == nil {
		return nil
	}
	raw := strings.TrimSpace(proj.Properties["dnt_terms"])
	if raw == "" {
		return nil
	}
	var terms []string
	for t := range strings.SplitSeq(raw, ",") {
		if t = strings.TrimSpace(t); t != "" {
			terms = append(terms, t)
		}
	}
	return terms
}

// readyToDraft keeps the blocks whose source is ready to be translated at the
// project's translate_after level. It is the per-block refinement of the
// orchestrator's item-level hold, so an item that is partly ready has only its
// ready texts translated, and it holds for a job no run asked for.
//
// A text a run settled at its present wording carries the answer. Any other is
// judged here, under the rules at its place, as the next run will judge it: a text
// that arrived since the run read the item is not sent unjudged. The verdict is
// for this job, and settling writes the stored one. A text whose rules cannot be
// read is left out. A block that is not translatable has no source to hold.
func readyToDraft(ctx context.Context, b PointCheckBinding, proj *store.Project, stream string, blocks []*venue.StoredBlock) ([]*venue.StoredBlock, error) {
	level := store.TranslateAfterFor(proj)
	if level == model.TranslateAfterNone {
		return blocks, nil
	}
	var rules *StreamChecks
	kept := blocks[:0:0]
	for _, sb := range blocks {
		if sb == nil || sb.Block == nil {
			continue
		}
		judged := sb
		if sb.Block.Translatable && !store.SourceSettled(sb) {
			if rules == nil {
				var err error
				if rules, err = NewStreamChecks(ctx, b, proj, stream); err != nil {
					return nil, fmt.Errorf("read the rules of the original: %w", err)
				}
			}
			own := *sb
			own.Block = sb.Block.CopyEditions(slices.Clone)
			own.Block.Properties, own.Block.Annotations = maps.Clone(sb.Block.Properties), maps.Clone(sb.Block.Annotations)
			rules.SettleSource(ctx, &own)
			judged = &own
		}
		if !sb.Block.Translatable || store.SourceReady(level, judged) {
			kept = append(kept, sb)
		}
	}
	return kept, nil
}

// SourceHeld reports whether a translation job leaves the block out because its
// source is not ready to be translated in the project.
func SourceHeld(ctx context.Context, b PointCheckBinding, proj *store.Project, stream string, sb *venue.StoredBlock) (bool, error) {
	kept, err := readyToDraft(ctx, b, proj, stream, []*venue.StoredBlock{sb})
	return len(kept) == 0, err
}

// storedBlocksToParts converts stored blocks to Part slice (same as editor.go).
func storedBlocksToParts(storedBlocks []*venue.StoredBlock) []*model.Part {
	parts := make([]*model.Part, 0, len(storedBlocks))
	for _, sb := range storedBlocks {
		parts = append(parts, &model.Part{
			Type:     model.PartBlock,
			Resource: sb.Block,
		})
	}
	return parts
}

// chunkBillingRef is the deduction's idempotency key: the job and the first
// block the chunk covers. offset is the fallback for a chunk whose first block
// carries no id, which no store-backed run produces.
func chunkBillingRef(jobID string, chunk []*venue.StoredBlock, offset int) string {
	if len(chunk) > 0 && chunk[0] != nil && chunk[0].Block != nil && chunk[0].Block.ID != "" {
		return jobID + ":" + chunk[0].Block.ID
	}
	return fmt.Sprintf("%s:%d", jobID, offset)
}

// publishChange announces a change set a job committed on the event bus, when
// the worker has one.
func (d *WorkerDeps) publishChange(_ context.Context, ev platev.Event) {
	if d.EventBus != nil {
		d.EventBus.Publish(ev)
	}
}

// partsToBlocks extracts model.Block objects from parts (same as editor.go).
func partsToBlocks(parts []*model.Part) []*model.Block {
	var blocks []*model.Block
	for _, pt := range parts {
		if pt.Type != model.PartBlock {
			continue
		}
		if block, ok := pt.Resource.(*model.Block); ok {
			blocks = append(blocks, block)
		}
	}
	return blocks
}

// runToolOnParts executes a tool on parts using channels (same as editor.go).
//
// Process runs in its own goroutine while the caller drains the output channel
// concurrently, so a fan-out tool that emits more parts than it consumes cannot
// deadlock on a bounded buffer.
func runToolOnParts(ctx context.Context, t tool.Tool, parts []*model.Part) ([]*model.Part, error) {
	return tool.RunOnParts(ctx, t, parts)
}

// sleepCtx sleeps for the duration or until ctx is cancelled.
func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// ProcessSyncPushJobForTest is an exported wrapper for testing the sync push worker.
func ProcessSyncPushJobForTest(ctx context.Context, deps *WorkerDeps, jobID string) error {
	claimed, epoch, err := deps.JobStore.ClaimJob(ctx, jobID)
	if err != nil || !claimed {
		return err
	}
	job, err := deps.JobStore.GetJob(ctx, jobID)
	if err != nil {
		return err
	}
	return processSyncPushJob(ctx, deps, job, epoch)
}

// withoutFailedDrafts returns blocks less those whose reply failed draft
// validation. Such a block carries no new draft, so it gets no draft mark and
// its unit stays owed.
func withoutFailedDrafts(blocks []*model.Block, failed []tools.FailedDraft) []*model.Block {
	if len(failed) == 0 {
		return blocks
	}
	skip := make(map[string]bool, len(failed))
	for _, f := range failed {
		skip[f.BlockID] = true
	}
	out := make([]*model.Block, 0, len(blocks))
	for _, b := range blocks {
		if b != nil && skip[b.ID] {
			continue
		}
		out = append(out, b)
	}
	return out
}

// DraftsNothing reports whether a project's stream is an overlay that drafts
// nothing (#4487, store.Stream.Drafts): content memory recycles what it
// holds there and no AI provider is called. An overlay whose drafting is on
// drafts like any stream, through the same jobs, credits, quota and rate
// limits. Errors are as IsOverlayStream's.
func DraftsNothing(ctx context.Context, cs store.ContentStore, projectID, stream string) (bool, error) {
	if cs == nil || stream == "" || stream == "main" {
		return false, nil
	}
	st, err := cs.GetStream(ctx, projectID, stream)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !st.Drafts(), nil
}

// IsOverlayStream reports whether a project's stream is an
// overlay (#4487). Main is never one, and a stream with no row is not one: an
// overlay's row is written before any content lands in it. Any other failure
// to read the row is an error, so a job never drafts on a stream it could not
// tell from an overlay.
func IsOverlayStream(ctx context.Context, cs store.ContentStore, projectID, stream string) (bool, error) {
	if cs == nil || stream == "" || stream == "main" {
		return false, nil
	}
	st, err := cs.GetStream(ctx, projectID, stream)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return st.IsOverlay(), nil
}

// errOverUsageLimit is what executeTranslationWithDeps returns for a job that
// recycled what content memory holds and stopped before its AI step because
// the workspace is over its monthly AI usage limit.
var errOverUsageLimit = errors.New("over the workspace's AI usage limit")

// overUsageLimit reports whether the job's workspace has used its monthly AI
// token quota, for a job on a provider that costs something. A check that
// fails lets the job through.
func overUsageLimit(ctx context.Context, deps *WorkerDeps, job *TranslationJob) bool {
	if deps.QuotaStore == nil || !jobProviderMetered(ctx, deps, job) {
		return false
	}
	remaining, err := deps.QuotaStore.CheckQuota(ctx, job.WorkspaceID)
	if err != nil {
		slog.WarnContext(ctx, "quota check failed", "workspace", job.WorkspaceSlug, "error", err)
		return false
	}
	return remaining <= 0
}
