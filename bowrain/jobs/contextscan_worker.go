package jobs

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/connector"
	"github.com/neokapi/neokapi/bowrain/contextscan"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/safehttp"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	corestorage "github.com/neokapi/neokapi/core/storage"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// ContextScanWorkerDeps holds dependencies for the brand-scan worker (epic 016).
type ContextScanWorkerDeps struct {
	Store ContextScanJobStore
	Queue Queue
	// BlobStore resolves the request's upload_keys (brand-scan upload
	// envelopes written by the server's uploads endpoint).
	BlobStore corestorage.BlobStore
	// Platform is the env-configured platform AI provider. A context scan
	// somebody starts always runs on it, so a nil Platform fails such a scan
	// with a clear error. Term work (a scan for terms, and a job that proposes
	// them) runs on it when the workspace has no provider of its own
	// (ProviderStore).
	Platform *PlatformProviderConfig
	// ProviderStore finds the AI provider a workspace saved for its own key.
	// Term work runs on it and uses no credits. Optional; nil runs every job on
	// the platform.
	ProviderStore WorkspaceProviderStore
	// PseudoAI lists the workspaces allowed a provider config of type
	// pseudo-ai ($BOWRAIN_PSEUDO_AI_WORKSPACES).
	PseudoAI PseudoAIAccess
	// PlatformResolver, when set, is consulted at job time for the current
	// platform provider config (overrides Platform when non-nil), so a runtime
	// change in ctrl takes effect without restarting the worker.
	PlatformResolver PlatformResolver
	// BillingHooks deducts platform credits for the scan's token usage.
	// Optional; nil (self-hosted / unbilled) disables credit deduction.
	BillingHooks *billing.UsageHooks
	// QuotaStore is the internal AI abuse cap (ai_usage / ai_quotas): scans
	// check the hard monthly token ceiling up front and record every phase's
	// usage, exactly like translation jobs, so brand scans are never invisible
	// to abuse detection. Distinct from the credit ledger (BillingHooks).
	// Optional; nil disables quota enforcement.
	QuotaStore QuotaStore
	// LogFunc emits structured step logs. Optional.
	// Signature: func(stepID, level, message string, data map[string]string).
	LogFunc func(stepID, level, message string, data map[string]string)
	// ContentStore reads the project a scan names (ContextScanRequest.Project).
	// Optional; nil skips the project source.
	ContentStore platstore.ContentStore
	// TermsResolver opens a workspace's terms store, where a project scan
	// files its candidates. Optional; nil leaves them in the result only.
	TermsResolver TermsResolver
	// TermProposals keeps the target terms a term-proposal job proposes. Such
	// a job fails before it asks the AI when it is nil.
	TermProposals *termproposal.Store
	// MaxJobAttempts bounds transient-failure retries before a job is failed.
	// Zero uses defaultMaxJobAttempts.
	MaxJobAttempts int
	// EventBus announces a completed term scan of a project
	// (EventContextScanCompleted), so the server can propose target terms for
	// what the scan left. Optional; nil announces nothing.
	EventBus platev.EventBus
	// Outage records a suspected AI outage when a job fails on the platform's
	// AI account. Optional; nil records nothing.
	Outage *AIOutageStore

	// formatRegistry backs the git connector's file parsing; built lazily.
	formatRegistryOnce sync.Once
	formatRegistry     *registry.FormatRegistry
}

func (d *ContextScanWorkerDeps) maxJobAttempts() int {
	if d.MaxJobAttempts > 0 {
		return d.MaxJobAttempts
	}
	return defaultMaxJobAttempts
}

func (d *ContextScanWorkerDeps) formats() *registry.FormatRegistry {
	d.formatRegistryOnce.Do(func() {
		reg := registry.NewFormatRegistry()
		formats.RegisterAll(reg)
		d.formatRegistry = reg
	})
	return d.formatRegistry
}

// brand-scan progress milestones (contract: 10 reading-sources,
// 40 assembling-corpus, 60 drafting-voice, 80 extracting-terms, 100 done).
const (
	contextScanProgressReading    = 10
	contextScanProgressAssembling = 40
	contextScanProgressDrafting   = 60
	contextScanProgressTerms      = 70
	contextScanProgressAxes       = 85
)

// contextScanTermChunkRunes bounds how much corpus text a single term-extract
// prompt carries; the corpus is split into chunks of this size.
const contextScanTermChunkRunes = 12000

// contextScanMaxTermChunks caps the number of term-extract calls per scan so a
// full 100k-rune corpus cannot fan out into unbounded provider spend.
const contextScanMaxTermChunks = 6

// Bounds on user-supplied brand-scan sources beyond the per-fetch caps, so a
// pathological source set cannot exhaust the worker's memory or disk before
// AssembleCorpus applies the contextScanCorpusMaxRunes truncation.
const (
	// contextScanSourceTextCapBytes bounds both the running total of text
	// gathered across all sources and the repository markdown concatenation.
	// A rune occupies at most four bytes, so this budget can never starve the
	// contextScanCorpusMaxRunes corpus cap.
	contextScanSourceTextCapBytes = 4 * contextScanCorpusMaxRunes

	// contextScanRepoMaxFiles caps how many matched repository files are parsed.
	contextScanRepoMaxFiles = 200

	// contextScanRepoMaxFileBytes caps a single repository file read into memory.
	contextScanRepoMaxFileBytes = 2 << 20 // 2 MiB
)

// contextScanBudgetSkipReason is the user-facing skip reason for sources left
// unread because earlier sources already filled the gather budget.
const contextScanBudgetSkipReason = "not read: earlier sources already filled the scan corpus"

// RunContextScanWorker runs the brand-scan worker loop. It blocks until ctx is
// cancelled. The loop mirrors RunWorkerWithDeps (the translation worker),
// including the transient-failure re-enqueue semantics, because brand scans
// carry the same lease/retry model.
func RunContextScanWorker(ctx context.Context, deps *ContextScanWorkerDeps) error {
	slog.InfoContext(ctx, "brand-scan worker started")
	defer slog.InfoContext(ctx, "brand-scan worker stopped")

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
			slog.WarnContext(ctx, "brand-scan dequeue error", "error", err)
			sleepCtx(ctx, 2*time.Second)
			continue
		}

		// One transaction per job, named by the queue so it aggregates; the job
		// id rides as the correlation tag, which is also what puts request_id
		// on this job's log lines.
		traceCtx, endTrace := observe.Transaction(observe.WithRequestID(ctx, jobID), "queue.task", "brand-scan")
		processErr := containWork(traceCtx, "brand-scan", func(ctx context.Context) error {
			return processContextScanJob(ctx, deps, jobID)
		})
		endTrace(processErr)
		if processErr != nil {
			if _, ok := errors.AsType[*transientError](processErr); ok {
				// Same rationale as the translation worker: publish a FRESH
				// message and ACK this delivery, falling back to NAK only when
				// the fresh enqueue fails (see RunWorkerWithDeps).
				if eqErr := enqueueAfter(ctx, deps.Queue, jobID, retryDelay(processErr)); eqErr != nil {
					slog.WarnContext(ctx, "brand-scan transient failure; re-enqueue failed, nacking instead",
						"job_id", jobID, "error", processErr, "enqueue_error", eqErr)
					nack()
				} else {
					slog.WarnContext(ctx, "brand-scan transient failure; re-enqueued fresh message for retry",
						"job_id", jobID, "error", processErr)
					ack()
				}
				continue
			}
			slog.ErrorContext(ctx, "brand-scan job failed", "job_id", jobID, "error", processErr)
		}
		ack()
	}
}

// processContextScanJob claims and executes one brand-scan job, mirroring
// processJobWithDeps' claim / lease-loss / transient-retry handling.
func processContextScanJob(ctx context.Context, deps *ContextScanWorkerDeps, jobID string) error {
	claimed, epoch, err := deps.Store.ClaimContextScanJob(ctx, jobID)
	if err != nil {
		return fmt.Errorf("claim brand-scan job: %w", err)
	}
	if !claimed {
		slog.DebugContext(ctx, "brand-scan job already claimed, skipping", "job_id", jobID)
		return nil
	}

	job, err := deps.Store.GetContextScanJob(ctx, jobID)
	if err != nil {
		return fmt.Errorf("load brand-scan job: %w", err)
	}

	// Check the monthly token quota before starting. This is the internal abuse
	// cap (see jobs.QuotaStore), a hard ceiling to bound runaway usage, not
	// the user-facing credit ledger; the route-level QuotaGuard checks only
	// credits, so without this pre-check a scan would bypass the abuse cap
	// entirely. Mirrors the translation worker's pre-check, which leaves out
	// work that costs nothing.
	if deps.QuotaStore != nil && contextScanCounted(ctx, deps, job) {
		remaining, qerr := deps.QuotaStore.CheckQuota(ctx, job.WorkspaceID)
		if qerr != nil {
			slog.WarnContext(ctx, "brand-scan quota check failed", "workspace", job.WorkspaceSlug, "error", qerr)
		} else if remaining <= 0 {
			_, _ = deps.Store.FailContextScanJob(ctx, jobID, epoch, "workspace AI quota exceeded")
			emitContextScanLog(deps, jobID, "error", "Context scan failed: workspace AI quota exceeded", nil)
			return fmt.Errorf("workspace %s quota exceeded", job.WorkspaceSlug)
		}
	}

	if err := containWork(ctx, "brand-scan", func(ctx context.Context) error {
		return executeContextScan(ctx, deps, job, epoch)
	}); err != nil {
		if errors.Is(err, errLeaseLost) {
			slog.InfoContext(ctx, "brand-scan lease lost mid-run; abandoning to fresh owner",
				"job_id", jobID)
			return nil
		}
		// Whose the failure is, written before a write below can end the job.
		if class, own := ownProviderClass(err); own {
			if cerr := deps.Store.SetContextScanErrorClass(ctx, jobID, epoch, string(class)); cerr != nil {
				slog.WarnContext(ctx, "recording the failure's class failed", "job_id", jobID, "error", cerr)
			}
		}
		if isTransientError(err) {
			retry, rerr := deps.Store.RetryOrFail(ctx, jobID, epoch, deps.maxJobAttempts(), err.Error())
			if rerr != nil {
				slog.WarnContext(ctx, "brand-scan retry bookkeeping failed", "job_id", jobID, "error", rerr)
			}
			if retry {
				emitContextScanLog(deps, jobID, "warn", "Transient error, retrying: "+err.Error(), nil)
				return &transientError{err: err}
			}
			suspectOutageOfTermWork(ctx, deps.Outage, jobID, err)
			emitContextScanLog(deps, jobID, "error", "Context scan failed after retries: "+err.Error(), nil)
			return err
		}
		// Epoch-guarded terminal write: a stale worker's permanent error must
		// not overwrite a fresh owner's completed (already billed) run.
		owner, ferr := deps.Store.FailContextScanJob(ctx, jobID, epoch, err.Error())
		if ferr != nil {
			slog.WarnContext(ctx, "brand-scan failure bookkeeping failed", "job_id", jobID, "error", ferr)
		} else if !owner {
			slog.InfoContext(ctx, "brand-scan lease lost; leaving fresh owner's run untouched",
				"job_id", jobID)
			return nil
		}
		suspectOutageOfTermWork(ctx, deps.Outage, jobID, err)
		if errors.Is(err, resilience.ErrReadOnly) {
			emitContextScanLog(deps, jobID, "warn", err.Error(), nil)
			slog.InfoContext(ctx, "brand-scan stopped: the workspace is read-only", "job_id", jobID)
			return nil
		}
		emitContextScanLog(deps, jobID, "error", "Context scan failed: "+err.Error(), nil)
		return err
	}
	return nil
}

// contextScanCounted reports whether the job runs on a provider whose calls
// count against the workspace's AI limit. Term work on a provider of the
// workspace's own that costs nothing (aiprovider.IsMetered) does not.
// Whatever cannot be read is counted.
func contextScanCounted(ctx context.Context, deps *ContextScanWorkerDeps, job *ContextScanJob) bool {
	var req ContextScanRequest
	if err := json.Unmarshal(job.Request, &req); err != nil || (req.TermProposals == nil && !req.TermScan) {
		return true
	}
	if deps.ProviderStore == nil || job.WorkspaceID == "" {
		return true
	}
	cfg, err := deps.ProviderStore.Latest(ctx, job.WorkspaceID)
	return err != nil || aiprovider.IsMetered(aiprovider.ProviderID(cfg.Type))
}

// executeContextScan runs the scan pipeline: gather sources → assemble corpus →
// infer voice draft → extract candidate terms → discover axes → persist result.
// Each phase is recorded and charged as it ends, behind a fresh lease check, so
// a swept-and-reclaimed job cannot double-bill.
//
// A scan for terms (ContextScanRequest.TermScan) extracts terms and nothing
// else. It fails when that fails.
func executeContextScan(ctx context.Context, deps *ContextScanWorkerDeps, job *ContextScanJob, epoch int64) error {
	stopHeartbeat := startLeaseHeartbeat(ctx, deps.Store, job.ID, epoch)
	defer stopHeartbeat()

	if err := deps.BillingHooks.ReadOnly(ctx, job.WorkspaceID); err != nil {
		return err
	}

	var req ContextScanRequest
	// A request naming work this worker does not know fails: read past, it
	// would run as a scan of the whole project, and be billed as one.
	dec := json.NewDecoder(bytes.NewReader(job.Request))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return fmt.Errorf("decode brand-scan request: %w", err)
	}
	if !req.HasSource() {
		return errors.New("context scan has no sources")
	}
	if req.TermProposals != nil {
		return executeTermProposals(ctx, deps, job, epoch, &req)
	}

	setContextScanProgress(ctx, deps, job.ID, epoch, contextScanProgressReading, "reading-sources")

	sources, skipped := gatherContextScanSources(ctx, deps, job.ID, &req)

	// A project is read as a sample of every collection rather than its
	// front, and its terms are extracted in its own source language. The
	// sample joins the corpus as one more source, and the term extraction
	// reads the sample alone.
	var proj *scanProject
	var termChunks []string
	termLocale := model.LocaleEnglish
	if projectID := strings.TrimSpace(req.Project); projectID != "" {
		sp, segments, perr := readScanProject(ctx, deps, job, projectID)
		switch {
		case perr != nil:
			slog.WarnContext(ctx, "context-scan project source failed", "job_id", job.ID, "project", projectID, "error", perr)
			skipped = append(skipped, skippedContextScanSource{kind: string(contextscan.SourceProject), label: projectID, reason: perr.Error()})
			emitContextScanLog(deps, job.ID, "warn", fmt.Sprintf("Skipped project source %q: %s", projectID, perr), nil)
		case len(segments) == 0:
			skipped = append(skipped, skippedContextScanSource{kind: string(contextscan.SourceProject), label: sp.project.Name, reason: "the project has no text"})
		default:
			proj = sp
			sources = append(sources, contextscan.Source{Kind: contextscan.SourceProject, Label: sp.project.Name, Text: termcandidate.Text(segments)})
			termChunks = termcandidate.Chunks(segments, contextScanTermChunkRunes, contextScanMaxTermChunks)
			termLocale = sourceLocale(sp.project)
		}
	}

	if len(sources) == 0 {
		reasons := make([]string, 0, len(skipped))
		for _, sk := range skipped {
			reasons = append(reasons, fmt.Sprintf("%s: %s", sk.label, sk.reason))
		}
		return fmt.Errorf("no readable brand material in the provided sources (%s)",
			strings.Join(reasons, "; "))
	}

	setContextScanProgress(ctx, deps, job.ID, epoch, contextScanProgressAssembling, "assembling-corpus")
	corpus := contextscan.AssembleCorpus(sources, contextScanCorpusMaxRunes)
	if strings.TrimSpace(corpus.Text) == "" {
		return errors.New("the provided sources contain no analyzable text; " +
			"add pasted text, pages, or files with readable content and try again")
	}

	ai, err := contextScanProvider(ctx, deps, job, &req)
	if err != nil {
		return err
	}
	totalTokens := 0
	// charge records the usage of a phase, takes its credits, and keeps the
	// running token total, so a scan that fails later still reports what it
	// used.
	charge := func(phase string, usage aiprovider.TokenUsage, tokens int) error {
		if tokens <= 0 {
			return nil
		}
		if err := chargeContextScan(ctx, deps, job, epoch, ai, phase, usage, tokens); err != nil {
			return err
		}
		totalTokens += tokens
		return nil
	}

	// Phase: draft the voice profile.
	var draft *coreprofile.VoiceProfile
	var evidence *tools.DraftEvidence
	if !req.TermScan {
		setContextScanProgress(ctx, deps, job.ID, epoch, contextScanProgressDrafting, "drafting-voice")
		credits, err := reserveContextScan(ctx, deps, job, ai, corpus.Text)
		if err != nil {
			return err
		}
		defer credits.Release(ctx)
		recorder := &usageRecordingProvider{LLMProvider: ai.LLM}
		draft, evidence, err = tools.InferVoiceProfile(ctx, recorder, corpus.Text, tools.InferOptions{
			ProfileName: req.ProfileName,
			Domain:      req.Domain,
		})
		if err != nil {
			if errors.Is(err, tools.ErrEmptyCorpus) {
				return errors.New("the provided sources contain no analyzable text; " +
					"add pasted text, pages, or files with readable content and try again")
			}
			return fmt.Errorf("infer voice profile: %w", err)
		}
		inferUsage := recorder.TotalUsage()
		inferTokens := inferUsage.TotalTokens()
		if inferTokens <= 0 {
			inferTokens = utf8.RuneCountInString(corpus.Text) / 4 // heuristic fallback
		}
		if err := charge("infer", inferUsage, inferTokens); err != nil {
			return err
		}
		credits.Release(ctx)
	}

	// Phase: extract candidate terms over the corpus using the
	// existing term-extract tool machinery. A failure here degrades to the
	// vocabulary-derived candidates rather than discarding the drafted voice.
	setContextScanProgress(ctx, deps, job.ID, epoch, contextScanProgressTerms, "extracting-terms")
	if termChunks == nil {
		termChunks = chunkRunes(corpus.Text, contextScanTermChunkRunes, contextScanMaxTermChunks)
	}
	var terms []tools.TermEntry
	var termUsage aiprovider.TokenUsage
	termCredits, termErr := reserveContextScan(ctx, deps, job, ai, termChunks...)
	defer termCredits.Release(ctx)
	if termErr != nil && req.TermScan {
		return termErr
	}
	if termErr == nil {
		terms, termUsage, termErr = extractContextScanTerms(ctx, ai.LLM, termChunks, termLocale, req.Domain)
	}
	if termErr != nil && req.TermScan {
		if err := charge("terms", termUsage, termUsage.TotalTokens()); err != nil {
			return err
		}
		termErr = fmt.Errorf("extract terms: %w", termErr)
		if ai.Source == ProviderSourceBYO {
			return ownProviderFailure(termErr)
		}
		return termErr
	}
	if termErr != nil {
		slog.WarnContext(ctx, "brand-scan term extraction failed; keeping vocabulary-derived candidates only",
			"job_id", job.ID, "error", termErr)
		emitContextScanLog(deps, job.ID, "warn", "Term extraction failed: "+termErr.Error(), nil)
	}
	terms = mergeContextScanTerms(terms, draft, req.Domain)

	// Count each candidate over the whole project and file it as a proposed
	// concept. A failure here costs the filing and the reach; the candidates
	// stay in the result for the review screen.
	var reach []CandidateReach
	if proj != nil && len(terms) > 0 {
		var ferr error
		reach, ferr = fileProjectCandidates(ctx, deps, job, proj, terms)
		if ferr != nil {
			slog.WarnContext(ctx, "context-scan candidate filing failed", "job_id", job.ID, "error", ferr)
			emitContextScanLog(deps, job.ID, "warn", "Filing candidate terms failed: "+ferr.Error(), nil)
		}
	}

	if err := charge("terms", termUsage, termUsage.TotalTokens()); err != nil {
		return err
	}
	termCredits.Release(ctx)

	// Phase: discover the axes the corpus varies along. A failure here costs
	// the axes and nothing else, the voice and the vocabulary are already
	// drafted, and a scan that proposes them at the default point is exactly
	// what a corpus with no internal variation should produce anyway.
	var axes []tools.AxisProposal
	if !req.TermScan {
		setContextScanProgress(ctx, deps, job.ID, epoch, contextScanProgressAxes, "discovering-axes")
		var found []tools.AxisProposal
		var axisUsage aiprovider.TokenUsage
		credits, axisErr := reserveContextScan(ctx, deps, job, ai, corpus.Text)
		defer credits.Release(ctx)
		if axisErr == nil {
			found, axisUsage, axisErr = tools.InferAxes(ctx, &usageRecordingProvider{LLMProvider: ai.LLM}, corpus.Text, tools.AxisOptions{
				Domain: req.Domain,
			})
		}
		if axisErr != nil {
			slog.WarnContext(ctx, "context-scan axis discovery failed; proposing at the default point only",
				"job_id", job.ID, "error", axisErr)
			emitContextScanLog(deps, job.ID, "warn", "Axis discovery failed: "+axisErr.Error(), nil)
		} else {
			axes = found
		}
		if err := charge("axes", axisUsage, axisUsage.TotalTokens()); err != nil {
			return err
		}
	}

	// Persist the result. Skipped sources appear with zero runes so the review
	// UI can attribute what was (and was not) read.
	// One corpus, one point: this scan reads a project's own sources, so both
	// artefacts are proposed at the default point, an empty At, which resolves
	// to whatever defaults.coordinates says. A scan that can tell the corpus
	// apart by axis will propose them at narrower points instead; nothing here
	// assumes there is only ever one.
	result := ContextScanResult{Axes: axes, Artefacts: []ArtefactProposal{}, Truncated: corpus.Truncated}
	if draft != nil {
		result.Artefacts = append(result.Artefacts, ArtefactProposal{Kind: ArtefactVoice, Voice: draft, Evidence: evidence})
	}
	if len(terms) > 0 {
		result.Artefacts = append(result.Artefacts, ArtefactProposal{
			Kind: ArtefactTerms, Terms: terms, Reach: reach,
		})
	}
	for _, s := range corpus.Sources {
		result.Sources = append(result.Sources, ContextScanSource{
			Kind: string(s.Kind), Label: s.Label, Runes: s.Runes,
		})
	}
	for _, sk := range skipped {
		result.Sources = append(result.Sources, ContextScanSource{
			Kind: sk.kind, Label: sk.label, Runes: 0,
		})
	}
	resultJSON, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("encode brand-scan result: %w", err)
	}

	// Final lease-guarded persist: CompleteContextScanJob writes the result and
	// terminal status only while we still own the claim epoch.
	owner, err := deps.Store.CompleteContextScanJob(ctx, job.ID, epoch, resultJSON, totalTokens)
	if err != nil {
		return fmt.Errorf("complete brand-scan job: %w", err)
	}
	if !owner {
		return errLeaseLost
	}

	setContextScanLogDone(deps, job.ID, len(terms), totalTokens)
	if proj != nil && deps.EventBus != nil {
		deps.EventBus.Publish(platev.Event{
			Type:        platev.EventContextScanCompleted,
			Source:      "context-scan-worker",
			WorkspaceID: job.WorkspaceID,
			ProjectID:   proj.project.ID,
			Data:        map[string]string{"job_id": job.ID, "workspace_slug": job.WorkspaceSlug},
		})
	}
	return nil
}

// contextScanProvider returns the provider a scan runs on. A scan for terms is
// term work (termWorkProvider). Every other scan runs on the platform.
func contextScanProvider(ctx context.Context, deps *ContextScanWorkerDeps, job *ContextScanJob, req *ContextScanRequest) (workspaceProvider, error) {
	if req.TermScan {
		return termWorkProvider(ctx, deps, job)
	}
	return contextScanPlatform(ctx, deps)
}

// contextScanPlatform is the platform's provider with its default model: a scan
// is no translation, so the model a workspace chose for its drafts does not
// apply.
func contextScanPlatform(ctx context.Context, deps *ContextScanWorkerDeps) (workspaceProvider, error) {
	platform := activePlatform(ctx, "", deps.Platform, deps.PlatformResolver)
	if platform == nil {
		return workspaceProvider{}, errNoPlatformProvider
	}
	prov, provKind, err := platform.Build("")
	if err != nil {
		return workspaceProvider{}, fmt.Errorf("build platform provider: %w", err)
	}
	return workspaceProvider{
		LLM:      prov,
		Source:   ProviderSourcePlatform,
		Provider: aiprovider.ProviderID(platform.Provider),
		// The provider kind for a provider without a default model.
		Model: cmp.Or(platform.ModelFor(""), provKind),
	}, nil
}

// scanPromptOverhead is the tokens that a phase of a scan uses beside the text it
// reads: the instructions and the answer's fixed parts.
const scanPromptOverhead = 5_000

// reserveContextScan reserves the credits of a phase that reads texts, so that jobs
// that run at once do not all use the same last credits. Release it after the phase
// is charged. The workspace's own key needs none. It returns service.ErrOutOfCredits
// when there are no credits left.
func reserveContextScan(ctx context.Context, deps *ContextScanWorkerDeps, job *ContextScanJob, ai workspaceProvider, texts ...string) (*billing.CreditReservation, error) {
	if ai.Source == ProviderSourceBYO {
		return nil, nil
	}
	tokens := scanPromptOverhead
	for _, text := range texts {
		tokens += 2 * utf8.RuneCountInString(text) / 4
	}
	credits, err := deps.BillingHooks.ReserveTokens(ctx, job.WorkspaceID, job.ID, tokens)
	if errors.Is(err, resilience.ErrNeedsCredits) {
		return nil, service.ErrOutOfCredits
	}
	return credits, err
}

// chargeContextScan records the tokens a phase of the job used, while the job
// still has its lease. On the platform they are taken from the workspace's
// credits. On the workspace's own key they count for its AI limit, unless the
// provider costs nothing, and take no credits. ref tells the phases of one job
// apart in the credit ledger.
func chargeContextScan(ctx context.Context, deps *ContextScanWorkerDeps, job *ContextScanJob, epoch int64, ai workspaceProvider, ref string, usage aiprovider.TokenUsage, tokens int) error {
	owner, err := deps.Store.RenewLease(ctx, job.ID, epoch)
	if err != nil {
		return fmt.Errorf("renew lease: %w", err)
	}
	if !owner {
		return errLeaseLost
	}
	own := ai.Source == ProviderSourceBYO
	if !own || ai.Metered() {
		recordContextScanUsage(ctx, deps, job, ai, usage, tokens)
	}
	if !own && deps.BillingHooks != nil && job.WorkspaceID != "" {
		deps.BillingHooks.DeductTokens(ctx, job.WorkspaceID, tokens, "context_scan", job.ID+":"+ref)
	}
	if terr := deps.Store.AddContextScanTokens(ctx, job.ID, epoch, tokens); terr != nil {
		slog.WarnContext(ctx, "context-scan token bookkeeping failed", "job_id", job.ID, "error", terr)
	}
	return nil
}

// skippedContextScanSource records a source that yielded no text, with the
// user-facing reason (emitted to step logs and surfaced as a zero-rune source
// in the result).
type skippedContextScanSource struct {
	kind   string
	label  string
	reason string
}

// gatherContextScanSources fans the request out into source-tagged text: paste
// verbatim, URLs via the SSRF-guarded fetcher, uploads via blob download +
// format-reader extraction, and the repository via the git connector. A
// source that cannot be read becomes a per-source warning + skip, never a job
// failure on its own.
func gatherContextScanSources(ctx context.Context, deps *ContextScanWorkerDeps, jobID string, req *ContextScanRequest) ([]contextscan.Source, []skippedContextScanSource) {
	var sources []contextscan.Source
	var skipped []skippedContextScanSource
	skip := func(kind, label, reason string) {
		skipped = append(skipped, skippedContextScanSource{kind: kind, label: label, reason: reason})
		emitContextScanLog(deps, jobID, "warn",
			fmt.Sprintf("Skipped %s source %q: %s", kind, label, reason),
			map[string]string{"kind": kind, "label": label})
	}
	// Running byte budget across sources: once earlier sources hold more text
	// than the corpus can carry, later sources are skipped without being
	// fetched, so a request cannot pile unbounded text into worker memory.
	totalBytes := 0
	overBudget := func() bool { return totalBytes >= contextScanSourceTextCapBytes }
	add := func(kind contextscan.SourceKind, label, text string) {
		sources = append(sources, contextscan.Source{Kind: kind, Label: label, Text: text})
		totalBytes += len(text)
	}

	if text := strings.TrimSpace(req.PasteText); text != "" {
		add(contextscan.SourcePaste, "pasted text", text)
	}

	urls := req.URLs
	if len(urls) > MaxContextScanURLs {
		urls = urls[:MaxContextScanURLs] // defense in depth; the endpoint rejects >5
	}
	for _, u := range urls {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		label := contextScanAddressLabel(u)
		if overBudget() {
			skip(string(contextscan.SourceURL), label, contextScanBudgetSkipReason)
			continue
		}
		text, err := contextscan.FetchURL(ctx, u)
		if err != nil {
			// The detailed error can carry resolver output (which IPs a host
			// resolves to and why they were rejected); that stays in server
			// logs only, the skip reason lands in job.Error and the step
			// logs, both user-visible.
			slog.WarnContext(ctx, "brand-scan url source failed",
				"job_id", jobID, "url", label, "error", err)
			skip(string(contextscan.SourceURL), label,
				"the page could not be fetched (only public https pages are readable)")
			continue
		}
		add(contextscan.SourceURL, label, text)
	}

	for _, key := range req.UploadKeys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if overBudget() {
			skip(string(contextscan.SourceFile), key, contextScanBudgetSkipReason)
			continue
		}
		label, text, err := readContextScanUpload(ctx, deps.formats(), deps.BlobStore, key)
		if label == "" {
			label = key
		}
		if err != nil {
			skip(string(contextscan.SourceFile), label, err.Error())
			continue
		}
		add(contextscan.SourceFile, label, text)
	}

	if repoURL := strings.TrimSpace(req.RepoURL); repoURL != "" {
		label := contextScanAddressLabel(repoURL)
		if overBudget() {
			skip(string(contextscan.SourceRepo), label, contextScanBudgetSkipReason)
			return sources, skipped
		}
		text, err := fetchContextScanRepo(ctx, deps.formats(), repoURL)
		if err != nil {
			// Same policy as the url path: git stderr and resolver detail are
			// an internal-network oracle, so they never reach the user-facing
			// skip reason.
			slog.WarnContext(ctx, "brand-scan repository source failed",
				"job_id", jobID, "repo", label, "error", err)
			skip(string(contextscan.SourceRepo), label, contextScanRepoSkipReason(err))
		} else if strings.TrimSpace(text) == "" {
			skip(string(contextscan.SourceRepo), label, "no markdown documentation found in the repository")
		} else {
			add(contextscan.SourceRepo, label, text)
		}
	}

	return sources, skipped
}

// contextScanRepoSkipReason tells a person why a scan left out a repository.
func contextScanRepoSkipReason(err error) string {
	stopped, ok := errors.AsType[*connector.RedactedSourceError](err)
	switch {
	case !ok:
		return "the repository could not be read (only public https repositories are readable)"
	case stopped.Unread != nil:
		return "Bowrain cannot read the redaction setting in " + stopped.Manifest + " of the repository"
	default:
		return stopped.Manifest + " of the repository has redaction rules, and a scan sends text to an AI model without applying them"
	}
}

// contextScanAddressLabel names a page or a repository by its address up to
// its path. The label goes to the step log, the result and the job's error,
// which every member of the workspace can read.
func contextScanAddressLabel(address string) string {
	if label := safehttp.LogAddress(address); label != "" {
		return label
	}
	return "invalid address"
}

// readContextScanUpload downloads a brand-scan upload envelope and extracts its
// text via the contextscan format readers. It returns the original filename as
// the source label (best effort, falls back to the key on decode failure).
func readContextScanUpload(ctx context.Context, reg *registry.FormatRegistry, blobs corestorage.BlobStore, key string) (label, text string, err error) {
	if blobs == nil {
		return "", "", errors.New("blob storage not configured")
	}
	// Blob-store errors can leak backend detail (endpoints, auth failures) and
	// the key is caller-controlled, so failures surface as a generic reason;
	// the detail goes to server logs only. Extraction errors below pass
	// through, they are the extractor's own user-facing messages (e.g. an
	// unsupported file type).
	rc, err := blobs.Download(ctx, key)
	if err != nil {
		slog.WarnContext(ctx, "brand-scan upload download failed", "key", key, "error", err)
		return "", "", errors.New("the uploaded file could not be read")
	}
	defer rc.Close()
	// The envelope wraps a file capped at contextscan.MaxFileBytes; the limit
	// leaves headroom for the JSON + base64 framing.
	raw, err := io.ReadAll(io.LimitReader(rc, 2*contextscan.MaxFileBytes))
	if err != nil {
		slog.WarnContext(ctx, "brand-scan upload read failed", "key", key, "error", err)
		return "", "", errors.New("the uploaded file could not be read")
	}
	var env ContextScanUploadEnvelope
	if err := json.Unmarshal(raw, &env); err != nil || env.Filename == "" {
		return "", "", errors.New("blob is not a brand-scan upload")
	}
	text, err = contextscan.ExtractFile(reg, env.Data, env.Filename, env.ContentType) //nolint:contextcheck // in-memory reader over already-downloaded bytes; no cancellation surface
	if err := hidePanic(ctx, "brand-scan", err); panicked(err) {
		return env.Filename, "", errors.New("the file could not be read because of an internal error")
	} else if err != nil {
		return env.Filename, "", err
	}
	return env.Filename, text, nil
}

// contextScanRepoPaths picks the listed files a scan reads from the checkout
// at dir: at most contextScanRepoMaxFiles of them, each a regular file of at
// most contextScanRepoMaxFileBytes. A path that passes through a symbolic link,
// in its last name or in a directory above it, is skipped whatever the link
// points at; the connector's fetch also refuses a path that resolves outside
// the checkout.
func contextScanRepoPaths(dir string, all []*platconn.ContentItem) []string {
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil
	}
	paths := make([]string, 0, min(len(all), contextScanRepoMaxFiles))
	for _, item := range all {
		if len(paths) >= contextScanRepoMaxFiles {
			break
		}
		// A path that resolves to anything but itself under the checkout
		// passes through a link, in its last name or in a directory above it.
		real, err := rootpath.CheckRegular(dir, filepath.Join(dir, item.Path))
		if err != nil || real != filepath.Join(realDir, item.Path) {
			continue
		}
		if info, err := rootpath.Stat(dir, real); err != nil || info.Size() > contextScanRepoMaxFileBytes {
			continue
		}
		paths = append(paths, item.Path)
	}
	return paths
}

// fetchContextScanRepo clones the repository (into a scan-scoped temp dir,
// removed afterwards) via the git connector and concatenates the source text
// of its markdown documentation. The connector's default glob set excludes
// markdown, so the patterns are set explicitly.
//
// The repo URL comes straight from an API request, so it gets the same
// destination policy as the urls[] path (bowrain/safehttp): https only,
// which also excludes the scp-like SSH form, and a host that resolves to no
// loopback/private/link-local/CGNAT address. The vet here fails the source
// early; the git connector vets the host again when it clones, pins the
// transfer to the vetted addresses and refuses redirects. The clone is
// shallow, so the fetch stays bounded.
func fetchContextScanRepo(ctx context.Context, formatReg *registry.FormatRegistry, repoURL string) (string, error) {
	u, err := url.Parse(repoURL)
	if err != nil {
		return "", errors.New("the repository URL is not a valid address")
	}
	if !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" {
		return "", errors.New("brand scans accept only public https:// repository URLs")
	}
	if err := safehttp.VetPublicHost(ctx, u.Hostname()); err != nil {
		return "", err
	}

	dir, err := os.MkdirTemp("", "contextscan-git-")
	if err != nil {
		return "", fmt.Errorf("create scan checkout dir: %w", err)
	}
	defer os.RemoveAll(dir)

	conn, err := connector.NewGitConnector(formatReg, map[string]string{
		"repo":       repoURL,
		"local_path": dir,
		// README/docs harvesting: root-level and nested markdown.
		"patterns": "*.md,**/*.md,*.markdown,**/*.markdown",
		// One-shot harvest of a user-supplied repository: keep the fetch
		// bounded.
		"shallow": "true",
	})
	if err != nil {
		return "", err
	}
	defer conn.Close()

	// List (which clones) and then fetch a bounded selection: at most
	// contextScanRepoMaxFiles files, each at most contextScanRepoMaxFileBytes, so
	// a huge checkout cannot be parsed wholesale into worker memory.
	all, err := conn.List(ctx)
	if err != nil {
		return "", err
	}
	paths := contextScanRepoPaths(dir, all)
	if len(paths) == 0 {
		return "", nil
	}
	items, err := conn.Fetch(ctx, platconn.FetchOptions{Paths: paths})
	if err != nil {
		return "", err
	}

	var sb strings.Builder
	for _, item := range items {
		if sb.Len() >= contextScanSourceTextCapBytes {
			break
		}
		for _, block := range item.Blocks {
			if sb.Len() >= contextScanSourceTextCapBytes {
				break
			}
			if block == nil || !block.Translatable {
				continue
			}
			text := strings.TrimSpace(block.SourceText())
			if text == "" {
				continue
			}
			if sb.Len() > 0 {
				sb.WriteString("\n\n")
			}
			sb.WriteString(text)
		}
	}
	return sb.String(), nil
}

// recordContextScanUsage records one scan phase's token usage in ai_usage, the
// internal abuse cap, which must see all AI traffic, on the platform's key and
// on the workspace's own.
//
// Fail-open by policy, like the translation worker's per-chunk recording: the
// phase has already been paid for, so a meter outage must not fail the scan.
// The discarded record is logged and counted, because it is otherwise the only
// evidence that this spend happened at all.
func recordContextScanUsage(ctx context.Context, deps *ContextScanWorkerDeps, job *ContextScanJob, ai workspaceProvider, usage aiprovider.TokenUsage, totalTokens int) {
	if deps.QuotaStore == nil {
		return
	}
	if err := deps.QuotaStore.RecordUsage(ctx, AIUsageRecord{
		WorkspaceID:     job.WorkspaceID,
		JobID:           job.ID,
		Model:           ai.Model,
		Operation:       "context_scan",
		PromptTokens:    usage.InputTokens,
		OutputTokens:    usage.OutputTokens,
		TotalTokens:     totalTokens,
		ReasoningTokens: usage.ReasoningTokens,
		NoCredits:       ai.Source == ProviderSourceBYO,
	}); err != nil {
		observe.MeteringDiscarded(ctx, observe.MeterAITokens, float64(totalTokens), err,
			"operation", "context_scan", "job_id", job.ID,
			"workspace", job.WorkspaceSlug, "model", ai.Model)
	}
}

// extractContextScanTerms drives the existing term-extract tool over
// prompt-sized chunks of text in locale and returns the deduplicated
// candidate terms plus the provider token usage of the pass.
func extractContextScanTerms(ctx context.Context, prov aiprovider.LLMProvider, chunks []string, locale model.LocaleID, domain string) ([]tools.TermEntry, aiprovider.TokenUsage, error) {
	termTool := tools.NewAITerminologyTool(prov, tools.AITerminologyConfig{
		Locale: locale,
		Domain: domain,
	})

	parts := make([]*model.Part, 0, len(chunks))
	for i, chunk := range chunks {
		block := model.NewBlock(fmt.Sprintf("contextscan-corpus-%d", i), chunk)
		parts = append(parts, &model.Part{Type: model.PartBlock, Resource: block})
	}

	outParts, err := runToolOnParts(ctx, termTool, parts)
	usage := termTool.TotalUsage()
	if err != nil {
		return nil, usage, err
	}

	var terms []tools.TermEntry
	for _, pt := range outParts {
		block, ok := pt.Resource.(*model.Block)
		if !ok || block == nil {
			continue
		}
		raw := block.Properties["terminology"]
		if raw == "" {
			continue
		}
		var chunkTerms []tools.TermEntry
		if err := json.Unmarshal([]byte(raw), &chunkTerms); err != nil {
			continue
		}
		terms = append(terms, chunkTerms...)
	}
	return dedupeContextScanTerms(terms), usage, nil
}

// mergeContextScanTerms folds the preferred forms among the draft's carried
// word rules into the candidate terms (they are product vocabulary the corpus
// itself evidenced) and deduplicates case-insensitively, keeping first
// occurrence. A candidate term has no status, so the draft's forbidden and
// competitor rules have no place here and are dropped.
func mergeContextScanTerms(terms []tools.TermEntry, draft *coreprofile.VoiceProfile, domain string) []tools.TermEntry {
	if draft != nil {
		for _, rule := range draft.CarriedTerms().Rules {
			if rule.Term != "" || rule.Replacement == "" {
				continue
			}
			terms = append(terms, tools.TermEntry{
				Term:       rule.Replacement,
				Definition: rule.Note,
				Domain:     domain,
			})
		}
	}
	return dedupeContextScanTerms(terms)
}

// dedupeContextScanTerms removes empty and case-insensitively duplicated terms,
// keeping the first (highest-signal) occurrence.
func dedupeContextScanTerms(terms []tools.TermEntry) []tools.TermEntry {
	seen := make(map[string]bool, len(terms))
	out := make([]tools.TermEntry, 0, len(terms))
	for _, t := range terms {
		key := strings.ToLower(strings.TrimSpace(t.Term))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, t)
	}
	return out
}

// chunkRunes splits s into rune-boundary chunks of at most size runes,
// keeping at most maxChunks (the remainder is dropped, the leading corpus
// text carries the highest-precedence sources).
func chunkRunes(s string, size, maxChunks int) []string {
	if size <= 0 {
		return []string{s}
	}
	var chunks []string
	for s != "" && len(chunks) < maxChunks {
		count := 0
		end := len(s)
		for i := range s {
			if count == size {
				end = i
				break
			}
			count++
		}
		chunks = append(chunks, s[:end])
		s = s[end:]
	}
	return chunks
}

// setContextScanProgress records a milestone (epoch-guarded, so a stale worker
// cannot regress the fresh owner's progress) and mirrors it to the step logs.
func setContextScanProgress(ctx context.Context, deps *ContextScanWorkerDeps, jobID string, epoch int64, progress int, message string) {
	if err := deps.Store.UpdateContextScanJobProgress(ctx, jobID, epoch, progress, message); err != nil {
		slog.WarnContext(ctx, "update brand-scan progress failed", "job_id", jobID, "error", err)
	}
	emitContextScanLog(deps, jobID, "info", message, map[string]string{"progress": strconv.Itoa(progress)})
}

func setContextScanLogDone(deps *ContextScanWorkerDeps, jobID string, termCount, tokens int) {
	emitContextScanLog(deps, jobID, "info",
		fmt.Sprintf("Context scan completed: draft profile with %d candidate terms, %d tokens", termCount, tokens),
		map[string]string{"terms": strconv.Itoa(termCount), "tokens": strconv.Itoa(tokens)})
}

// emitContextScanLog emits a step log keyed by the job id (brand scans have no
// automation step; the job id is the correlation key).
func emitContextScanLog(deps *ContextScanWorkerDeps, jobID, level, message string, data map[string]string) {
	if deps.LogFunc != nil {
		deps.LogFunc(jobID, level, message, data)
	}
}

// usageRecordingProvider wraps an LLMProvider and accumulates the token usage
// of every structured/plain chat call, the usage-capture mechanism for
// corpus-level calls (InferVoiceProfile) that do not return usage themselves.
type usageRecordingProvider struct {
	aiprovider.LLMProvider
	mu    sync.Mutex
	usage aiprovider.TokenUsage
}

func (p *usageRecordingProvider) record(resp *aiprovider.ChatResponse, err error) {
	if err != nil || resp == nil {
		return
	}
	p.mu.Lock()
	p.usage = p.usage.Add(resp.Usage)
	p.mu.Unlock()
}

func (p *usageRecordingProvider) Chat(ctx context.Context, messages []aiprovider.Message) (*aiprovider.ChatResponse, error) {
	resp, err := p.LLMProvider.Chat(ctx, messages)
	p.record(resp, err)
	return resp, err
}

func (p *usageRecordingProvider) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	resp, err := p.LLMProvider.ChatStructured(ctx, messages, schema)
	p.record(resp, err)
	return resp, err
}

// TotalUsage returns the accumulated token usage.
func (p *usageRecordingProvider) TotalUsage() aiprovider.TokenUsage {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.usage
}
