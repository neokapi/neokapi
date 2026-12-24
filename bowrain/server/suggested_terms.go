package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A member who may not manage terms, a tool or an agent writes a term as a
// suggestion: the write stands in the project's log and in no row of the terms
// store. The review queue lists each one, and the context deck's card and
// decide routes read it and answer it under its operation. The deck itself
// does not deal them.

// suggestedTermsShown is how many concepts a card lists of those a write adds
// or changes, and of those it removes.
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
// names, at the write's own operation.
func (sg suggestedTerm) self() contextop.ItemRef {
	item := contextop.ItemRef{Kind: contextop.ItemConcept}
	switch ch := sg.change; {
	case len(ch.PutConcepts) > 0:
		item.ID = ch.PutConcepts[0].ID
	case len(ch.DeleteConcepts) > 0:
		item.ID = ch.DeleteConcepts[0]
	case len(ch.PutRelations) > 0:
		item.ID = ch.PutRelations[0].SourceID
	case len(ch.DeleteRelations) > 0:
		item.ID = ch.DeleteRelations[0]
	}
	return item
}

// suggestedTerms reads the writes of terms that stand as suggestions in the
// project's log, oldest first. One that a change waits to settle is decided
// with that change, and an answer to a suggestion that stands as a suggestion
// itself is decided with the one it answers. A write nobody can read is left
// out, and logged.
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
	open := make(map[string]bool, len(suggestions))
	for _, op := range suggestions {
		open[op.ID] = true
	}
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
		answers := false
		if origin, err := projector.OriginOf(op); err == nil {
			answers = (origin.By == projector.OriginKeep || origin.By == projector.OriginDrop) && open[origin.Cause]
		}
		if !answers && !change.Empty() {
			out = append(out, suggestedTerm{op: op, by: by[op.ID], change: change, reader: log})
		}
	}
	return out, nil
}

// heldConcepts reads the concepts of ids the workspace's terms store holds, by
// id, whichever projects they apply in. A caller shows only what applies in its
// own (termscope.AppliesIn).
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
	if !p.managesTerms() || !p.may.Coordinates.Unconstrained() {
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
	var ids []string
	for _, sg := range writes {
		if puts := sg.change.PutConcepts; len(puts) > 0 {
			ids = append(ids, puts[0].ID)
		}
		ids = append(ids, sg.change.DeleteConcepts...)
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
		e, ok := sg.queued(held, p.ID, p.DefaultSourceLanguage)
		if !ok {
			continue
		}
		if e.Locale != "" && (!p.may.ReachesLanguage(e.Locale) || len(locales) > 0 && !slices.Contains(locales, e.Locale)) {
			continue
		}
		e.Project, e.ProjectName, e.Stream, e.Mine = p.ID, p.Name, p.stream, card.OwnWork
		out = append(out, queueRow{key: []string{"1", sg.op.ID}, entry: e})
	}
	return out, nil
}

// addedTranslation is the one term that now has and was has not, where it is a
// term to use in another language than the source and the two agree in all
// else. A field added to a concept or a term later is compared too
// (terms.SameConcept).
func addedTranslation(was, now termtypes.Concept, source model.LocaleID) (termtypes.Term, bool) {
	i := slices.IndexFunc(now.Terms, func(t termtypes.Term) bool { return findTerm(was, t) < 0 })
	if i < 0 {
		return termtypes.Term{}, false
	}
	added := now.Terms[i]
	now.Terms = slices.Delete(slices.Clone(now.Terms), i, i+1)
	termscope.Limit(&was)
	termscope.Limit(&now)
	return added, added.UsableForTranslation() && !added.CompetitorTerm &&
		!sameLanguage(added.Locale, source) && terms.SameConcept(was, now)
}

// findTerm is the place in cp of the term a card shows as t: the same words in
// the same language.
func findTerm(cp termtypes.Concept, t termtypes.Term) int {
	return slices.IndexFunc(cp.Terms, func(w termtypes.Term) bool { return w.Text == t.Text && w.Locale == t.Locale })
}

// conceptName is the term a list names a concept by: the one in the source
// language, or else its first.
func conceptName(cp termtypes.Concept, source model.LocaleID) termtypes.Term {
	text := termcandidate.SourceText(cp, source)
	if i := slices.IndexFunc(cp.Terms, func(t termtypes.Term) bool { return t.Text == text }); i >= 0 {
		return cp.Terms[i]
	}
	if len(cp.Terms) > 0 {
		return cp.Terms[0]
	}
	return termtypes.Term{}
}

// queued is the write as an entry of the project's review queue: what it adds,
// changes and removes, and how many relations it writes. held are the concepts
// it names that the workspace holds. It reports false for a write that would
// change nothing in the project.
func (sg suggestedTerm) queued(held map[string]termtypes.Concept, projectID string, source model.LocaleID) (queueEntry, bool) {
	ch := sg.change
	term := queueTerm{
		Item:  contextop.ItemRef{Kind: contextop.ItemOp, ID: sg.op.ID},
		Links: len(ch.PutRelations) + len(ch.DeleteRelations),
	}
	var parts []string
	removed := 0
	for _, id := range ch.DeleteConcepts {
		cp, ok := held[id]
		if !ok || !termscope.AppliesIn(cp, projectID) {
			continue
		}
		if removed++; removed == 1 {
			term.Removes = conceptName(cp, source).Text
		}
	}
	alone := removed == 0 && term.Links == 0 && len(ch.PutConcepts) == 1
	e := queueEntry{ID: sg.op.ID, Kind: queueSuggestion}
	if len(ch.PutConcepts) > 0 {
		cp := ch.PutConcepts[0]
		term.Text, term.Definition, term.More = conceptName(cp, source).Text, queueLine(cp.Definition), len(ch.PutConcepts)-1
		was, edits := held[cp.ID]
		added, translates := addedTranslation(was, cp, source)
		line := fmt.Sprintf("Add “%s” to the terms", term.Text)
		switch {
		case edits && !termscope.AppliesIn(was, projectID):
			term.OtherProject = true
			line = "Change a term of another project"
		case edits && alone && sameTerms(was, cp):
			return e, false
		case edits && alone && translates:
			term.Translation, e.Locale = added.Text, string(added.Locale)
			line = fmt.Sprintf("Translate “%s” as “%s”", term.Text, added.Text)
		case edits:
			term.Edit = true
			line = fmt.Sprintf("Change the term “%s”", term.Text)
		}
		if term.More > 0 {
			line = fmt.Sprintf("%s, and %d more", line, term.More)
		}
		parts = append(parts, line)
	}
	if removed > 0 {
		term.RemovesMore = removed - 1
		line := fmt.Sprintf("Remove “%s” from the terms", term.Removes)
		if term.RemovesMore > 0 {
			line = fmt.Sprintf("%s, and %d more", line, term.RemovesMore)
		}
		parts = append(parts, line)
	}
	if term.Links > 0 {
		parts = append(parts, fmt.Sprintf("Change links between terms: %d", term.Links))
	}
	at := sg.op.At.UTC()
	e.Line, e.Term, e.At = queueLine(strings.Join(parts, " · ")), &term, &at
	return e, len(parts) > 0
}

// sameTerms reports whether two versions of a concept say the same, wherever
// each applies: a log limits what it holds to its own project.
func sameTerms(a, b termtypes.Concept) bool {
	termscope.Limit(&a)
	termscope.Limit(&b)
	return terms.SameConcept(a, b)
}

// Where a concept applies (contextDeckWrite.Applies): in this project, in it
// and others, or in every project of the workspace.
const (
	appliesInProject   = "project"
	appliesInProjects  = "projects"
	appliesInWorkspace = "workspace"
)

// contextDeckWrite is one concept as a kept write would leave it, its terms in
// the source language first.
type contextDeckWrite struct {
	Definition     string `json:"definition,omitempty"`
	DoNotTranslate bool   `json:"do_not_translate,omitempty"`
	// Advisory marks a concept whose rules report and fail no check.
	Advisory bool                     `json:"advisory,omitempty"`
	Terms    []contextDeckConceptTerm `json:"terms"`
	// Applies is where the concept applies: project, projects or workspace.
	Applies string `json:"applies,omitempty"`
	// Was is the concept as it is now. One that the write adds has none.
	Was *contextDeckWrite `json:"was,omitempty"`
	// MoreDetails says the write also changes something of the concept that
	// is not listed here.
	MoreDetails bool `json:"more_details,omitempty"`
	// OtherProject marks a concept of another project, which the write would
	// replace. What it says now is not shown.
	OtherProject bool `json:"other_project,omitempty"`
}

// contextDeckRemoval is a concept a kept write would remove from the project.
type contextDeckRemoval struct {
	Text    string `json:"text"`
	Locale  string `json:"locale,omitempty"`
	Applies string `json:"applies,omitempty"`
	// Stays says the concept still applies in other projects.
	Stays bool `json:"stays,omitempty"`
}

// contextDeckLinks is how many relations between concepts a kept write would
// add, change and remove.
type contextDeckLinks struct {
	Added   int `json:"added,omitempty"`
	Changed int `json:"changed,omitempty"`
	Removed int `json:"removed,omitempty"`
}

func deckWrite(cp termtypes.Concept, source model.LocaleID) contextDeckWrite {
	return contextDeckWrite{Definition: cp.Definition, DoNotTranslate: cp.DoNotTranslate, Advisory: cp.Advisory, Terms: conceptTerms(cp, source)}
}

// appliesIn is where a concept applies, as a card says it.
func appliesIn(c *admission.WorkspaceConcept) string {
	switch {
	case c.Widened:
		return appliesInWorkspace
	case len(c.Projects) == 1:
		return appliesInProject
	default:
		return appliesInProjects
	}
}

// unlisted reports whether now differs from was in something a card does not
// list (contextDeckWrite, contextDeckConceptTerm). It clears what the card
// lists and compares the rest whole, so a field added to a concept or a term
// later counts as not listed until somebody lists it and clears it here.
func unlisted(was, now termtypes.Concept) bool {
	rest := func(cp termtypes.Concept, other termtypes.Concept) termtypes.Concept {
		cp.ID, cp.Definition, cp.DoNotTranslate, cp.Advisory = "", "", false, false
		termscope.Limit(&cp)
		var both []termtypes.Term
		for _, t := range cp.Terms {
			if findTerm(other, t) >= 0 {
				both = append(both, unlistedTerm(t))
			}
		}
		cp.Terms = both
		return cp
	}
	if !terms.SameConcept(rest(was, now), rest(now, was)) {
		return true
	}
	return slices.ContainsFunc(now.Terms, func(t termtypes.Term) bool {
		added := termtypes.Concept{Terms: []termtypes.Term{unlistedTerm(t)}}
		return findTerm(was, t) < 0 && !terms.SameConcept(added, termtypes.Concept{Terms: []termtypes.Term{{Text: t.Text, Locale: t.Locale}}})
	})
}

func unlistedTerm(t termtypes.Term) termtypes.Term {
	t.Status, t.CompetitorTerm, t.Forms, t.Validity = "", false, nil, nil
	return t
}

// onMain reports the stream a term is written to unless its writer names one.
func onMain(stream string) bool { return stream == "" || stream == "main" }

// show puts on the card what keeping the write sg would change: what it was
// and would be of each concept that applies in the project, and of one that
// does not only that it exists. The concepts come in the order sg names them.
func (card *contextDeckCard) show(sg suggestedTerm, effect admission.Effect, projectID string, source model.LocaleID) {
	named := make(map[string]int, len(sg.change.PutConcepts))
	for i, cp := range sg.change.PutConcepts {
		named[cp.ID] = i - len(sg.change.PutConcepts)
	}
	concepts := slices.Clone(effect.Concepts)
	slices.SortStableFunc(concepts, func(a, b admission.ConceptEffect) int { return named[a.ID] - named[b.ID] })
	level := contextop.LevelProject
	for _, ce := range concepts {
		if ce.Elsewhere {
			w := deckWrite(ce.After.Concept, source)
			w.OtherProject = true
			card.Writes = append(card.Writes, w)
			continue
		}
		if ce.Before != nil && ce.Before.Widened || ce.After != nil && ce.After.Widened {
			level = contextop.LevelWorkspace
		}
		if !ce.After.In(projectID) {
			name := conceptName(ce.Before.Concept, source)
			card.Removed = append(card.Removed, contextDeckRemoval{
				Text: name.Text, Locale: string(name.Locale), Applies: appliesIn(ce.Before), Stays: ce.After != nil,
			})
			continue
		}
		w := deckWrite(ce.After.Concept, source)
		w.Applies = appliesIn(ce.After)
		var before termtypes.Concept
		from := ""
		if ce.Before != nil {
			before, from = ce.Before.Concept, ce.Before.Stream
			was := deckWrite(before, source)
			was.Applies = appliesIn(ce.Before)
			w.Was = &was
		}
		w.MoreDetails = unlisted(before, ce.After.Concept) || from != ce.After.Stream && !(onMain(from) && onMain(ce.After.Stream))
		card.Writes = append(card.Writes, w)
	}
	card.Where = contextDeckWhere{Level: string(level)}
	card.WriteCount, card.RemovedCount = len(card.Writes), len(card.Removed)
	card.Writes = card.Writes[:min(len(card.Writes), suggestedTermsShown)]
	card.Removed = card.Removed[:min(len(card.Removed), suggestedTermsShown)]
	if len(card.Writes) > 0 {
		card.Terms, card.Text = card.Writes[0].Terms, card.Writes[0].Definition
	}
	if len(effect.Relations) > 0 {
		card.Links = &contextDeckLinks{}
		for _, re := range effect.Relations {
			switch {
			case re.Before == nil:
				card.Links.Added++
			case re.After == nil:
				card.Links.Removed++
			default:
				card.Links.Changed++
			}
		}
	}
}

// refuseKeep takes the keep off a card that offers one, for a reason of what
// the keep would write.
func (card *contextDeckCard) refuseKeep(reason string) {
	if i := slices.Index(card.Actions, deckActionKeep); i >= 0 {
		card.Actions, card.KeepRefused = slices.Delete(card.Actions, i, i+1), reason
	}
}

// selfReviewed reports whether the reviewer recorded a self-review of the
// write.
func (sg suggestedTerm) selfReviewed(src deckSource, rv deckReviewer, reviews map[contextop.ItemRef]*contextop.Review) bool {
	r := reviews[sg.self()]
	return r.Current(sg.op.ID) && src.recorded(rv, r)
}

// suggestedTermCard is the write op as a card for the reviewer: what a keep
// would change, who wrote it and what the reviewer may do. It reports false for
// a write that waits for no answer of theirs.
func (s *Server) suggestedTermCard(ctx context.Context, src deckSource, rv deckReviewer, op string) (contextDeckCard, suggestedTerm, bool, error) {
	writes, err := s.suggestedTerms(ctx, src)
	if err != nil {
		return contextDeckCard{}, suggestedTerm{}, false, err
	}
	i := slices.IndexFunc(writes, func(sg suggestedTerm) bool { return sg.op.ID == op })
	if i < 0 {
		return contextDeckCard{}, suggestedTerm{}, false, nil
	}
	card, ok, err := s.cardOfSuggested(ctx, src, rv, writes[i])
	return card, writes[i], ok, err
}

func (s *Server) cardOfSuggested(ctx context.Context, src deckSource, rv deckReviewer, sg suggestedTerm) (contextDeckCard, bool, error) {
	var none contextDeckCard
	effect, err := s.suggestionEffect(ctx, src.project.ID, src.key, sg.op.ID)
	if admission.IsNotWaiting(err) {
		return none, false, nil
	}
	if err != nil {
		return none, false, err
	}
	base, err := effect.Revision()
	if err != nil {
		return none, false, err
	}
	source := src.project.DefaultSourceLanguage
	card := contextDeckCard{
		Item: contextop.ItemRef{Kind: contextop.ItemOp, ID: sg.op.ID}, Kind: deckKindConcept,
		Revision: sg.op.ID, BaseRevision: base,
		Status: string(optypes.StatusSuggested), Language: string(source), At: sg.op.At,
		Author:  s.pusherAuthor(ctx, sg.by, map[string]string{}),
		governs: len(effect.Rules) > 0,
	}
	card.show(sg, effect, src.project.ID, source)
	card.judge(rv, platauth.PermManageTerms, rv.reach.Unconstrained(), src.key != "", false)
	switch {
	case effect.Elsewhere():
		card.refuseKeep(keepRefusedOtherProject)
	case !effect.Changes():
		card.refuseKeep(keepRefusedNoChange)
	}
	reviews := contextop.SelfReviews(src.records)
	if card.Basis == contextop.BasisSelfReview && sg.selfReviewed(src, rv, reviews) {
		return none, false, nil
	}
	if sr := reviews[sg.self()]; sr.Current(sg.op.ID) {
		card.SelfReview = &contextDeckSelfReview{By: sr.By.Name, At: sr.At}
	}
	return card, true, nil
}

// suggestedLanguage is a language a suggested write adds to a concept.
type suggestedLanguage struct {
	concept string
	locale  model.LocaleID
}

// suggestedLanguages is the languages that the project's suggested writes add
// to the listed concepts, each with the operation that adds it. A language is
// added where the concept has no term to use in it and the write brings one. A
// write whose card offers the reviewer no keep adds none.
func (s *Server) suggestedLanguages(ctx context.Context, src deckSource, rv deckReviewer, concepts []string) (map[suggestedLanguage]string, error) {
	out := map[suggestedLanguage]string{}
	if len(concepts) == 0 {
		return out, nil
	}
	writes, err := s.suggestedTerms(ctx, src)
	if err != nil {
		return nil, err
	}
	writes = slices.DeleteFunc(writes, func(sg suggestedTerm) bool {
		return !slices.ContainsFunc(sg.change.PutConcepts, func(cp termtypes.Concept) bool { return slices.Contains(concepts, cp.ID) })
	})
	if len(writes) == 0 {
		return out, nil
	}
	held, err := s.heldConcepts(ctx, src.wsSlug, concepts)
	if err != nil {
		return nil, err
	}
	for _, sg := range writes {
		added := map[suggestedLanguage]string{}
		for _, cp := range sg.change.PutConcepts {
			was, ok := held[cp.ID]
			if !ok || !slices.Contains(concepts, cp.ID) {
				continue
			}
			for _, t := range cp.Terms {
				if !sameLanguage(t.Locale, src.project.DefaultSourceLanguage) && len(cp.UsableTerms(t.Locale)) > 0 && len(was.UsableTerms(t.Locale)) == 0 {
					added[suggestedLanguage{concept: cp.ID, locale: model.NormalizeLocale(t.Locale)}] = sg.op.ID
				}
			}
		}
		if len(added) == 0 {
			continue
		}
		card, ok, err := s.cardOfSuggested(ctx, src, rv, sg)
		if err != nil {
			return nil, err
		}
		if ok && slices.Contains(card.Actions, deckActionKeep) {
			maps.Copy(out, added)
		}
	}
	return out, nil
}

// decideSuggestedTerm answers a decision about a suggested write of terms.
// Keep records its change again under the member, reject records that it is
// dropped, and the terms follow the log. A keep acts on what the card showed: it
// names the card's base_revision, and is refused as stale, with the card as it
// reads now, when a keep would change something else by then. The keep of a
// tool's work by the member who directed it is a self-review where the workspace
// asks a second person.
func (s *Server) decideSuggestedTerm(c *echo.Context, src deckSource, rv deckReviewer, req contextDeckDecideRequest) error {
	ctx := c.Request().Context()
	card, sg, ok, err := s.suggestedTermCard(ctx, src, rv, req.Item.ID)
	keeps := req.Action == deckActionKeep
	switch {
	case err != nil:
		return serverErr(c, err)
	case !ok:
		return c.JSON(http.StatusConflict, ErrorResponse{Error: errNotOpen, Code: deckCodeNotPending})
	case keeps && req.BaseRevision != "" && req.BaseRevision != card.BaseRevision:
		return staleCard(c, card)
	case !slices.Contains(card.Actions, req.Action) || req.Text != "":
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: req.Action + " is not offered on this card", Code: deckCodeNotOffered})
	case keeps && req.BaseRevision == "":
		return c.JSON(http.StatusPreconditionRequired, ErrorResponse{
			Error: "this app does not say what it showed of the terms it decided on; update the app and refresh", Code: deckCodeUpdateApp,
		})
	}
	by, outcome := projector.OriginDrop, deckOutcomeDropped
	if keeps {
		by, outcome = projector.OriginKeep, deckOutcomeKept
		if card.Basis == contextop.BasisSelfReview && rv.person {
			card.Item = sg.self()
			return s.selfReviewCard(c, src, rv, card, req)
		}
	}
	judged, _, err := s.recordSuggestionAnswer(c, src.project.ID, sg.op, sg.reader, by, &req.BaseRevision)
	if errors.Is(err, errShownStale) {
		return s.refuseStaleSuggested(c, src, rv, req.Item.ID)
	}
	if err != nil {
		if resp, ok := suggestionRefusal(c, err); ok {
			return resp
		}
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
	if keeps {
		s.recordSelfReview(c, src, rv, card)
	}
	return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: outcome})
}

// errNotOpen says a suggestion is decided already, or was never one.
const errNotOpen = "the item is not waiting for review"

// staleCard answers a decision made on an older reading of card with the card
// as it reads now.
func staleCard(c *echo.Context, card contextDeckCard) error {
	return c.JSON(http.StatusConflict, map[string]any{
		"error": "the item changed since the card was dealt", "code": deckCodeStale, "card": card,
	})
}

// refuseStaleSuggested answers a keep that somebody's write overtook: the log
// is read again for the card.
func (s *Server) refuseStaleSuggested(c *echo.Context, src deckSource, rv deckReviewer, op string) error {
	ctx := c.Request().Context()
	src, err := s.contextDeckSource(ctx, src.wsID, src.wsSlug, src.project, rv.userID)
	if err != nil {
		return serverErr(c, err)
	}
	card, _, ok, err := s.suggestedTermCard(ctx, src, rv, op)
	if err != nil {
		return serverErr(c, err)
	}
	if !ok {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: errNotOpen, Code: deckCodeNotPending})
	}
	return staleCard(c, card)
}

// errOtherProject refuses a keep that would write over a term of a project
// other than the suggestion's.
var errOtherProject = errors.New("the suggestion would change a term of another project")

// suggestionRefusal answers an error that the suggestion itself caused: it is
// decided already, or belongs to a term of another project.
func suggestionRefusal(c *echo.Context, err error) (error, bool) {
	switch {
	case admission.IsNotWaiting(err):
		return c.JSON(http.StatusConflict, ErrorResponse{Error: errNotOpen, Code: deckCodeNotPending}), true
	case errors.Is(err, errOtherProject):
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error(), Code: keepRefusedOtherProject}), true
	}
	return nil, false
}

// recordSuggestionAnswer records a keep or a drop (by) of the suggestion op in
// the project's log under the request's member. It answers how admission
// judged it, and the id of the operation it recorded.
//
// A keep never writes over a term of another project (errOtherProject). shown,
// for an answer to a card, is the base_revision the card carried: the
// suggestion must still be open, and a keep must still change exactly that
// (errShownStale). Both are read on the transaction that records the answer,
// under the lock every write of the workspace's terms takes.
func (s *Server) recordSuggestionAnswer(c *echo.Context, projectID string, op workspace.Op, reader projector.LogReader, by string, shown *string) (contextop.Judged, string, error) {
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
	if keeps := by == projector.OriginKeep; keeps || shown != nil {
		log.check = func(ctx context.Context, tx platstore.ContextTx) error {
			effect, err := admission.EffectOf(ctx, tx, admission.Project{ID: projectID, Key: op.Project}, op.ID)
			if err != nil || !keeps {
				return err
			}
			if effect.Elsewhere() {
				return errOtherProject
			}
			if shown == nil {
				return nil
			}
			now, err := effect.Revision()
			if err == nil && now != *shown {
				return errShownStale
			}
			return err
		}
	}
	recorded, err := log.Record(ctx, answer)
	if err != nil || len(recorded) == 0 {
		return judged, "", err
	}
	return judged, recorded[0].ID, nil
}
