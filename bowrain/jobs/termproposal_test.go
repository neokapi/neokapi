package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/workspace"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	fwterms "github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// termsAI stands in for the platform AI of a term-proposal job. It answers
// both questions such a job puts and reports token usage as a provider does.
type termsAI struct {
	// terms are the target terms it gives, by source term, and forms their
	// other forms, by target term. A term it does not know gets no answer.
	terms map[string]string
	forms map[string][]string
	// err fails the calls, with the usage beside it; ask runs before each
	// answer to the terms question.
	err   error
	usage aiprovider.TokenUsage
	ask   func()

	mu sync.Mutex
	// asked are the source terms of each terms question, and shaped the
	// target terms of each forms question.
	asked, shaped [][]string
	turnedDown    []string
}

const termsAIProvider aiprovider.ProviderID = "terms-test"

var (
	registerTermsAI sync.Once
	termsAIs        sync.Map // model name -> *termsAI
)

// use makes ai the platform AI of the fixture.
func (ai *termsAI) use(f *contextScanFixture) {
	f.deps.Platform = &PlatformProviderConfig{Provider: string(termsAIProvider), Model: ai.register()}
}

// register makes ai answer for a model of termsAIProvider, and returns the
// model's name.
func (ai *termsAI) register() string {
	registerTermsAI.Do(func() {
		aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: termsAIProvider, Label: "Terms test", Local: true},
			func(cfg aiprovider.Config) aiprovider.LLMProvider {
				found, _ := termsAIs.Load(cfg.Model)
				mock := aiprovider.NewMockProvider()
				mock.ChatStructuredFunc = found.(*termsAI).answer
				return mock
			})
	})
	name := id.New()
	termsAIs.Store(name, ai)
	return name
}

func (ai *termsAI) answer(_ context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	last := messages[len(messages)-1].Text()
	var out any
	if schema.Name == "term_translations" {
		if ai.ask != nil {
			ai.ask()
		}
		var reqs []tools.TermTranslateRequest
		if err := json.Unmarshal([]byte(last), &reqs); err != nil {
			return nil, err
		}
		var asked []string
		answers := []tools.TermTranslation{}
		ai.mu.Lock()
		for _, r := range reqs {
			asked = append(asked, r.Term)
			ai.turnedDown = append(ai.turnedDown, r.TurnedDown...)
			if t := ai.terms[r.Term]; t != "" {
				answers = append(answers, tools.TermTranslation{ID: r.ID, Term: t})
			}
		}
		ai.asked = append(ai.asked, asked)
		ai.mu.Unlock()
		out = map[string]any{"terms": answers}
	} else {
		words := strings.Split(strings.TrimSpace(last), "\n")
		var expanded []tools.TermExpansion
		for _, w := range words {
			expanded = append(expanded, tools.TermExpansion{Term: w, Forms: ai.forms[w]})
		}
		ai.mu.Lock()
		ai.shaped = append(ai.shaped, words)
		ai.mu.Unlock()
		out = map[string]any{"terms": expanded}
	}
	if ai.err != nil {
		return &aiprovider.ChatResponse{Usage: ai.usage}, ai.err
	}
	b, err := json.Marshal(out)
	return &aiprovider.ChatResponse{Content: string(b), Usage: aiprovider.TokenUsage{InputTokens: 40, OutputTokens: 12}}, err
}

// proposalFixture is a worker whose terms store records and admits every
// write in the project's log, as the server and the worker build it.
type proposalFixture struct {
	*contextScanFixture
	cs *bstore.PostgresStore
	// tb is the workspace's terms as the server opens them for a person. The
	// worker opens them as a tool.
	tb *sqlterms.PostgresStore
}

const (
	proposalProject   = "proj-terms"
	proposalWorkspace = "ws-demo"
)

func newProposalFixture(t *testing.T) *proposalFixture {
	t.Helper()
	f := &proposalFixture{contextScanFixture: newContextScanFixture(t)}
	ctx := t.Context()
	storekeytest.Workspace(t, f.db, proposalWorkspace, "acme")
	var err error
	f.cs, err = bstore.NewPostgresStoreFromDB(f.db)
	require.NoError(t, err)
	opened, err := sqlterms.NewPostgresStoreFromDB(f.db, storekeytest.Of(t, f.db, proposalWorkspace))
	require.NoError(t, err)
	f.tb = opened.WithRecorder(&termslog.Log{WorkspaceID: proposalWorkspace, Content: f.cs})
	worker := opened.WithRecorder(&termslog.Log{WorkspaceID: proposalWorkspace, Content: f.cs, Tool: "bowrain-worker"})
	f.deps.ContentStore = f.cs
	f.deps.TermsResolver = TermsResolverFunc(func(string) (fwterms.Terminology, error) { return worker, nil })
	f.deps.TermProposals, err = termproposal.NewStore(ctx, f.db)
	require.NoError(t, err)
	require.NoError(t, f.cs.CreateProject(ctx, &store.Project{
		ID: proposalProject, Name: "Terms", DefaultSourceLanguage: "en", WorkspaceID: proposalWorkspace,
		TargetLanguages: []model.LocaleID{"nb"}, DefaultStream: "main",
	}))
	_, err = f.cs.BindContextKey(ctx, proposalProject, string(workspace.ProjectKey("prj_terms")))
	require.NoError(t, err)
	return f
}

// concept stores a concept as a manager of the project writes it.
func (f *proposalFixture) concept(t *testing.T, id string, dnt bool, ts ...termtypes.Term) {
	t.Helper()
	require.NoError(t, f.tb.AddConcept(asManager(t.Context()), termtypes.Concept{
		ID: id, Terms: ts, DoNotTranslate: dnt, Properties: map[string]string{termcandidate.PropProject: proposalProject},
	}))
}

// asManager is ctx carrying a member who manages the project and its
// workspace.
func asManager(ctx context.Context) context.Context {
	ann := principal.Principal{
		Kind: principal.Person, UserID: "ann", ProjectID: proposalProject, Project: platauth.PermAll, Workspace: platauth.PermAll,
	}
	return termslog.WithWriter(principal.WithContext(ctx, ann), ann.Pusher())
}

func term(text string, loc model.LocaleID, status model.TermStatus) termtypes.Term {
	return termtypes.Term{Text: text, Locale: loc, Status: status}
}

// run runs a proposal job to its end and returns it with its summary.
func (f *proposalFixture) run(t *testing.T, req TermProposalRequest) (*ContextScanJob, TermProposalSummary) {
	t.Helper()
	job := f.seedJob(t, proposalWorkspace, ContextScanRequest{Project: proposalProject, TermProposals: &req})
	err := processContextScanJob(t.Context(), f.deps, job.ID)
	got, gerr := f.deps.Store.GetContextScanJob(t.Context(), job.ID)
	require.NoError(t, gerr)
	if err != nil {
		return got, TermProposalSummary{}
	}
	var result ContextScanResult
	require.NoError(t, json.Unmarshal(got.Result, &result))
	require.NotNil(t, result.TermProposals)
	return got, *result.TermProposals
}

func (f *proposalFixture) held(t *testing.T) termproposal.Held {
	t.Helper()
	held, err := f.deps.TermProposals.In(t.Context(), proposalWorkspace)
	require.NoError(t, err)
	return held
}

// logged counts the operations in the project's log.
func (f *proposalFixture) logged(t *testing.T) int {
	t.Helper()
	entries, err := admission.ReadProjectLog(t.Context(), f.cs, proposalProject, "prj_terms")
	require.NoError(t, err)
	return len(entries)
}

// A term-proposal job asks for the target term of each kept concept that has
// none and for that term's other forms, and keeps both apart from the
// concept: no concept changes, nothing is written to a project's log, and a
// person's edit made while the AI answered stands. A candidate, a
// do-not-translate concept and a translated one are not asked about.
func TestTermProposals_KeepsATermWithItsForms(t *testing.T) {
	f := newProposalFixture(t)
	ai := &termsAI{
		terms: map[string]string{"alert": "varsel"},
		forms: map[string][]string{"varsel": {"varsler", "varselet", "melding", "Varseltekst"}},
	}
	ai.use(f.contextScanFixture)
	f.concept(t, "alert", false, term("alert", "en", model.TermPreferred))
	f.concept(t, "candidate", false, term("dashpanel", "en", model.TermProposed))
	f.concept(t, "dnt", true, term("kapi", "en", model.TermPreferred))
	f.concept(t, "done", false, term("alert text", "en", model.TermPreferred), term("varseltekst", "nb", model.TermPreferred))
	before := f.logged(t)
	ai.ask = func() {
		_, _, err := sqlterms.Rederive(asManager(t.Context()), f.tb, "alert", "", func(cp termtypes.Concept, _ bool) (termtypes.Concept, bool, error) {
			cp.Definition = "a person's edit"
			return cp, true, nil
		})
		assert.NoError(t, err)
	}

	job, summary := f.run(t, TermProposalRequest{})
	require.Equal(t, ContextScanStatusCompleted, job.Status, "error: %s", job.Error)
	assert.Equal(t, TermProposalSummary{Asked: 1, Proposed: 1}, summary)
	assert.Equal(t, [][]string{{"alert"}}, ai.asked)
	assert.Equal(t, [][]string{{"varsel"}}, ai.shaped, "only the new term's forms are asked for")
	assert.Equal(t, 104, job.TokensUsed, "both questions are paid for")

	cp, _, err := f.tb.GetConcept(t.Context(), "alert")
	require.NoError(t, err)
	assert.Equal(t, "a person's edit", cp.Definition)
	assert.Len(t, cp.Terms, 1, "a proposal is no term of the concept")
	assert.Equal(t, map[string]string{termcandidate.PropProject: proposalProject}, cp.Properties)
	assert.Equal(t, before+1, f.logged(t), "the log holds the person's edit and nothing of the job's")

	waiting := f.held(t).Waiting(cp, "en")
	require.Len(t, waiting, 1)
	assert.Equal(t, "varsel", waiting[0].Text)
	assert.Equal(t, []string{"varsler", "varselet"}, waiting[0].Forms,
		"another word is no form, nor is the spelling of a term the workspace holds")

	// The proposal waits, so a second run asks nothing.
	_, summary = f.run(t, TermProposalRequest{Again: true})
	assert.Zero(t, summary.Asked)

	// A term turned down is asked about again with what was turned down.
	down, err := f.deps.TermProposals.TurnDown(t.Context(), proposalWorkspace, waiting[0].Pair, "varsel")
	require.NoError(t, err)
	require.True(t, down)
	ai.ask = nil
	_, summary = f.run(t, TermProposalRequest{Concepts: []string{"alert"}})
	assert.Equal(t, TermProposalSummary{Asked: 1}, summary, "the same answer is not filed again")
	assert.Equal(t, []string{"varsel"}, ai.turnedDown)
}

// The job records its questions before it puts them, so when the proposals
// cannot be kept the AI is never asked and nothing is paid. Each case leaves
// the reads working and takes the write away.
func TestTermProposals_AsksNothingItCannotKeep(t *testing.T) {
	for name, breakIt := range map[string]string{
		"the workspace is gone":   `DELETE FROM workspaces WHERE id = 'ws-demo'`,
		"the table takes no rows": `ALTER TABLE term_proposals ADD CONSTRAINT no_rows CHECK (false) NOT VALID`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newProposalFixture(t)
			ai := &termsAI{terms: map[string]string{"alert": "varsel"}}
			ai.use(f.contextScanFixture)
			f.concept(t, "alert", false, term("alert", "en", model.TermPreferred))
			_, err := f.db.ExecContext(t.Context(), breakIt)
			require.NoError(t, err)

			job, _ := f.run(t, TermProposalRequest{})
			assert.NotEqual(t, ContextScanStatusCompleted, job.Status)
			assert.Empty(t, ai.asked, "the AI is not asked")
			assert.Zero(t, job.TokensUsed)
		})
	}
	t.Run("the worker has no proposals store", func(t *testing.T) {
		f := newProposalFixture(t)
		ai := &termsAI{terms: map[string]string{"alert": "varsel"}}
		ai.use(f.contextScanFixture)
		f.concept(t, "alert", false, term("alert", "en", model.TermPreferred))
		f.deps.TermProposals = nil
		job, _ := f.run(t, TermProposalRequest{})
		assert.NotEqual(t, ContextScanStatusCompleted, job.Status)
		assert.Empty(t, ai.asked)
	})
}

// A question is paid for once: a run the server starts does not put one that
// brought no usable term before, until the concept changes or a person asks.
// A call that failed without cost is put again, one that cost is not.
func TestTermProposals_AQuestionIsPaidForOnce(t *testing.T) {
	f := newProposalFixture(t)
	ai := &termsAI{terms: map[string]string{}}
	ai.use(f.contextScanFixture)
	f.concept(t, "alert", false, term("alert", "en", model.TermPreferred))
	asks := func(req TermProposalRequest) int {
		t.Helper()
		before := len(ai.asked)
		f.run(t, req)
		return len(ai.asked) - before
	}
	assert.Equal(t, 1, asks(TermProposalRequest{}))
	assert.Zero(t, asks(TermProposalRequest{}), "it gave no answer the first time")
	assert.Equal(t, 1, asks(TermProposalRequest{Again: true}), "a person may ask again")

	_, _, err := sqlterms.Rederive(asManager(t.Context()), f.tb, "alert", "", func(cp termtypes.Concept, _ bool) (termtypes.Concept, bool, error) {
		cp.Definition = "a sentence that warns"
		return cp, true, nil
	})
	require.NoError(t, err)
	ai.err = errors.New("the provider is down")
	assert.Equal(t, 1, asks(TermProposalRequest{}), "a changed concept is a new question")
	assert.Equal(t, 1, asks(TermProposalRequest{}), "a call that cost nothing is made again")
	ai.usage = aiprovider.TokenUsage{InputTokens: 40}
	assert.Equal(t, 1, asks(TermProposalRequest{}))
	assert.Zero(t, asks(TermProposalRequest{}), "one that cost is not")
}

// Deleting a concept removes what is proposed for it, in the same write.
func TestTermProposals_GoWithTheirConcept(t *testing.T) {
	f := newProposalFixture(t)
	(&termsAI{terms: map[string]string{"alert": "varsel", "flow": "flyt"}}).use(f.contextScanFixture)
	f.concept(t, "alert", false, term("alert", "en", model.TermPreferred))
	f.concept(t, "flow", false, term("flow", "en", model.TermPreferred))
	_, summary := f.run(t, TermProposalRequest{})
	require.Equal(t, 2, summary.Proposed)

	_, rev, _, err := f.tb.GetConceptAt(t.Context(), "alert")
	require.NoError(t, err)
	require.NoError(t, f.tb.DeleteConceptAt(asManager(t.Context()), "alert", rev))
	held := f.held(t)
	assert.Empty(t, held["alert"])
	assert.Equal(t, "flyt", held["flow"]["nb"].Text)
}

// TestTermProposalTargets orders the questions by reach, narrows them to the
// concepts named, and leaves out what another project holds.
func TestTermProposalTargets(t *testing.T) {
	p := &store.Project{ID: "p", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}}
	mk := func(id, text string, reach string) termtypes.Concept {
		return termtypes.Concept{ID: id, Terms: []termtypes.Term{term(text, "en", model.TermPreferred)},
			Properties: map[string]string{termcandidate.PropReachBlocks: reach}}
	}
	concepts := []termtypes.Concept{mk("a", "alpha", "2"), mk("b", "beta", "9"), mk("c", "gamma", "5")}
	concepts = append(concepts, termtypes.Concept{ID: "x", Terms: []termtypes.Term{term("other", "en", model.TermPreferred)},
		Properties: map[string]string{termcandidate.PropProject: "another"}})
	ids := func(ts []termProposalTarget) []string {
		out := []string{}
		for _, t := range ts {
			out = append(out, t.Concept)
		}
		return out
	}
	assert.Equal(t, []string{"b", "c", "a"}, ids(termProposalTargets(concepts, nil, p, TermProposalRequest{}, "j")))
	assert.Equal(t, []string{"a"}, ids(termProposalTargets(concepts, nil, p, TermProposalRequest{Concepts: []string{"a"}}, "j")))
}

// A request for work the worker does not know fails. Read past, it would run
// as a scan of the whole project.
func TestContextScanWorker_RefusesARequestItDoesNotKnow(t *testing.T) {
	f := newContextScanFixture(t)
	job := &ContextScanJob{
		ID: id.New(), WorkspaceID: "ws-demo", WorkspaceSlug: "acme", Status: ContextScanStatusQueued,
		Request: json.RawMessage(`{"paste_text":"We build Bowrain.","term_forms":{"concepts":["alert"]}}`),
	}
	require.NoError(t, f.deps.Store.CreateContextScanJob(t.Context(), job))
	require.Error(t, processContextScanJob(t.Context(), f.deps, job.ID))
	got, err := f.deps.Store.GetContextScanJob(t.Context(), job.ID)
	require.NoError(t, err)
	assert.NotEqual(t, ContextScanStatusCompleted, got.Status)
	assert.Zero(t, got.TokensUsed)
}
