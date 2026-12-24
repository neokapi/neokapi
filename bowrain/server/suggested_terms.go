package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A member who may not manage terms, a tool or an agent writes a term as a
// suggestion: the write stands in the project's log and in no row of the terms
// store. The review queue lists each one, and the context deck's card and
// decide routes read it and answer it under its operation. The deck itself
// does not deal them.

// suggestedTermsShown is how many concepts of one write a card lists.
const suggestedTermsShown = 100

// suggestedTerm is one write of terms that waits for a member to keep or drop
// it.
type suggestedTerm struct {
	op     workspace.Op
	by     platstore.Pusher
	change projector.TermsChange
	reader projector.LogReader
}

// self is the item a self-review of the write attests: the first concept it
// puts, at the write's own operation.
func (sg suggestedTerm) self() contextop.ItemRef {
	return contextop.ItemRef{Kind: contextop.ItemConcept, ID: sg.change.PutConcepts[0].ID}
}

// suggestedTerms reads the writes of terms that stand as suggestions in the
// project's log, oldest first. One that a change waits to settle is decided
// with that change, and one that puts no concept (a removal, a relation) is
// left out. A write nobody can read is left out too, and logged.
func (s *Server) suggestedTerms(ctx context.Context, src deckSource) ([]suggestedTerm, error) {
	entries, log, err := s.deckLog(ctx, src)
	if err != nil || log == nil {
		return nil, err
	}
	judged, err := admission.ReadJudged(ctx, log.objects, log.project)
	if err != nil {
		return nil, fmt.Errorf("read what the project admitted: %w", err)
	}
	var gate admission.Gate
	_, suggestions := gate.Admit(entries, judged)
	suggestions = slices.DeleteFunc(suggestions, func(op workspace.Op) bool {
		waiting, _ := src.waitingFor(op.ID)
		return op.Kind != projector.KindTerms || len(waiting) > 0
	})
	if len(suggestions) == 0 {
		return nil, nil
	}
	by := make(map[string]platstore.Pusher, len(entries))
	for _, e := range entries {
		by[e.Op.ID] = e.PushedBy
	}
	reads := &storeReads{LogReader: log}
	var out []suggestedTerm
	for _, op := range suggestions {
		change, err := projector.TermsChangeOf(ctx, reads, op)
		if reads.failed != nil {
			return nil, fmt.Errorf("read a suggested term: %w", reads.failed)
		}
		if err != nil {
			slog.WarnContext(ctx, "read a suggested term", "project", log.project, "op", op.ID, "error", err)
			continue
		}
		if len(change.PutConcepts) > 0 {
			out = append(out, suggestedTerm{op: op, by: by[op.ID], change: change, reader: log})
		}
	}
	return out, nil
}

// heldConcepts reads the concepts of ids the terms store holds, by id.
func (s *Server) heldConcepts(ctx context.Context, wsSlug string, ids []string) (map[string]termtypes.Concept, error) {
	held := map[string]termtypes.Concept{}
	if len(ids) == 0 || s.wsStores == nil {
		return held, nil
	}
	tb, err := s.wsStores.getTerms(ctx, wsSlug)
	if err != nil {
		return nil, fmt.Errorf("open the terms store: %w", err)
	}
	if q, ok := tb.(interface {
		ConceptsByID(ctx context.Context, ids []string) ([]termtypes.Concept, error)
	}); ok {
		concepts, err := q.ConceptsByID(ctx, ids)
		for _, cp := range concepts {
			held[cp.ID] = cp
		}
		return held, err
	}
	for _, id := range ids {
		cp, ok, err := tb.GetConcept(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("read a concept: %w", err)
		}
		if ok {
			held[id] = cp
		}
	}
	return held, nil
}

// suggestedTermRows is the entries of the terms somebody suggested in the
// project, for a caller who may decide them, narrowed to locales. The records
// are the project's context log. A tool's term the caller has self-reviewed
// waits for another member, and is left out.
func (s *Server) suggestedTermRows(ctx context.Context, wsSlug string, p *queueProject, reviewer func() deckReviewer, locales []string, records []contextop.Record) ([]queueRow, error) {
	if !p.decidesTerms() {
		return nil, nil
	}
	src := deckSource{wsID: p.WorkspaceID, wsSlug: wsSlug, project: p.Project, records: records}
	if err := s.readWaiting(ctx, p.ID, &src); err != nil {
		return nil, err
	}
	writes, err := s.suggestedTerms(ctx, src)
	if err != nil || len(writes) == 0 {
		return nil, err
	}
	slices.SortFunc(records, func(a, b contextop.Record) int { return strings.Compare(a.ID, b.ID) })
	src.pushers = make(map[string]platstore.Pusher, len(src.log))
	for _, e := range src.log {
		src.pushers[e.Op.ID] = e.PushedBy
	}
	ids := make([]string, len(writes))
	for i, sg := range writes {
		ids[i] = sg.change.PutConcepts[0].ID
	}
	held, err := s.heldConcepts(ctx, src.wsSlug, ids)
	if err != nil {
		return nil, err
	}
	rv := reviewer()
	selfReviews := contextop.SelfReviews(records)
	names := map[string]string{}
	var out []queueRow
	for _, sg := range writes {
		card := contextDeckCard{Kind: deckKindConcept, Author: s.pusherAuthor(ctx, sg.by, names)}
		card.judge(rv, platauth.PermManageTerms, true, true, false)
		if card.Basis == contextop.BasisSelfReview && sg.selfReviewed(src, rv, selfReviews) {
			continue
		}
		e := sg.queued(held, p.DefaultSourceLanguage)
		if e.Locale != "" && (!p.may.ReachesLanguage(e.Locale) || len(locales) > 0 && !slices.Contains(locales, e.Locale)) {
			continue
		}
		e.Project, e.ProjectName, e.Stream, e.Mine = p.ID, p.Name, p.stream, card.OwnWork
		out = append(out, queueRow{key: []string{"1", sg.op.ID}, entry: e})
	}
	return out, nil
}

// addedTranslation is the one term that now has and was has not, where it is
// in another language than the source and the two agree in all else a reader
// sees.
func addedTranslation(was, now termtypes.Concept, source model.LocaleID) (termtypes.Term, bool) {
	var added termtypes.Term
	if len(now.Terms) != len(was.Terms)+1 || was.Definition != now.Definition || was.DoNotTranslate != now.DoNotTranslate {
		return added, false
	}
	for _, t := range now.Terms {
		if !slices.ContainsFunc(was.Terms, func(w termtypes.Term) bool {
			return w.Text == t.Text && w.Locale == t.Locale && w.Status == t.Status
		}) {
			if added.Text != "" {
				return added, false
			}
			added = t
		}
	}
	return added, added.Text != "" && !sameLanguage(added.Locale, source)
}

// queued is the write as an entry of the review queue: the translation it adds
// to a term the project holds, a change to one, or a new term.
func (sg suggestedTerm) queued(held map[string]termtypes.Concept, source model.LocaleID) queueEntry {
	cp := sg.change.PutConcepts[0]
	term := queueTerm{
		Item:       contextop.ItemRef{Kind: contextop.ItemOp, ID: sg.op.ID},
		Text:       termcandidate.SourceText(cp, source),
		Definition: queueLine(cp.Definition),
		More:       len(sg.change.PutConcepts) - 1,
	}
	if term.Text == "" && len(cp.Terms) > 0 {
		term.Text = cp.Terms[0].Text
	}
	e := queueEntry{ID: sg.op.ID, Kind: queueSuggestion}
	was, edits := held[cp.ID]
	switch added, ok := addedTranslation(was, cp, source); {
	case edits && ok && term.More == 0:
		term.Translation, e.Locale = added.Text, string(added.Locale)
		e.Line = fmt.Sprintf("Translate “%s” as “%s”", term.Text, added.Text)
	case edits:
		term.Edit = true
		e.Line = fmt.Sprintf("Change the term “%s”", term.Text)
	default:
		e.Line = fmt.Sprintf("Add “%s” to the terms", term.Text)
	}
	if term.More > 0 {
		e.Line = fmt.Sprintf("%s, and %d more", e.Line, term.More)
	}
	at := sg.op.At.UTC()
	e.Line, e.Term, e.At = queueLine(e.Line), &term, &at
	return e
}

// contextDeckWrite is one concept as a suggested write would leave it, its
// terms in the source language first.
type contextDeckWrite struct {
	Definition     string                   `json:"definition,omitempty"`
	DoNotTranslate bool                     `json:"do_not_translate,omitempty"`
	Terms          []contextDeckConceptTerm `json:"terms"`
	// Was is the concept as it is now. One that the write adds has none.
	Was *contextDeckWrite `json:"was,omitempty"`
}

func deckWrite(cp termtypes.Concept, source model.LocaleID) contextDeckWrite {
	return contextDeckWrite{Definition: cp.Definition, DoNotTranslate: cp.DoNotTranslate, Terms: conceptTerms(cp, source)}
}

// selfReviewed reports whether the reviewer recorded a self-review of the
// write.
func (sg suggestedTerm) selfReviewed(src deckSource, rv deckReviewer, reviews map[contextop.ItemRef]*contextop.Review) bool {
	r := reviews[sg.self()]
	return r.Current(sg.op.ID) && src.recorded(rv, r)
}

// suggestedTermCard is the write op as a card for the reviewer: what it would
// leave of each concept, who wrote it and what the reviewer may do. It reports
// false for a write that waits for no answer of theirs.
func (s *Server) suggestedTermCard(ctx context.Context, src deckSource, rv deckReviewer, op string) (contextDeckCard, suggestedTerm, bool, error) {
	var none contextDeckCard
	writes, err := s.suggestedTerms(ctx, src)
	if err != nil {
		return none, suggestedTerm{}, false, err
	}
	i := slices.IndexFunc(writes, func(sg suggestedTerm) bool { return sg.op.ID == op })
	if i < 0 {
		return none, suggestedTerm{}, false, nil
	}
	sg := writes[i]
	puts := sg.change.PutConcepts[:min(len(sg.change.PutConcepts), suggestedTermsShown)]
	ids := make([]string, len(puts))
	for i, cp := range puts {
		ids[i] = cp.ID
	}
	held, err := s.heldConcepts(ctx, src.wsSlug, ids)
	if err != nil {
		return none, sg, false, err
	}
	source := src.project.DefaultSourceLanguage
	card := contextDeckCard{
		Item: contextop.ItemRef{Kind: contextop.ItemOp, ID: op}, Kind: deckKindConcept, Revision: op,
		Status: string(optypes.StatusSuggested), Language: string(source),
		Where: contextDeckWhere{Level: string(contextop.LevelProject)}, At: sg.op.At,
		Author:     s.pusherAuthor(ctx, sg.by, map[string]string{}),
		WriteCount: len(sg.change.PutConcepts),
	}
	for _, cp := range puts {
		w := deckWrite(cp, source)
		if now, ok := held[cp.ID]; ok {
			was := deckWrite(now, source)
			w.Was = &was
		}
		card.Writes = append(card.Writes, w)
	}
	card.Terms, card.Text = card.Writes[0].Terms, card.Writes[0].Definition
	if card.governs, err = s.suggestionGoverns(ctx, src.project.ID, src.key, op); err != nil {
		return none, sg, false, err
	}
	card.judge(rv, platauth.PermManageTerms, rv.reach.Unconstrained(), src.key != "", false)
	reviews := contextop.SelfReviews(src.records)
	if card.Basis == contextop.BasisSelfReview && sg.selfReviewed(src, rv, reviews) {
		return none, sg, false, nil
	}
	if sr := reviews[sg.self()]; sr.Current(op) {
		card.SelfReview = &contextDeckSelfReview{By: sr.By.Name, At: sr.At}
	}
	return card, sg, true, nil
}

// decideSuggestedTerm answers a decision about a suggested write of terms.
// Keep records its change again under the member, reject records that it is
// dropped, and the terms follow the log. The keep of a tool's work by the
// member who directed it is a self-review where the workspace asks a second
// person.
func (s *Server) decideSuggestedTerm(c *echo.Context, src deckSource, rv deckReviewer, req contextDeckDecideRequest) error {
	ctx := c.Request().Context()
	card, sg, ok, err := s.suggestedTermCard(ctx, src, rv, req.Item.ID)
	switch {
	case err != nil:
		return serverErr(c, err)
	case !ok:
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "the item is not waiting for review", Code: deckCodeNotPending})
	case !slices.Contains(card.Actions, req.Action) || req.Text != "":
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: req.Action + " is not offered on this card", Code: deckCodeNotOffered})
	}
	by, outcome := projector.OriginDrop, deckOutcomeDropped
	if req.Action == deckActionKeep {
		by, outcome = projector.OriginKeep, deckOutcomeKept
		if card.Basis == contextop.BasisSelfReview && rv.person {
			card.Item = sg.self()
			return s.selfReviewCard(c, src, rv, card, req)
		}
	}
	judged, _, err := s.recordSuggestionAnswer(c, src.project.ID, sg.op, sg.reader, by)
	if err != nil {
		if resp, ok := admissionRefusal(c, err); ok {
			return resp
		}
		return serverErr(c, err)
	}
	if len(judged.IDs(contextop.Suggested)) > 0 {
		return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: deckOutcomeWaiting})
	}
	if err := s.materializeProjectTerms(ctx, src.project.ID); err != nil {
		return serverErr(c, err)
	}
	if req.Action == deckActionKeep {
		s.recordSelfReview(c, src, rv, card)
	}
	return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: outcome})
}

// recordSuggestionAnswer records a keep or a drop (by) of the suggestion op in
// the project's log under the request's member. It answers how admission
// judged it, and the id of the operation it recorded.
func (s *Server) recordSuggestionAnswer(c *echo.Context, projectID string, op workspace.Op, reader projector.LogReader, by string) (contextop.Judged, string, error) {
	ctx := c.Request().Context()
	var judged contextop.Judged
	var answer workspace.Op
	var err error
	if by == projector.OriginKeep {
		answer, err = projector.KeepSuggestion(ctx, reader, op, time.Now())
	} else {
		answer, err = projector.DropSuggestion(op, time.Now())
	}
	if err != nil {
		return judged, "", err
	}
	objects, ok := s.contextObjects()
	if !ok {
		return judged, "", errors.New("context objects not configured")
	}
	log := &contextLog{
		objects: objects, cache: s.contextLogs.project(projectID), project: projectID,
		member: s.ledgerMemberOf(c), nameOf: s.ledgerName,
	}
	log.onJudged = func(j contextop.Judged) { judged = j }
	recorded, err := log.Record(ctx, answer)
	if err != nil || len(recorded) == 0 {
		return judged, "", err
	}
	return judged, recorded[0].ID, nil
}
