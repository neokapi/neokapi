package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/contextchange"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/terms"
)

// deckKindTermTranslation is a card proposing the term a kept concept takes
// in one target language.
const deckKindTermTranslation = "term_translation"

// itemTermProposal names a proposed target term: its id is the concept id
// and the target locale, joined by termProposalSep. The ledger records no
// attestation of one: keeping it writes a term of the concept, and the
// concept is what the deck attests.
const (
	itemTermProposal contextop.ItemKind = "term_proposal"
	termProposalSep  string             = "/"
)

// contextDeckTranslation is what a term-translation card proposes.
type contextDeckTranslation struct {
	// Term is the concept's source-language term.
	Term string `json:"term"`
	// Proposed is the term proposed in Locale, and Forms are the other forms
	// proposed with it: the plural, the definite form, a case ending.
	Proposed string   `json:"proposed"`
	Forms    []string `json:"forms,omitempty"`
	Locale   string   `json:"locale"`
	// Suggested is what members who may not decide the proposal suggest for
	// it, oldest first: all of it to a reader who may decide the proposal, and
	// their own to anybody else.
	Suggested []contextDeckSuggestion `json:"suggested,omitempty"`
}

// contextDeckSuggestion is the wording one member suggests for a proposed
// target term.
type contextDeckSuggestion struct {
	// By is the member's shown name, empty for one who has none, and Mine
	// says they are the reader.
	By    string    `json:"by"`
	Mine  bool      `json:"mine,omitempty"`
	Text  string    `json:"text"`
	Forms []string  `json:"forms,omitempty"`
	At    time.Time `json:"at"`
	user  string
}

// judgeTranslation judges a card of a proposed target term for its reader, who
// decides it, or suggests one wording for it, or neither (card.may). The
// card's revision is a digest of the wordings it shows, so a proposal replaced
// by another, or suggested on since, is a new card.
func (card *contextDeckCard) judgeTranslation(rv deckReviewer, bound bool) {
	tr := card.Translation
	if card.may != termDecides {
		tr.Suggested = slices.DeleteFunc(tr.Suggested, func(sg contextDeckSuggestion) bool { return !sg.Mine })
	}
	shown := append([]string{tr.Locale, tr.Proposed}, tr.Forms...)
	for _, sg := range tr.Suggested {
		shown = append(append(shown, "", sg.user, sg.Text), sg.Forms...)
	}
	sum := sha256.Sum256([]byte(partjoin.NUL(shown...)))
	card.Revision = "p" + hex.EncodeToString(sum[:8])

	// The term becomes the preferred one, which needs the review permission too.
	decides := card.may == termDecides && rv.perms.Has(reviewPermission)
	suggests := card.may != termNothing && !decides
	card.judge(rv, platauth.PermManageTerms, decides, bound, suggests && len(tr.Suggested) == 0)
	if bound && card.may == termDecides && !decides {
		card.Actions = append(card.Actions, deckActionReject)
	}
	if suggests && len(tr.Suggested) > 0 {
		card.KeepRefused = keepRefusedSuggested
	}
}

// termProposalItem is the item a concept's proposal for locale is dealt as.
func termProposalItem(conceptID string, locale model.LocaleID) contextop.ItemRef {
	return contextop.ItemRef{Kind: itemTermProposal, ID: conceptID + termProposalSep + string(locale)}
}

// parseTermProposalItem reads the concept id and the locale back from a
// term-proposal item.
func parseTermProposalItem(item contextop.ItemRef) (string, model.LocaleID, bool) {
	if item.Kind != itemTermProposal {
		return "", "", false
	}
	cid, loc, ok := strings.Cut(item.ID, termProposalSep)
	return cid, model.LocaleID(loc), ok && cid != "" && loc != ""
}

// translationCards are the cards of the target terms proposed for a concept
// that still lacks them, one per locale, each placed where the concept card
// stands: the same reach, where and time. judgeTranslation makes each the
// reader's.
func (s *Server) translationCards(ctx context.Context, cp termtypes.Concept, proposed []termproposal.Proposal, concept contextDeckCard, source model.LocaleID, reader string, names map[string]string) ([]contextDeckCard, error) {
	var out []contextDeckCard
	for _, tr := range proposed {
		base, err := termcandidate.TranslationRevision(cp, source, tr.Locale)
		if err != nil {
			return nil, err
		}
		write := proposedWrite(cp, source, tr)
		var suggested []contextDeckSuggestion
		for _, sg := range tr.Suggested {
			name, _ := s.memberName(ctx, sg.User, names)
			suggested = append(suggested, contextDeckSuggestion{By: name, Mine: sg.User == reader, Text: sg.Text, Forms: sg.Forms, At: sg.At, user: sg.User})
		}
		out = append(out, contextDeckCard{
			Item:         termProposalItem(cp.ID, tr.Locale),
			Kind:         deckKindTermTranslation,
			BaseRevision: base,
			Text:         cp.Definition,
			Language:     string(tr.Locale),
			Translation: &contextDeckTranslation{
				Term: termcandidate.SourceText(cp, source), Proposed: tr.Text, Forms: tr.Forms, Locale: string(tr.Locale),
				Suggested: suggested,
			},
			Writes: []contextDeckWrite{write}, WriteCount: 1,
			concept: cp,
			Where:   concept.Where,
			Reach:   concept.Reach,
			At:      concept.At,
			Author:  s.memberAuthor(ctx, termcandidate.ProposerIdentity, names),
		})
	}
	return out, nil
}

// proposedWrite is what keeping the proposal tr as it is worded would leave of
// the concept, beside what the concept is now.
func proposedWrite(cp termtypes.Concept, source model.LocaleID, tr termproposal.Proposal) contextDeckWrite {
	was := termcandidate.InLanguages(cp, source, tr.Locale)
	now := was
	termcandidate.KeepTranslation(&now, tr.Locale, tr.Text, tr.Forms)
	applies := appliesInProjects
	switch projects := termscope.Projects(cp); len(projects) {
	case 0:
		applies = appliesInWorkspace
	case 1:
		applies = appliesInProject
	}
	before, write := deckWrite(was, source), deckWrite(now, source)
	before.Applies, write.Applies = applies, applies
	write.Was = &before
	return write
}

// withoutSuggested leaves out the proposals the reader meets as a member's
// suggestion in the review queue (settledBySuggestion).
func (s *Server) withoutSuggested(ctx context.Context, src deckSource, rv deckReviewer, cards []contextDeckCard) ([]contextDeckCard, error) {
	if len(cards) == 0 || rv.terms == nil {
		return cards, nil
	}
	if rv.terms.settled == nil {
		held, err := s.TermProposals.In(ctx, src.wsID)
		if err != nil {
			return nil, err
		}
		pairs := held.Pairs()
		logs, err := s.suggestedTerms(ctx, src.project, func(_ string, sg suggestedTerm) bool { return sg.touches(pairs) })
		if err != nil {
			return nil, err
		}
		if rv.terms.settled, err = s.settledBySuggestion(ctx, rv, src.wsID, src.wsSlug, logs, pairs); err != nil {
			return nil, err
		}
	}
	return slices.DeleteFunc(cards, func(card contextDeckCard) bool { return rv.terms.settled[card.proposal()] != "" }), nil
}

// proposal is the concept and the language a card of a proposed target term is
// about.
func (card contextDeckCard) proposal() termproposal.Pair {
	return termproposal.Pair{Concept: card.concept.ID, Locale: model.LocaleID(card.Language)}
}

// mayReviewLanguage reports whether a reviewer's language scope covers
// locale. An empty scope covers every language.
func (rv deckReviewer) mayReviewLanguage(locale string) bool {
	return len(rv.languages) == 0 || slices.Contains(rv.languages, locale)
}

// followConcepts moves each term-translation card to just after the card of
// its concept, when the deck holds that card, so the reviewer who decides a
// source term decides its translations next. A translation whose concept is
// reviewed already keeps its place among the candidates, by reach.
func followConcepts(cards []contextDeckCard) []contextDeckCard {
	after := map[string][]contextDeckCard{}
	present := map[string]bool{}
	for _, c := range cards {
		if c.Item.Kind == contextop.ItemConcept {
			present[c.Item.ID] = true
		}
	}
	out := make([]contextDeckCard, 0, len(cards))
	for _, c := range cards {
		if cid, _, ok := parseTermProposalItem(c.Item); ok && present[cid] {
			after[cid] = append(after[cid], c)
			continue
		}
		out = append(out, c)
	}
	if len(after) == 0 {
		return cards
	}
	merged := make([]contextDeckCard, 0, len(cards))
	for _, c := range out {
		merged = append(merged, c)
		if c.Item.Kind == contextop.ItemConcept {
			merged = append(merged, after[c.Item.ID]...)
		}
	}
	return merged
}

// errProposalGone is a proposal changed or cleared between the deal and the
// decision.
var errProposalGone = errors.New("the proposed term changed or is gone")

// termWording is what keeping a proposed target term writes: the term, its
// other forms, and whether any of it is the reviewer's own.
type termWording struct {
	text  string
	forms []string
	own   bool
}

// wording is what a keep of the proposal p writes. Text replaces the proposed
// term, and Forms, when the request names them, the proposed forms. A term in
// the reviewer's own wording takes none of the proposal's forms, which are
// forms of another word. Leaving a proposed form out keeps the server's
// wording; a form the proposal does not hold is the reviewer's own. So is a
// term of their own, unless another member suggested just that.
func (req contextDeckDecideRequest) wording(p *contextDeckTranslation) termWording {
	w := termWording{text: strings.TrimSpace(req.Text), forms: p.Forms}
	if w.text == "" {
		w.text = p.Proposed
	}
	w.own = w.text != p.Proposed
	if w.own {
		w.forms = nil
	}
	if req.Forms != nil {
		w.forms = terms.NormalizeForms(w.text, *req.Forms)
	}
	beyond := func(held []string) bool {
		return slices.ContainsFunc(w.forms, func(f string) bool { return !slices.Contains(held, f) })
	}
	w.own = w.own || beyond(p.Forms)
	for _, sg := range p.Suggested {
		if !sg.Mine && sg.Text == w.text && !beyond(sg.Forms) {
			w.own = false
		}
	}
	return w
}

// decideTermTranslation keeps or rejects a proposed target term. Keep makes
// the proposal, or the reviewer's own wording, the preferred term of the
// concept in that language, with its other forms (wording). Like a candidate
// keep, the decision is the review: it writes the terms store directly, with
// no change set. When the concept was reviewed before the keep, the keep
// attests the concept as it then reads, in the reviewer's name, so it does not
// come back for review as changed. Reject records the term as turned down, so
// it is not proposed again, and leaves the concept as it is.
//
// Both hold wherever the concept applies. A keep by somebody who may not write
// it there (termSuggests) is their suggestion: it waits with the proposal, and
// goes with it when somebody who may decide the proposal does.
func (s *Server) decideTermTranslation(c *echo.Context, src deckSource, rv deckReviewer, pending []contextDeckCard, card contextDeckCard, req contextDeckDecideRequest) error {
	cid, loc, ok := parseTermProposalItem(card.Item)
	if s.wsStores == nil || s.TermProposals == nil || card.Translation == nil || !ok {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	if !rv.mayReviewLanguage(string(loc)) {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: "no access to language: " + string(loc), Code: deckCodeNotOffered})
	}
	ctx := c.Request().Context()
	pair, proposed := termproposal.Pair{Concept: cid, Locale: loc}, card.Translation.Proposed
	if req.Action == deckActionReject {
		waited, err := s.TermProposals.TurnDown(ctx, src.wsID, pair, proposed)
		if err != nil {
			return serverErr(c, err)
		}
		if !waited {
			return c.JSON(http.StatusConflict, ErrorResponse{Error: errProposalGone.Error(), Code: deckCodeNotPending})
		}
		s.touchPlanSnapshot(src.project.ID)
		s.emitTermAnswer(c, src, pair, card.Translation, platev.ContextOpDrop, proposed)
		return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: deckOutcomeDropped})
	}
	// A keep in the reviewer's own wording is theirs to suggest under the
	// workspace's separation-of-duties policy, as it is for a term rule: under
	// block it is refused, since a target-term proposal records no author a
	// second person could be told apart from.
	words := req.wording(card.Translation)
	if card.Suggests {
		return s.suggestTerm(c, src, rv, pair, card.Translation, words)
	}
	var sod platauth.SoDMode
	if words.own {
		mode, err := s.sodMode(c, src.wsID)
		if err != nil {
			return serverErr(c, err)
		}
		if mode == platauth.SoDBlock && !card.alone() {
			return c.JSON(http.StatusConflict, ErrorResponse{
				Error: "keeping a term in your own wording needs a second person's approval under this workspace's policy",
				Code:  deckCodeEditHeld,
			})
		}
		sod = mode
	}
	_, conceptPending := findCard(pending, contextop.ItemRef{Kind: contextop.ItemConcept, ID: cid})
	if _, err := s.requireTermsWrite(c, src.project.ID); err != nil {
		return err
	}
	concept, err := s.keepProposal(c.Request().Context(), src, pair, proposed, card.BaseRevision, words)
	if errors.Is(err, storage.ErrStale) {
		return s.refuseStaleCard(c, src, rv, card)
	}
	if errors.Is(err, errProposalGone) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: errProposalGone.Error(), Code: deckCodeNotPending})
	}
	if errors.Is(err, errOnlySuggested) {
		return s.suggestTerm(c, src, rv, pair, card.Translation, words)
	}
	if err != nil {
		return refuseConceptWrite(c, err)
	}
	s.publishKnowledgeEvents(c, []knowledge.MergeEvent{
		conceptEdited(knowledge.EventConceptUpdated, src.wsID, rv.userID, platev.ContextOpKeep, concept, words.text),
	})
	if sod == platauth.SoDWarn && card.Basis != contextop.BasisSelfWarned {
		// The keep of the reviewer's own item is recorded below.
		s.recordSoDViolation(c, rv.userID, "context:"+card.Item.ID, sod, 1)
	}
	if !conceptPending {
		if err := s.attestConceptAfterWrite(c, src, rv, cid, req.Note); err != nil {
			return serverErr(c, err)
		}
	}
	s.recordSelfReview(c, src, rv, card)
	return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: deckOutcomeKept})
}

// suggestTerm records words as what the reader suggests for a proposed target
// term, in place of what they suggested before.
func (s *Server) suggestTerm(c *echo.Context, src deckSource, rv deckReviewer, pair termproposal.Pair, tr *contextDeckTranslation, words termWording) error {
	waited, err := s.TermProposals.Suggest(c.Request().Context(), src.wsID, pair, tr.Proposed, termproposal.Suggestion{
		User: rv.userID, Text: words.text, Forms: words.forms, At: time.Now().UTC(),
	})
	if err != nil {
		return serverErr(c, err)
	}
	if !waited {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: errProposalGone.Error(), Code: deckCodeNotPending})
	}
	s.emitTermAnswer(c, src, pair, tr, platev.ContextOpPropose, words.text)
	return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: deckOutcomeSuggested})
}

// emitTermAnswer publishes an answer to a proposed target term that changes no
// concept, as the context change it is: the reader turned text down, or
// suggested it.
func (s *Server) emitTermAnswer(c *echo.Context, src deckSource, pair termproposal.Pair, tr *contextDeckTranslation, op platev.ContextOperation, text string) {
	counts := platev.ContextCounts{}
	counts.Add(platev.ContextItemTerm, op, 1)
	s.emitContextChange(c, platev.EventContextRecorded, src.project.ID, pair.Concept, platev.ContextChange{
		ActorKind: platev.ContextActorPerson,
		Source:    contextchange.SourceDecide,
		ItemID:    pair.Concept,
		Counts:    counts,
		Samples:   []platev.ContextSample{{Kind: platev.ContextItemTerm, Operation: op, Term: text}},
		Extra:     map[string]string{"concept_id": pair.Concept, "term": tr.Term, "locale": string(pair.Locale)},
	})
}

// errOnlySuggested is a keep that admission would let stand as a suggestion
// only, because the concept applies where the person may not write it.
var errOnlySuggested = errors.New("the keep stands as a suggestion")

// keepProposal writes words as the preferred term of the pair's concept and
// removes the proposal, in one transaction. The decision is about what the
// person saw: it is refused with errProposalGone when that proposal no longer
// waits, and with storage.ErrStale when the concept is no longer as the card
// showed it (termcandidate.TranslationRevision). A write that admission lets stand as a suggestion only is
// errOnlySuggested, and nothing of it is recorded.
func (s *Server) keepProposal(ctx context.Context, src deckSource, pair termproposal.Pair, proposed, base string, words termWording) (termtypes.Concept, error) {
	opened, err := s.wsStores.getTerms(ctx, src.wsSlug)
	if err != nil {
		return termtypes.Concept{}, err
	}
	tb, ok := opened.(*sqlterms.PostgresStore)
	if !ok {
		return termtypes.Concept{}, errNoPgDB
	}
	ctx, out := termslog.WithOutcome(ctx)
	var kept termtypes.Concept
	err = tb.Locked(ctx, func(bound *sqlterms.PostgresStore) error {
		concept, rev, found, err := bound.GetConceptAt(ctx, pair.Concept)
		switch {
		case err != nil:
			return err
		case !found || !termcandidate.LacksOwnTerm(concept, src.project.DefaultSourceLanguage, pair.Locale):
			return errProposalGone
		}
		now, err := termcandidate.TranslationRevision(concept, src.project.DefaultSourceLanguage, pair.Locale)
		if err != nil {
			return err
		}
		if now != base {
			return storage.ErrStale
		}
		termcandidate.KeepTranslation(&concept, pair.Locale, words.text, words.forms)
		concept.UpdatedAt = time.Now().UTC()
		if _, err := bound.UpdateConcept(ctx, concept, "", rev); err != nil {
			return err
		}
		kept = concept
		if out.Suggested() {
			return errOnlySuggested
		}
		waited, err := termproposal.Take(ctx, bound.Runner(), src.wsID, pair, proposed)
		if err == nil && !waited {
			err = errProposalGone
		}
		return err
	})
	return kept, err
}

// attestConceptAfterWrite records the reviewer's attestation of a concept
// at the revision it reads at now, when the deck would otherwise deal it
// again and the reviewer may keep it.
func (s *Server) attestConceptAfterWrite(c *echo.Context, src deckSource, rv deckReviewer, conceptID, note string) error {
	ctx := c.Request().Context()
	cards, err := s.contextItems(ctx, src, rv)
	if err != nil {
		return err
	}
	fresh, ok := findCard(cards, contextop.ItemRef{Kind: contextop.ItemConcept, ID: conceptID})
	if !ok || fresh.Reviewed || fresh.Basis == "" || !slices.Contains(fresh.Actions, deckActionKeep) {
		return nil
	}
	st := &decideState{
		project: src.project,
		key:     src.key,
		member:  s.ledgerMemberOf(c),
		reader:  optypes.Actor{Kind: optypes.ActorPerson, Name: rv.name},
		byID:    map[string]contextop.Record{},
	}
	attest := contextop.Record{
		Project: src.key,
		Actor:   st.reader,
		Kind:    contextop.KindAttest,
		Note:    note,
		Attest: &contextop.Attestation{
			Item: fresh.Item, Revision: fresh.Revision, Verdict: contextop.VerdictKeep, Basis: fresh.Basis,
		},
	}
	recorded, err := s.recordPlan(ctx, st, []contextop.Record{attest})
	if err != nil {
		return err
	}
	s.emitDecidedContext(c, st, conceptID, recorded)
	return nil
}

// enqueueTermProposals starts a job that proposes target terms for the
// project's concepts, the ones ask names. It reports false with no error when
// the platform has no job queue or no store to keep the proposals in, or the
// workspace has neither an AI key of its own nor credits, which leaves the
// concepts waiting for a later run.
func (s *Server) enqueueTermProposals(ctx context.Context, wsID, wsSlug string, project *platstore.Project, ask jobs.TermProposalRequest) (string, bool, error) {
	if s.ContextScanStore == nil || s.ContextScanQueue == nil || s.TermProposals == nil || len(project.TargetLanguages) == 0 {
		return "", false, nil
	}
	if s.termWorkNeedsCredits(ctx, wsID) {
		return "", false, nil
	}
	raw, err := json.Marshal(jobs.ContextScanRequest{
		Project: project.ID, TermProposals: &ask,
	})
	if err != nil {
		return "", false, err
	}
	job := &jobs.ContextScanJob{
		ID: id.New(), WorkspaceID: wsID, WorkspaceSlug: wsSlug,
		Status: jobs.ContextScanStatusQueued, Request: raw,
	}
	if err := s.ContextScanStore.CreateContextScanJob(ctx, job); err != nil {
		return "", false, err
	}
	if err := s.ContextScanQueue.Enqueue(ctx, job.ID); err != nil {
		_ = s.ContextScanStore.DeleteContextScanJob(ctx, job.ID)
		return "", false, fmt.Errorf("enqueue failed: %w", err)
	}
	return job.ID, true, nil
}

// proposeAfterKeep starts proposing target terms for a concept a reviewer
// just kept. A failure is logged and costs only the proposal: the keep
// stands, and the project-wide run picks the concept up later.
func (s *Server) proposeAfterKeep(c *echo.Context, src deckSource, conceptID string) {
	ctx := c.Request().Context()
	if _, _, err := s.enqueueTermProposals(ctx, src.wsID, src.wsSlug, src.project, jobs.TermProposalRequest{Concepts: []string{conceptID}}); err != nil {
		slog.WarnContext(ctx, "term proposal after keep was not started", "project", src.project.ID, "concept", conceptID, "error", err)
	}
}

// termProposalsResponse answers a request to propose target terms.
type termProposalsResponse struct {
	// Waiting counts the concept and language pairs with no usable term and
	// no proposal.
	Waiting int `json:"waiting"`
	// JobID is the job proposing them, empty when none was started.
	JobID  string `json:"job_id,omitempty"`
	Status string `json:"status,omitempty"`
}

// HandleProposeTermTranslations answers POST /:ws/:id/context/term-proposals:
// it starts a job that proposes, with AI, the term each concept of the
// project takes in each target language that has none, with its other forms,
// for the context deck to deal. A pair the AI gave no usable answer to before
// is asked about again. It answers 202 with the job, or 200 with no job when
// nothing waits. The job's progress reads at GET /:ws/context-scans/:job_id.
func (s *Server) HandleProposeTermTranslations(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.ContentStore == nil || s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "content or terms store not configured"})
	}
	if s.ContextScanStore == nil || s.ContextScanQueue == nil || s.TermProposals == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "context scan system not configured"})
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	project, err := s.ContentStore.GetProject(ctx, projectParam(c))
	if err != nil {
		return notFoundOr(c, err, "project")
	}
	if wsID != "" && project.WorkspaceID != wsID {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: errNoProject.Error()})
	}
	tb, err := s.wsStores.getTerms(ctx, c.Param("ws"))
	if err != nil || tb == nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	concepts, err := tb.Concepts(ctx)
	if err != nil {
		return serverErr(c, err)
	}
	held, err := s.TermProposals.In(ctx, project.WorkspaceID)
	if err != nil {
		return serverErr(c, err)
	}
	out := termProposalsResponse{}
	out.Waiting, _ = termProposalsWaiting(concepts, held, project)
	if out.Waiting == 0 {
		return c.JSON(http.StatusOK, out)
	}
	if s.termWorkNeedsCredits(ctx, wsID) {
		return c.JSON(http.StatusPaymentRequired, errInsufficientCredits)
	}
	jobID, started, err := s.enqueueTermProposals(ctx, wsID, c.Param("ws"), project, jobs.TermProposalRequest{Again: true})
	if err != nil {
		return serverErr(c, err)
	}
	if !started {
		return c.JSON(http.StatusOK, out)
	}
	out.JobID, out.Status = jobID, string(jobs.ContextScanStatusQueued)
	return c.JSON(http.StatusAccepted, out)
}
