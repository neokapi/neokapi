package server

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/neokapi/neokapi/terms"
)

// wireTermProposalJobs gives a server a real job store and an in-memory
// queue, and returns the queue. A server that keeps no proposals gets a store
// of them too, for the workspace the deck routes serve.
func wireTermProposalJobs(t *testing.T, srv *Server) *jobs.ChannelQueue {
	t.Helper()
	db := pgtest.NewTestDB(t)
	store, err := jobs.NewContextScanJobStore(db)
	require.NoError(t, err)
	if srv.TermProposals == nil {
		_, err := db.ExecContext(t.Context(), `INSERT INTO workspaces (id, name, slug) VALUES ('ws', 'WS', 'ws')`)
		require.NoError(t, err)
		srv.TermProposals, err = termproposal.NewStore(t.Context(), db)
		require.NoError(t, err)
	}
	q := jobs.NewChannelQueue(8)
	srv.ContextScanStore, srv.ContextScanQueue = store, q
	return q
}

// nextTermProposalJob reads the job the queue holds and its request.
func nextTermProposalJob(t *testing.T, srv *Server, q *jobs.ChannelQueue) jobs.ContextScanRequest {
	t.Helper()
	jobID, ack, _, err := q.Dequeue(t.Context())
	require.NoError(t, err)
	ack()
	job, err := srv.ContextScanStore.GetContextScanJob(t.Context(), jobID)
	require.NoError(t, err)
	var req jobs.ContextScanRequest
	require.NoError(t, json.Unmarshal(job.Request, &req))
	return req
}

func translationCard(conceptID, locale string) func(contextDeckCard) bool {
	return func(c contextDeckCard) bool {
		return c.Item.Kind == itemTermProposal && c.Item.ID == conceptID+termProposalSep+locale
	}
}

// proposeTranslation files a target-term proposal the way the job does.
func proposeTranslation(t *testing.T, srv *Server, wsID, cid string, locale model.LocaleID, text string, forms ...string) {
	t.Helper()
	pair := termproposal.Pair{Concept: cid, Locale: locale}
	require.NoError(t, srv.TermProposals.Ask(t.Context(), wsID, "job", []termproposal.Question{{Pair: pair}}))
	n, err := srv.TermProposals.File(t.Context(), wsID, "job", []termproposal.Answer{{Pair: pair, Text: text, Forms: forms}})
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

// registerDeckTermsAI registers a provider that answers the questions of a
// term-proposal job, and returns its name.
var registerDeckTermsAI = sync.OnceValue(func() aiprovider.ProviderID {
	const name aiprovider.ProviderID = "deck-terms-test"
	aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: name, Label: "Deck terms test", Local: true},
		func(aiprovider.Config) aiprovider.LLMProvider {
			mock := aiprovider.NewMockProvider()
			mock.ChatStructuredFunc = func(_ context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
				var out any = map[string]any{"terms": []tools.TermExpansion{{Term: "flytgraf", Forms: []string{"flytgrafer", "flytgrafen"}}}}
				if schema.Name == "term_translations" {
					var reqs []tools.TermTranslateRequest
					if err := json.Unmarshal([]byte(messages[len(messages)-1].Text()), &reqs); err != nil {
						return nil, err
					}
					answers := make([]tools.TermTranslation, len(reqs))
					for i, r := range reqs {
						answers[i] = tools.TermTranslation{ID: r.ID, Term: "flytgraf"}
					}
					out = map[string]any{"terms": answers}
				}
				b, err := json.Marshal(out)
				return &aiprovider.ChatResponse{Content: string(b), Usage: aiprovider.TokenUsage{InputTokens: 10}}, err
			}
			return mock
		})
	return name
})

// A term the context scan files, a manager keeps, the proposal job translates
// and a person keeps goes through the server's own stores: the terms store
// with its log and admission, and the worker as it is wired. The kept term
// stands with the forms the card showed, in the name of the person who kept
// it, and neither card waits any longer.
func TestContextDeck_AProposedTermFromTheScanToTheTerms(t *testing.T) {
	env, f := writerEnv(t)
	ctx := t.Context()
	require.NoError(t, env.s.AuthStore.SetSoDMode(ctx, "test-ws", platauth.SoDOff))
	q := wireTermProposalJobs(t, env.s)
	opened, err := env.s.wsStores.getTerms(ctx, "test")
	require.NoError(t, err)
	tb, ok := opened.(*sqlterms.PostgresStore)
	require.True(t, ok)
	res, err := termcandidate.File(principal.WithContext(ctx, principal.SystemOf(f.A)), tb, f.A, "en", []termcandidate.Candidate{{
		Term: "Flowgraph", Definition: "steps that run in order", Reach: termcandidate.Reach{Blocks: 40},
	}}, nil, termcandidate.ScanIdentity, time.Now().UTC(), termcandidate.Scan{})
	require.NoError(t, err)
	require.Len(t, res.Filed, 1)
	cid := res.Filed[0]
	status, raw := keepAs(t, env, f, pManager, conceptCard(t, deckAs(t, env, f, pManager), "Flowgraph"))
	require.Equal(t, http.StatusOK, status, raw)

	work, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = jobs.RunContextScanWorker(work, &jobs.ContextScanWorkerDeps{
			Store: env.s.ContextScanStore, Queue: q, BlobStore: env.s.BlobStore,
			Platform:     &jobs.PlatformProviderConfig{Provider: string(registerDeckTermsAI())},
			ContentStore: env.cs, TermProposals: env.s.TermProposals,
			TermsResolver: jobs.TermsResolverFunc(func(string) (terms.Terminology, error) {
				return tb.WithRecorder(&termslog.Log{WorkspaceID: "test-ws", Content: env.cs, Tool: "bowrain-worker"}), nil
			}),
		})
	}()
	require.Eventually(t, func() bool {
		held, err := env.s.TermProposals.In(ctx, "test-ws")
		return err == nil && held[cid]["nb"].Text != ""
	}, 20*time.Second, 20*time.Millisecond, "the keep starts the job and the job files its answer")
	stop()
	<-stopped

	tr := deckCardWhere(t, deckAs(t, env, f, pManager), translationCard(cid, "nb"))
	require.NotNil(t, tr.Translation)
	assert.Equal(t, contextDeckTranslation{
		Term: "Flowgraph", Proposed: "flytgraf", Forms: []string{"flytgrafer", "flytgrafen"}, Locale: "nb",
	}, *tr.Translation)
	require.NotNil(t, tr.Reach)
	assert.Equal(t, 40, tr.Reach.Blocks)
	assert.Equal(t, platauth.ProposalToolName, tr.Author.Name)
	assert.Equal(t, contextop.BasisAgentAuthored, tr.Basis)
	assert.Equal(t, []string{"keep", "edit", "reject", "later"}, tr.Actions)
	status, raw = keepAs(t, env, f, pManager, tr)
	require.Equal(t, http.StatusOK, status, raw)

	cp, _, err := tb.GetConcept(ctx, cid)
	require.NoError(t, err)
	rule, ok := terms.RuleForConcept(cp, "en", "nb")
	require.True(t, ok)
	assert.Equal(t, "flytgraf", rule.Replacement)
	assert.Equal(t, []string{"flytgrafer", "flytgrafen"}, rule.ReplacementForms)
	entries, err := admission.ReadProjectLog(ctx, env.cs, f.A, f.KeyA)
	require.NoError(t, err)
	assert.Equal(t, matrixManager, entries[len(entries)-2].PushedBy.UserID, "the term, before the review of its concept")
	assert.Equal(t, matrixManager, entries[len(entries)-1].PushedBy.UserID)
	for _, c := range deckAs(t, env, f, pManager).Cards {
		assert.NotEqual(t, cid, c.Item.ID, "the concept is reviewed as it now reads")
		assert.NotEqual(t, deckKindTermTranslation, c.Kind)
	}
	held, err := env.s.TermProposals.In(ctx, "test-ws")
	require.NoError(t, err)
	assert.Empty(t, held[cid], "an answered proposal is gone")
}

// proposedOn is a project with a term and a target term proposed for it, on
// the full server.
type proposedOn struct {
	*matrixEnv
	f   *matrixFixture
	tb  *sqlterms.PostgresStore
	cid string
}

// proposedTermOn proposes a target term for a term of project A alone, and
// proposedTermIn for a term of projectID, or of the whole workspace when that
// is empty.
func proposedTermOn(t *testing.T, mode platauth.SoDMode) *proposedOn {
	t.Helper()
	return proposedTermIn(t, mode, func(f *matrixFixture) string { return f.A })
}

func proposedTermIn(t *testing.T, mode platauth.SoDMode, projectID func(*matrixFixture) string) *proposedOn {
	t.Helper()
	env, f := writerEnv(t)
	opened, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	tb, ok := opened.(*sqlterms.PostgresStore)
	require.True(t, ok)
	env.ask(t, pAdmin, f, http.MethodPost, "/concepts", AddConceptRequest{
		ProjectID: projectID(f), Definition: "a sentence that warns",
		Terms: []TermInfoResponse{{Text: "alert", Locale: "en", Status: string(model.TermApproved)}},
	}, nil)
	p := &proposedOn{matrixEnv: env, f: f, tb: tb, cid: env.conceptIDWithTerm(t, "alert")}
	proposeTranslation(t, env.s, "test-ws", p.cid, "nb", "varsel", "varsler", "varselet")
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", mode))
	return p
}

func (p *proposedOn) card(t *testing.T) contextDeckCard {
	t.Helper()
	return deckCardWhere(t, deckAs(t, p.matrixEnv, p.f, pManager), translationCard(p.cid, "nb"))
}

// decide sends a manager's decision about the card and returns the status and
// what the server answered.
func (p *proposedOn) decide(t *testing.T, card contextDeckCard, action, text string, forms *[]string) (int, string) {
	t.Helper()
	return p.decideAs(t, pManager, card, action, text, forms)
}

func (p *proposedOn) decideAs(t *testing.T, who principalKind, card contextDeckCard, action, text string, forms *[]string) (int, string) {
	t.Helper()
	status, raw := p.send(t, who, p.f, http.MethodPost, "/api/v1/test/"+p.f.A+"/context/deck/decide", contextDeckDecideRequest{
		Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: action, Text: text, Forms: forms,
	})
	return status, string(raw)
}

// target is the concept's Norwegian term as the store holds it.
func (p *proposedOn) target(t *testing.T) (termtypes.Term, bool) {
	t.Helper()
	cp, _, err := p.tb.GetConcept(t.Context(), p.cid)
	require.NoError(t, err)
	for _, term := range cp.Terms {
		if term.Locale == "nb" {
			return term, true
		}
	}
	return termtypes.Term{}, false
}

// A keep writes the term and exactly the forms the person kept. Without a
// word about the forms, the proposed term keeps the proposed ones and a term
// in the person's own wording takes none of them.
func TestContextDeck_AKeepWritesTheFormsThePersonKept(t *testing.T) {
	for _, tc := range []struct {
		name  string
		text  string
		forms *[]string
		term  string
		want  []string
	}{
		{"as proposed", "", nil, "varsel", []string{"varsler", "varselet"}},
		{"one form left out", "", &[]string{"varsler"}, "varsel", []string{"varsler"}},
		{"no forms", "", &[]string{}, "varsel", nil},
		{"a form added", "", &[]string{"varsler", "varselet", "varslene"}, "varsel", []string{"varsler", "varselet", "varslene"}},
		{"own wording", "melding", nil, "melding", nil},
		{"own wording and forms", "melding", &[]string{"meldinger", " Melding ", "meldinger"}, "melding", []string{"meldinger"}},
		{"the proposed wording sent back", "varsel", nil, "varsel", []string{"varsler", "varselet"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := proposedTermOn(t, platauth.SoDOff)
			status, raw := p.decide(t, p.card(t), deckActionKeep, tc.text, tc.forms)
			require.Equal(t, http.StatusOK, status, raw)
			term, ok := p.target(t)
			require.True(t, ok)
			assert.Equal(t, tc.term, term.Text)
			assert.Equal(t, model.TermPreferred, term.Status)
			assert.Equal(t, tc.want, term.Forms)
		})
	}
}

// Under block, a proposed target term has no keep basis: no record yet
// proves the proposal job's work its own (#4205). Under warn, a term or a form
// of the reviewer's own is kept and recorded as a conflict, and leaving a
// proposed form out is not one.
func TestContextDeck_AProposedTermUnderSeparationOfDuties(t *testing.T) {
	t.Run("block", func(t *testing.T) {
		p := proposedTermOn(t, platauth.SoDBlock)
		card := p.card(t)
		assert.Equal(t, keepRefusedUnknownAuthor, card.KeepRefused)
		for _, text := range []string{"melding", ""} {
			status, raw := p.decide(t, card, deckActionKeep, text, nil)
			assert.Equal(t, http.StatusForbidden, status)
			assert.Contains(t, raw, deckCodeNotOffered)
		}
		status, _ := p.decide(t, card, deckActionKeep, "", &[]string{"varsla"})
		assert.Equal(t, http.StatusForbidden, status)
		_, ok := p.target(t)
		assert.False(t, ok, "no target term is kept")
		assert.Equal(t, card.Revision, p.card(t).Revision, "the proposal stays as filed")
	})
	for _, tc := range []struct {
		name  string
		text  string
		forms *[]string
		own   bool
	}{
		{"as proposed", "", nil, false},
		{"a form left out", "", &[]string{"varsler"}, false},
		{"a form of their own", "", &[]string{"varsla"}, true},
		{"a term of their own", "melding", nil, true},
	} {
		t.Run("warn, "+tc.name, func(t *testing.T) {
			p := proposedTermOn(t, platauth.SoDWarn)
			if p.s.EventBus == nil {
				bus := event.NewChannelEventBus()
				t.Cleanup(bus.Close)
				p.s.EventBus = bus
			}
			snapshot, stop := collectEvents(t, p.s)
			defer stop()
			status, raw := p.decide(t, p.card(t), deckActionKeep, tc.text, tc.forms)
			require.Equal(t, http.StatusOK, status, raw)
			// Events arrive in the order they were published, so once this
			// one is there every event of the keep is.
			p.s.EventBus.Publish(platev.Event{Type: "test.after"})
			require.Eventually(t, func() bool {
				_, ok := findEvent(snapshot(), "test.after")
				return ok
			}, 5*time.Second, 10*time.Millisecond)
			_, conflict := findEvent(snapshot(), "sod.violation")
			assert.Equal(t, tc.own, conflict)
		})
	}
}

// Rejecting a proposed term takes it out of the deck, remembers it, and leaves
// the concept as it is, so no review of the concept is called for again.
func TestContextDeck_RejectingAProposedTermLeavesTheConcept(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	_, before, _, err := p.tb.GetConceptAt(t.Context(), p.cid)
	require.NoError(t, err)
	card := p.card(t)
	status, raw := p.decide(t, card, deckActionReject, "", nil)
	require.Equal(t, http.StatusOK, status, raw)
	assert.Contains(t, raw, deckOutcomeDropped)
	_, after, _, err := p.tb.GetConceptAt(t.Context(), p.cid)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	for _, c := range deckAs(t, p.matrixEnv, p.f, pManager).Cards {
		assert.NotEqual(t, deckKindTermTranslation, c.Kind)
	}
	held, err := p.s.TermProposals.In(t.Context(), "test-ws")
	require.NoError(t, err)
	assert.Equal(t, []string{"varsel"}, held[p.cid]["nb"].TurnedDown)
	status, raw = p.decide(t, card, deckActionReject, "", nil)
	assert.Equal(t, http.StatusConflict, status)
	assert.Contains(t, raw, deckCodeNotPending)
}

// A decision is about the proposal and the concept the person saw. An edit
// made since the deal stays, and the keep is refused with the card as it now
// stands, which can be kept. So is one of a proposal replaced since. A concept
// that got its term by hand asks nothing any more.
func TestConceptWriters_ATranslationDecisionKeepsAnEditMadeMeanwhile(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	card := p.card(t)
	p.editConcept(t, pAdmin, p.f, "alert", func(r *UpdateConceptRequest) { r.Definition = personsEdit })
	status, raw := p.decide(t, card, deckActionKeep, "", nil)
	require.Equal(t, http.StatusConflict, status, raw)
	assert.Contains(t, raw, deckCodeStale)
	_, ok := p.target(t)
	assert.False(t, ok)
	status, raw = p.decide(t, p.card(t), deckActionKeep, "", nil)
	require.Equal(t, http.StatusOK, status, raw)
	cp, _, err := p.tb.GetConcept(t.Context(), p.cid)
	require.NoError(t, err)
	assert.Equal(t, personsEdit, cp.Definition, "the person's edit stays")
	_, ok = p.target(t)
	assert.True(t, ok, "and the term lands on it")

	p = proposedTermOn(t, platauth.SoDOff)
	card = p.card(t)
	require.NoError(t, termproposal.Forget(t.Context(), p.cs.DB(), "test-ws", []string{p.cid}))
	proposeTranslation(t, p.s, "test-ws", p.cid, "nb", "melding")
	status, raw = p.decide(t, card, deckActionKeep, "", nil)
	assert.Equal(t, http.StatusConflict, status)
	assert.Contains(t, raw, deckCodeStale)
	_, ok = p.target(t)
	assert.False(t, ok)

	card = p.card(t)
	p.editConcept(t, pAdmin, p.f, "alert", func(r *UpdateConceptRequest) {
		r.Terms = append(r.Terms, TermInfoResponse{Text: "advarsel", Locale: "nb", Status: string(model.TermApproved)})
	})
	status, raw = p.decide(t, card, deckActionKeep, "", nil)
	assert.Equal(t, http.StatusConflict, status)
	assert.Contains(t, raw, deckCodeNotPending)
	term, _ := p.target(t)
	assert.Equal(t, "advarsel", term.Text)
}

// A keep acts on the concept as the card showed it. Somebody who changes the
// concept in one of the card's languages in between has the keep refused with
// the card as it now stands, and a term kept in a third language does not.
func TestContextDeck_AKeepActsOnTheConceptTheCardShowed(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	proposeTranslation(t, p.s, "test-ws", p.cid, "de", "Warnung")
	deck := deckAs(t, p.matrixEnv, p.f, pManager)
	nb, de := deckCardWhere(t, deck, translationCard(p.cid, "nb")), deckCardWhere(t, deck, translationCard(p.cid, "de"))
	require.NotEmpty(t, nb.BaseRevision)
	status, raw := p.decide(t, de, deckActionKeep, "", nil)
	require.Equal(t, http.StatusOK, status, raw)
	assert.Equal(t, nb.BaseRevision, p.card(t).BaseRevision)

	p.editConcept(t, pAdmin, p.f, "alert", func(r *UpdateConceptRequest) {
		r.Terms = append(r.Terms, TermInfoResponse{Text: "varsel", Locale: "nb", Status: string(model.TermDeprecated)})
	})
	status, raw = p.decide(t, nb, deckActionKeep, "", nil)
	require.Equal(t, http.StatusConflict, status, raw)
	var refusal struct {
		Code string          `json:"code"`
		Card contextDeckCard `json:"card"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &refusal))
	assert.Equal(t, deckCodeStale, refusal.Code)
	assert.Equal(t, p.card(t).BaseRevision, refusal.Card.BaseRevision)
	term, _ := p.target(t)
	assert.Equal(t, model.TermDeprecated, term.Status)

	// The write itself is checked as well, for a change after the deal.
	src := deckSource{project: &platstore.Project{ID: p.f.A, DefaultSourceLanguage: "en"}, wsID: "test-ws", wsSlug: "test"}
	_, err := p.s.keepProposal(t.Context(), src, termproposal.Pair{Concept: p.cid, Locale: "nb"}, "varsel", nb.BaseRevision, termWording{text: "varsel"})
	require.ErrorIs(t, err, storage.ErrStale)

	nb.BaseRevision = ""
	status, raw = p.decide(t, nb, deckActionKeep, "", nil)
	assert.Equal(t, http.StatusPreconditionRequired, status, raw)
}

// The write that keeps a term and the row it answers stand or fall together:
// a keep the terms refuse leaves the proposal waiting.
func TestContextDeck_AKeepThatIsNotWrittenLeavesTheProposal(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	src := deckSource{project: &platstore.Project{ID: p.f.A, DefaultSourceLanguage: "en"}, wsID: "test-ws", wsSlug: "test"}
	pair := termproposal.Pair{Concept: p.cid, Locale: "nb"}
	_, err := p.s.keepProposal(t.Context(), src, pair, "varsel", p.card(t).BaseRevision, termWording{text: "varsel"})
	require.Error(t, err, "no member is named for the write")
	_, ok := p.target(t)
	assert.False(t, ok)
	assert.Equal(t, "varsel", p.card(t).Translation.Proposed)
}

// What the server proposes is a question to a person: a tool is offered no
// decision on it, whatever its token may do, and one it sends all the same is
// refused.
func TestContextDeck_AToolDecidesNoProposalOfTheServer(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	res, err := termcandidate.File(principal.WithContext(t.Context(), principal.SystemOf(p.f.A)), p.tb, p.f.A, "en", []termcandidate.Candidate{{
		Term: "Flowgraph", Definition: "steps that run in order", Reach: termcandidate.Reach{Blocks: 40},
	}}, nil, termcandidate.ScanIdentity, time.Now().UTC(), termcandidate.Scan{})
	require.NoError(t, err)
	require.Len(t, res.Filed, 1)
	logged := p.loggedOps(t, p.f)

	deck := deckAs(t, p.matrixEnv, p.f, pTool)
	for name, card := range map[string]contextDeckCard{
		"proposed translation": deckCardWhere(t, deck, translationCard(p.cid, "nb")),
		"candidate":            conceptCard(t, deck, "Flowgraph"),
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, []string{deckActionLater}, card.Actions)
			assert.Equal(t, keepRefusedNoPermission, card.KeepRefused)
			for _, tc := range []struct{ action, text string }{{deckActionKeep, ""}, {deckActionKeep, "melding"}, {deckActionReject, ""}} {
				status, raw := p.decideAs(t, pTool, card, tc.action, tc.text, nil)
				assert.Equal(t, http.StatusForbidden, status, "%s %q: %s", tc.action, tc.text, raw)
				assert.Contains(t, raw, deckCodeNotOffered)
			}
		})
	}
	assert.Equal(t, logged, p.loggedOps(t, p.f), "nothing is recorded")
	project, err := p.s.ContentStore.GetProject(t.Context(), p.f.A)
	require.NoError(t, err)
	assert.Empty(t, termcandidate.Rejected(project.Properties))
	deck = deckAs(t, p.matrixEnv, p.f, pManager)
	for _, card := range []contextDeckCard{deckCardWhere(t, deck, translationCard(p.cid, "nb")), conceptCard(t, deck, "Flowgraph")} {
		assert.Contains(t, card.Actions, deckActionKeep, "both still wait for a person")
	}
}

// Turning a proposed term down is a decision about the project's terms, and
// the log of events names who made it, as it does for a keep.
func TestContextDeck_RejectingAProposedTermIsRecorded(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	snapshot, stop := collectEvents(t, p.s)
	defer stop()
	status, raw := p.decide(t, p.card(t), deckActionReject, "", nil)
	require.Equal(t, http.StatusOK, status, raw)
	var got []platev.Event
	require.Eventually(t, func() bool {
		got = slices.DeleteFunc(snapshot(), func(ev platev.Event) bool { return ev.Type != platev.EventContextRecorded })
		return len(got) > 0
	}, 2*time.Second, 20*time.Millisecond)
	require.Len(t, got, 1)
	assert.Equal(t, matrixManager, got[0].Actor)
	assert.Equal(t, p.f.A, got[0].ProjectID)
	change := platev.ParseContextChange(got[0].Data)
	assert.Equal(t, platev.ContextItemTerm, change.ItemKind)
	assert.Equal(t, platev.ContextOpDrop, change.Operation)
	assert.Equal(t, p.cid, change.ItemID)
	require.Len(t, change.Samples, 1)
	assert.Equal(t, "varsel", change.Samples[0].Term)
	assert.Equal(t, "nb", got[0].Data["locale"])
}

// A proposal is of a concept: when the concept is deleted, what the server
// proposed and what was turned down for it goes too.
func TestContextDeck_ADeletedConceptTakesItsProposals(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	status, raw := p.decide(t, p.card(t), deckActionReject, "", nil)
	require.Equal(t, http.StatusOK, status, raw)
	proposeTranslation(t, p.s, "test-ws", p.cid, "fr", "alerte")
	p.mergeOps(t, pAdmin, pOwner, p.f, map[string]any{
		"op": knowledge.OpConceptDelete, "base_rev": 0, "payload": knowledge.ConceptDeletePayload{ConceptID: p.cid},
	})
	_, found, err := p.tb.GetConcept(t.Context(), p.cid)
	require.NoError(t, err)
	require.False(t, found)
	held, err := p.s.TermProposals.In(t.Context(), "test-ws")
	require.NoError(t, err)
	assert.Empty(t, held)
}

// TestContextDeck_TranslationFollowsItsConcept: a proposal for a concept
// still waiting for review is dealt right after that concept's card.
func TestContextDeck_TranslationFollowsItsConcept(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs, _, tb, srv := deckServer(t, caller)
	wireTermProposalJobs(t, srv)
	pid := seedDecideParity(t, e, cs)
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{
		ID: "c-workspace", Terms: []termtypes.Term{{Text: "workspace", Locale: "en", Status: model.TermPreferred}},
		Properties: map[string]string{termcandidate.PropProject: pid}, CreatedAt: at, UpdatedAt: at,
	}))
	fileCandidate(t, tb, pid, "Flowgraph", termcandidate.Reach{Blocks: 9}, nil)
	proposeTranslation(t, srv, "ws", "c-workspace", "fr", "espace de travail")

	cards := readContextDeck(t, e, pid, "").Cards
	concept := slices.IndexFunc(cards, func(c contextDeckCard) bool { return c.Item.ID == "c-workspace" })
	require.GreaterOrEqual(t, concept, 0)
	require.Less(t, concept+1, len(cards))
	assert.True(t, translationCard("c-workspace", "fr")(cards[concept+1]), "the proposal follows its source term")
	assert.True(t, cards[0].Proposed, "candidates still lead")
}

// Who is dealt a proposal: a reviewer whose languages it is in, in a project
// where its concept applies. What the server holds for a concept of another
// project, or of another workspace, is on no card.
func TestContextDeck_AProposedTermIsDealtWhereItsConceptIs(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs, _, tb, srv := deckServer(t, caller)
	wireTermProposalJobs(t, srv)
	pid := seedDecideParity(t, e, cs)
	other := seedDecideParity(t, e, cs)
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{
		ID: "c-other", Terms: []termtypes.Term{{Text: "harbour", Locale: "en", Status: model.TermPreferred}},
		Properties: map[string]string{termcandidate.PropProject: other},
	}))
	proposeTranslation(t, srv, "ws", "c-memory", "fr", "mémoire de contenu")
	proposeTranslation(t, srv, "ws", "c-other", "fr", "port")
	proposeTranslation(t, srv, "ws", "c-gone", "fr", "disparu")
	dealt := func(pid string) []string {
		t.Helper()
		out := []string{}
		for _, c := range readContextDeck(t, e, pid, "").Cards {
			if c.Kind == deckKindTermTranslation {
				out = append(out, c.Translation.Proposed)
			}
		}
		slices.Sort(out)
		return out
	}
	assert.Equal(t, []string{"mémoire de contenu"}, dealt(pid))
	assert.Equal(t, []string{"mémoire de contenu", "port"}, dealt(other))
	caller.languages = []string{"de"}
	assert.Empty(t, dealt(other))
}

// TestProposeTermTranslations_StartsAJob: the endpoint counts the concept
// and language pairs with no term and starts a job for the project, and
// starts none when nothing waits. A person's request asks again for a pair
// the AI gave no answer to, which a run the server starts does not.
func TestProposeTermTranslations_StartsAJob(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs, _, _, srv := deckServer(t, caller)
	q := wireTermProposalJobs(t, srv)
	pid := seedDecideParity(t, e, cs)

	var out termProposalsResponse
	require.Equal(t, http.StatusAccepted, decideRoute(t, e, http.MethodPost, pid, "/context/term-proposals", nil, &out))
	assert.Equal(t, 1, out.Waiting, "content memory has no French term")
	assert.NotEmpty(t, out.JobID)
	req := nextTermProposalJob(t, srv, q)
	assert.Equal(t, pid, req.Project)
	assert.Equal(t, &jobs.TermProposalRequest{Again: true}, req.TermProposals)

	proposeTranslation(t, srv, "ws", "c-memory", "fr", "mémoire de contenu")
	out = termProposalsResponse{}
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/context/term-proposals", nil, &out))
	assert.Zero(t, out.Waiting)
	assert.Empty(t, out.JobID)
}
