package jobs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/terms/termtypes"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/neokapi/neokapi/terms/expand"
)

// Bounds on one term-proposal run.
const (
	// termProposalMaxRequests caps the concept and language pairs one run
	// asks about, widest reach first, so a large terms store cannot fan out
	// into unbounded provider spend. A later run picks up the rest.
	termProposalMaxRequests = 300
	// termProposalBatch is how many concepts one prompt carries.
	termProposalBatch = 25
	// termProposalMaxBlocks caps the blocks the example walk reads.
	termProposalMaxBlocks = 20000
)

// TermProposalRequest asks a context-scan job to propose target-language
// terms for the concepts of ContextScanRequest.Project instead of scanning:
// for each concept with a source term and no usable term in one of the
// project's target languages, the term the AI proposes is kept, with its
// other forms, for a person to decide (termproposal.Store).
type TermProposalRequest struct {
	// Concepts narrows the run to these concept ids. Empty is every concept
	// of the project.
	Concepts []string `json:"concepts,omitempty"`
	// Again asks also for the terms the AI was asked for before and gave no
	// usable answer to. A person's request sets it; a run the server starts
	// on its own does not, so it never pays for the same question twice.
	Again bool `json:"again,omitempty"`
}

// TermProposalSummary is what a term-proposal run did.
type TermProposalSummary struct {
	// Asked counts the concept and language pairs sent to the AI.
	Asked int `json:"asked"`
	// Proposed counts the proposals filed.
	Proposed int `json:"proposed"`
	// Remaining counts the pairs left for a later run by the cap.
	Remaining int `json:"remaining"`
}

// termProposalTarget is one question to the AI and how many blocks use its
// concept.
type termProposalTarget struct {
	termproposal.Question
	reach int
}

// termProposalTargets lists what to ask the AI for a project's concepts,
// widest reach first (termproposal.Held.Question). Questions put before are
// left out unless req asks them again or job, which starts over, put them.
func termProposalTargets(concepts []termtypes.Concept, held termproposal.Held, project *platstore.Project, req TermProposalRequest, job string) []termProposalTarget {
	source := sourceLocale(project)
	var out []termProposalTarget
	for _, cp := range concepts {
		if !termscope.AppliesIn(cp, project.ID) {
			continue
		}
		if len(req.Concepts) > 0 && !slices.Contains(req.Concepts, cp.ID) {
			continue
		}
		reach, _ := termcandidate.ReachOf(cp)
		for _, loc := range project.TargetLanguages {
			if q, ok := held.Question(cp, source, loc); ok && (req.Again || !held.Asked(q, job)) {
				out = append(out, termProposalTarget{Question: q, reach: reach.Blocks})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b termProposalTarget) int {
		return cmp.Or(cmp.Compare(b.reach, a.reach), strings.Compare(a.Concept, b.Concept), strings.Compare(string(a.Locale), string(b.Locale)))
	})
	return out
}

// errExamplesFull ends the example walk once every term has its examples.
var errExamplesFull = errors.New("examples gathered")

// termExamples walks the project's source blocks that hold one of the
// terms, in batches, and gathers a few that use each.
func termExamples(ctx context.Context, cs platstore.ContentStore, project *platstore.Project, sourceTerms []string) (*termcandidate.Examples, error) {
	ex := termcandidate.NewExamples(sourceLocale(project), sourceTerms, tools.MaxTermTranslateExamples)
	if cs == nil || len(ex.Terms()) == 0 {
		return ex, nil
	}
	translatable := true
	read := 0
	err := platstore.EachBlockBatch(ctx, cs, platstore.BlockQuery{
		ProjectID: project.ID, Stream: project.DefaultStream, Translatable: &translatable, TextAny: ex.Terms(),
	}, 0, func(batch []*venue.StoredBlock) error {
		for _, b := range batch {
			if b == nil || b.Block == nil {
				continue
			}
			ex.Add(b.SourceText())
		}
		read += len(batch)
		if ex.Full() || read >= termProposalMaxBlocks {
			return errExamplesFull
		}
		return nil
	})
	if errors.Is(err, errExamplesFull) {
		err = nil
	}
	return ex, err
}

// executeTermProposals runs a term-proposal job: it reads the project's
// concepts, gathers examples and asks the AI for each target term and its
// other forms, in batches per language. The AI is the provider the workspace
// saved for its own key, or the platform's (termProposalProvider). Each batch
// is recorded before the AI is asked (termproposal.Store.Ask), so a store that
// cannot keep the answers costs nothing. Its usage is recorded, and billed like
// a scan phase when the platform's provider answered, gated on a fresh lease
// check, before its answers are filed.
func executeTermProposals(ctx context.Context, deps *ContextScanWorkerDeps, job *ContextScanJob, epoch int64, req *ContextScanRequest) error {
	project, err := deps.scanProjectRow(ctx, job.WorkspaceID, req.Project)
	if err != nil {
		return err
	}
	if deps.TermsResolver == nil || deps.TermProposals == nil {
		return errors.New("the worker has no terms store")
	}
	tb, err := deps.TermsResolver.GetTB(job.WorkspaceID)
	if err != nil || tb == nil {
		return fmt.Errorf("open the terms store: %w", err)
	}
	setContextScanProgress(ctx, deps, job.ID, epoch, contextScanProgressReading, "reading-terms")
	read := func(only TermProposalRequest) ([]termtypes.Concept, []termProposalTarget, error) {
		concepts, err := tb.Concepts(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("read the terms store: %w", err)
		}
		held, err := deps.TermProposals.In(ctx, job.WorkspaceID)
		if err != nil {
			return nil, nil, err
		}
		return concepts, termProposalTargets(concepts, held, project, only, job.ID), nil
	}
	_, targets, err := read(*req.TermProposals)
	if err != nil {
		return err
	}
	summary := TermProposalSummary{}
	if len(targets) > termProposalMaxRequests {
		summary.Remaining = len(targets) - termProposalMaxRequests
		targets = targets[:termProposalMaxRequests]
	}

	totalTokens := 0
	if len(targets) > 0 {
		source := sourceLocale(project)
		var sourceTerms []string
		for _, t := range targets {
			sourceTerms = append(sourceTerms, t.Term)
		}
		ex, err := termExamples(ctx, deps.ContentStore, project, sourceTerms)
		if err != nil {
			// Examples sharpen the answer; a proposal without them is
			// still one a person reviews.
			slog.WarnContext(ctx, "term-proposal example walk failed", "job_id", job.ID, "error", err)
		}

		ai, err := termProposalProvider(ctx, deps, job)
		if err != nil {
			return err
		}
		own := ai.Source == ProviderSourceBYO

		setContextScanProgress(ctx, deps, job.ID, epoch, contextScanProgressTerms, "proposing-terms")
		byLocale := map[model.LocaleID][]termProposalTarget{}
		var locales []model.LocaleID
		for _, t := range targets {
			if _, ok := byLocale[t.Locale]; !ok {
				locales = append(locales, t.Locale)
			}
			byLocale[t.Locale] = append(byLocale[t.Locale], t)
		}
		for _, loc := range locales {
			for batch := range slices.Chunk(byLocale[loc], termProposalBatch) {
				// The batch as it stands now: a concept a person changed,
				// removed or gave a term while the job ran is asked about as
				// it is, or not at all.
				only := TermProposalRequest{Again: req.TermProposals.Again}
				for _, t := range batch {
					only.Concepts = append(only.Concepts, t.Concept)
				}
				concepts, now, err := read(only)
				if err != nil {
					return err
				}
				var questions []termproposal.Question
				for _, t := range now {
					if t.Locale == loc {
						questions = append(questions, t.Question)
					}
				}
				if len(questions) == 0 {
					continue
				}
				if err := deps.TermProposals.Ask(ctx, job.WorkspaceID, job.ID, questions); err != nil {
					return err
				}
				meter := &usageMeter{LLMProvider: ai.LLM}
				answers, perr := askForTerms(ctx, meter, concepts, source, loc, questions, ex)
				if own {
					perr = ownProviderFailure(perr)
				}
				summary.Asked += len(questions)
				usage := meter.total()
				tokens := usage.TotalTokens()
				if tokens > 0 {
					owner, lerr := deps.Store.RenewLease(ctx, job.ID, epoch)
					if lerr != nil {
						return fmt.Errorf("renew lease: %w", lerr)
					}
					if !owner {
						return errLeaseLost
					}
					// The usage on the workspace's own key counts for the AI
					// limit, unless the provider costs nothing, and takes no
					// credits.
					if !own || ai.Metered() {
						recordContextScanUsage(ctx, deps, job, ai.Model, usage, tokens)
					}
					if !own && deps.BillingHooks != nil && job.WorkspaceID != "" {
						deps.BillingHooks.DeductTokens(ctx, job.WorkspaceID, tokens, "context_scan", fmt.Sprintf("%s:terms:%s:%d", job.ID, loc, summary.Asked))
					}
					if terr := deps.Store.AddContextScanTokens(ctx, job.ID, epoch, tokens); terr != nil {
						slog.WarnContext(ctx, "term-proposal token bookkeeping failed", "job_id", job.ID, "error", terr)
					}
					totalTokens += tokens
				}
				if perr != nil {
					if tokens == 0 {
						// The AI could not be reached and nothing was paid, so
						// a later run asks again.
						if werr := deps.TermProposals.Withdraw(ctx, job.WorkspaceID, job.ID, questions); werr != nil {
							slog.WarnContext(ctx, "term proposals: the questions stay marked as asked", "job_id", job.ID, "error", werr)
						}
					}
					return perr
				}
				n, ferr := deps.TermProposals.File(ctx, job.WorkspaceID, job.ID, answers)
				summary.Proposed += n
				if ferr != nil {
					return ferr
				}
			}
		}
	}

	resultJSON, err := json.Marshal(ContextScanResult{Artefacts: []ArtefactProposal{}, Sources: []ContextScanSource{}, TermProposals: &summary})
	if err != nil {
		return fmt.Errorf("encode term-proposal result: %w", err)
	}
	owner, err := deps.Store.CompleteContextScanJob(ctx, job.ID, epoch, resultJSON, totalTokens)
	if err != nil {
		return fmt.Errorf("complete term-proposal job: %w", err)
	}
	if !owner {
		return errLeaseLost
	}
	emitContextScanLog(deps, job.ID, "info",
		fmt.Sprintf("Proposed %d target terms for %d concept and language pairs, %d tokens", summary.Proposed, summary.Asked, totalTokens), nil)
	return nil
}

// termProposalProvider returns the provider a term-proposal job runs on: the
// one the workspace saved for its own key, or the platform's. A saved provider
// that cannot be used ends the job (ownWorkspaceProvider). A job on the
// platform's provider ends when the workspace has no credits: the server starts
// a job for a workspace with its own key and no credits, and the key can be
// removed before the job runs.
func termProposalProvider(ctx context.Context, deps *ContextScanWorkerDeps, job *ContextScanJob) (workspaceProvider, error) {
	own, ok, err := ownWorkspaceProvider(ctx, deps.ProviderStore, deps.PseudoAI, job.WorkspaceID)
	if err != nil || ok {
		own.Model = cmp.Or(own.Model, string(own.Provider))
		return own, err
	}
	platform := activePlatform(ctx, "", deps.Platform, deps.PlatformResolver)
	if platform == nil {
		return workspaceProvider{}, errors.New("platform provider not configured")
	}
	prov, provKind, err := platform.Build("")
	if err != nil {
		return workspaceProvider{}, fmt.Errorf("build platform provider: %w", err)
	}
	if deps.BillingHooks != nil && deps.BillingHooks.Store != nil && job.WorkspaceID != "" {
		if remaining, err := deps.BillingHooks.Store.CheckCredits(ctx, job.WorkspaceID); err == nil && remaining <= 0 {
			return workspaceProvider{}, service.ErrOutOfCredits
		}
	}
	return workspaceProvider{
		LLM:      prov,
		Source:   ProviderSourcePlatform,
		Provider: aiprovider.ProviderID(platform.Provider),
		Model:    cmp.Or(platform.Model, provKind),
	}, nil
}

// askForTerms asks p for the term each question's concept takes in target, and
// for the other forms of each term it proposes: the plural, the definite form,
// a case ending. The forms are filtered as `kapi terms expand` filters them
// (expand.Propose), against the spelling of every term in concepts. A failure
// to read the forms costs only the forms.
func askForTerms(ctx context.Context, p aiprovider.LLMProvider, concepts []termtypes.Concept, source, target model.LocaleID, questions []termproposal.Question, ex *termcandidate.Examples) ([]termproposal.Answer, error) {
	reqs := make([]tools.TermTranslateRequest, len(questions))
	for i, q := range questions {
		reqs[i] = tools.TermTranslateRequest{ID: q.Concept, Term: q.Term, Definition: q.Definition, TurnedDown: q.TurnedDown}
		if ex != nil {
			reqs[i].Examples = ex.For(q.Term)
		}
	}
	proposed, _, err := tools.ProposeTermTranslations(ctx, p, source, target, reqs)
	if err != nil || len(proposed) == 0 {
		return nil, err
	}
	// Each proposed term stands beside the workspace's terms, as a concept of
	// its own, so only it is asked about.
	const own = "proposed:"
	vocabulary := slices.Clone(concepts)
	var asked []string
	for _, t := range proposed {
		asked = append(asked, own+t.ID)
		vocabulary = append(vocabulary, termtypes.Concept{ID: own + t.ID, Terms: []termtypes.Term{{Text: t.Term, Locale: target}}})
	}
	forms := map[string][]string{}
	expanded, err := expand.Propose(ctx, p, vocabulary, expand.Options{
		SourceLocale: source, Locales: []model.LocaleID{target}, Concepts: asked,
	})
	if err != nil {
		slog.WarnContext(ctx, "term proposals: the forms were not read", "locale", target, "error", err)
	}
	for _, e := range expanded {
		forms[e.ConceptID] = e.Forms
	}
	answers := make([]termproposal.Answer, len(proposed))
	for i, t := range proposed {
		answers[i] = termproposal.Answer{Concept: t.ID, Locale: target, Text: t.Term, Forms: forms[own+t.ID]}
	}
	return answers, nil
}

// scanProjectRow reads the project a job names, refusing one outside the
// job's workspace.
func (d *ContextScanWorkerDeps) scanProjectRow(ctx context.Context, workspaceID, projectID string) (*platstore.Project, error) {
	if d.ContentStore == nil {
		return nil, errors.New("the worker has no content store")
	}
	project, err := d.ContentStore.GetProject(ctx, strings.TrimSpace(projectID))
	if err != nil || project == nil || workspaceID == "" || project.WorkspaceID != workspaceID {
		return nil, errors.New("the project could not be read")
	}
	return project, nil
}

// usageMeter sums the token usage of every call made through it, for a tool
// that reports none of its own.
type usageMeter struct {
	aiprovider.LLMProvider
	mu    sync.Mutex
	usage aiprovider.TokenUsage
}

func (m *usageMeter) add(resp *aiprovider.ChatResponse) {
	if resp == nil {
		return
	}
	m.mu.Lock()
	m.usage = m.usage.Add(resp.Usage)
	m.mu.Unlock()
}

func (m *usageMeter) total() aiprovider.TokenUsage {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.usage
}

func (m *usageMeter) Chat(ctx context.Context, messages []aiprovider.Message) (*aiprovider.ChatResponse, error) {
	resp, err := m.LLMProvider.Chat(ctx, messages)
	m.add(resp)
	return resp, err
}

func (m *usageMeter) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	resp, err := m.LLMProvider.ChatStructured(ctx, messages, schema)
	m.add(resp)
	return resp, err
}
