package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	coreobserve "github.com/neokapi/neokapi/core/observe"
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
	// heldBy are the projects whose logs hold the suggestion, the one it was
	// read from first (admission.Reading.Copies). An answer goes to each.
	heldBy []admission.Project
	// lands and points are where a keep lands (admission.Reading.Lands).
	lands  []string
	points []map[string]string
	// effect is what a keep would change, for a caller that asked.
	effect *admission.Effect
}

// holders are the ids of the projects whose logs hold the suggestion.
func (sg suggestedTerm) holders() []string {
	ids := make([]string, len(sg.heldBy))
	for i, p := range sg.heldBy {
		ids[i] = p.ID
	}
	return ids
}

// appliesWhereHeld reports whether a concept applies in a project whose log
// holds the suggestion.
func (sg suggestedTerm) appliesWhereHeld(cp termtypes.Concept) bool {
	return slices.ContainsFunc(sg.heldBy, func(p admission.Project) bool { return termscope.AppliesIn(cp, p.ID) })
}

// suggestedInProject is the writes of terms that stand as suggestions in one
// project's log, oldest first.
type suggestedInProject struct {
	key workspace.ProjectKey
	// pushers are who pushed each context operation of the log, by its id. A
	// self-review of a write is one of them.
	pushers map[string]platstore.Pusher
	writes  []suggestedTerm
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
// logs of a workspace's projects, by project, for a page that shows them: the
// logs are read once. project is any of the projects. effects names the writes
// whose effect the page shows.
//
// A write that a change waits to settle is decided with that change, and an
// answer to a suggestion that stands as a suggestion itself is decided with the
// one it answers. A write nobody can read, or whose effect nobody can, is left
// out, and logged.
//
// To find what a write changes, the logs are replayed with it. The result is kept
// for the next request (keptSuggested), which reads the position of the logs
// first and replays them only when it changed. Requests that need the replay of
// the same position at the same time wait for one (replaySuggested).
func (s *Server) suggestedTerms(ctx context.Context, project *platstore.Project, effects func(projectID string, sg suggestedTerm) bool) (_ suggestedByProject, err error) {
	objects, ok := s.contextObjects()
	if !ok || project == nil {
		return nil, nil
	}
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return nil, errNoContextTx
	}
	var out suggestedByProject
	kept, joined, whole := false, false, true
	ctx, span := coreobserve.Start(ctx, "context.log", "context log: read suggested terms")
	defer func() {
		writes, read := out.count()
		span.SetAttr("kept", oneIf(kept))
		span.SetAttr("joined", oneIf(joined))
		span.SetAttr("whole", oneIf(whole))
		span.SetAttr("suggestions", strconv.Itoa(writes))
		span.SetAttr("effects", strconv.Itoa(read))
		span.End(err)
	}()
	key, err := objects.ContextKey(ctx, project.ID)
	if err != nil {
		return nil, err
	}
	var listed *admission.Listed
	err = txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		var err error
		listed, err = admission.ListWorkspace(ctx, tx, admission.Project{ID: project.ID, Key: workspace.ProjectKey(key)})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("list the suggested terms: %w", err)
	}
	at := position(listed.Position())
	if held, same := s.keptSuggested.of(project.WorkspaceID, at); same {
		if out, kept = held.asked(effects); kept {
			return out, nil
		}
	}
	if out, joined, whole, err = s.replaySuggested(ctx, txs, project.WorkspaceID, listed, at, effects); err != nil {
		return nil, fmt.Errorf("read the suggested terms: %w", err)
	}
	return out, nil
}

// suggestedRead is what a replay of a workspace's logs found. whole is that of
// readSuggested.
type suggestedRead struct {
	terms suggestedByProject
	whole bool
}

// suggestedReadKey is the key in Server.suggestedReads of a replay of a
// workspace's logs at a position.
func suggestedReadKey(workspaceID string, at position) string { return workspaceID + string(at[:]) }

// replaySuggested replays the logs of a workspace as listed at the position at, for
// suggestedTerms, and keeps the result. When a replay of that position is under way,
// the caller waits for it. joined reports that the result is that of another
// caller's replay.
func (s *Server) replaySuggested(ctx context.Context, txs platstore.ContextTxStore, workspaceID string, listed *admission.Listed, at position, effects func(projectID string, sg suggestedTerm) bool) (_ suggestedByProject, joined, whole bool, err error) {
	replay := func(ctx context.Context) (read suggestedRead, err error) {
		held, same := s.keptSuggested.of(workspaceID, at)
		if same {
			if _, all := held.asked(effects); all {
				return suggestedRead{terms: held, whole: true}, nil
			}
		}
		err = txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) (err error) {
			// The effects that others asked for stay with what is kept.
			read.terms, read.whole, err = readSuggested(ctx, tx, listed, func(projectID string, sg suggestedTerm) bool {
				return effects(projectID, sg) || held.hasEffect(projectID, sg.op.ID)
			})
			return err
		})
		if err == nil && read.whole {
			s.keptSuggested.keep(workspaceID, at, read.terms)
		}
		return read, err
	}
	for again := false; ; again = true {
		read, joined, err := s.suggestedReads.do(ctx, suggestedReadKey(workspaceID, at), replay)
		if err != nil {
			return nil, joined, false, err
		}
		if joined && !read.whole && !again {
			// What that replay missed can have arrived before this caller asked. The
			// next one begins after that.
			continue
		}
		if out, all := read.terms.asked(effects); all || !joined {
			return out, joined, read.whole, nil
		}
		// The other caller needed the effects of other writes.
	}
}

// readSuggested reads the suggested terms from the listed logs, with the effect of
// each write that effects names (Server.suggestedTerms). whole is false when a
// write was left out or an object was missing, so that a later read of the same
// logs can find more.
func readSuggested(ctx context.Context, tx platstore.ContextTx, listed *admission.Listed, effects func(projectID string, sg suggestedTerm) bool) (out suggestedByProject, whole bool, err error) {
	logs, err := listed.Read(ctx, tx)
	if err != nil {
		return nil, false, err
	}
	out, whole = suggestedByProject{}, true
	for _, p := range logs.Projects() {
		log, open, blobs := logs.Log(p.ID)
		in := suggestedInProject{key: p.Key}
		for _, sg := range openTerms(ctx, p.ID, log, open, blobs) {
			for _, held := range logs.Copies(p.ID, sg.op.ID) {
				sg.heldBy = append(sg.heldBy, held.Project)
			}
			sg.lands, sg.points, err = logs.Lands(ctx, p.ID, sg.change)
			if err == nil && effects(p.ID, sg) {
				var effect admission.Effect
				if effect, err = logs.EffectOf(ctx, p.ID, sg.op.ID); err == nil {
					sg.effect = &effect
				}
			}
			if failed := logs.Failed(); failed != nil {
				return nil, false, failed
			}
			if err != nil {
				slog.ErrorContext(ctx, "read what a suggested term changes", "project", p.ID, "op", sg.op.ID, "error", err)
				whole = false
				continue
			}
			in.writes = append(in.writes, sg)
		}
		if err := logs.Failed(); err != nil {
			return nil, false, err
		}
		if len(in.writes) > 0 {
			in.pushers = contextPushers(log)
			out[p.ID] = in
		}
	}
	return out, whole && logs.Whole(), nil
}

// contextPushers names who pushed each context operation of the log, by its id.
func contextPushers(log []admission.Entry) map[string]platstore.Pusher {
	out := map[string]platstore.Pusher{}
	for _, e := range log {
		if strings.HasPrefix(e.Op.Kind, contextop.OpKindPrefix) {
			out[e.Op.ID] = e.PushedBy
		}
	}
	return out
}

// openTerms is the writes of terms among the open suggestions of a project's
// log, as suggestedTerms lists them.
func openTerms(ctx context.Context, projectID string, log []admission.Entry, suggestions []workspace.Op, blobs projector.LogReader) []suggestedTerm {
	open := make(map[string]bool, len(suggestions))
	for _, op := range suggestions {
		open[op.ID] = true
	}
	waitsOn := admission.WaitingOn(log, admission.WaitingIn(log))
	suggestions = slices.DeleteFunc(slices.Clone(suggestions), func(op workspace.Op) bool {
		if op.Kind != projector.KindTerms {
			return true
		}
		waiting, _ := waitsOn(op.ID)
		return len(waiting) > 0
	})
	if len(suggestions) == 0 {
		return nil
	}
	by := make(map[string]platstore.Pusher, len(suggestions))
	for _, e := range log {
		if open[e.Op.ID] {
			by[e.Op.ID] = e.PushedBy
		}
	}
	var out []suggestedTerm
	for _, op := range suggestions {
		change, err := projector.TermsChangeOf(ctx, blobs, op)
		if err != nil {
			slog.WarnContext(ctx, "read a suggested term", "project", projectID, "op", op.ID, "error", err)
			continue
		}
		answers := false
		if origin, err := projector.OriginOf(op); err == nil {
			answers = (origin.By == projector.OriginKeep || origin.By == projector.OriginDrop) && open[origin.Cause]
		}
		if !answers && !change.Empty() {
			out = append(out, suggestedTerm{op: op, by: by[op.ID], change: change})
		}
	}
	return out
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
// waits for another member, and is left out. A suggestion that the logs of
// several projects hold is an entry of the first of them the queue covers.
func (s *Server) suggestedTermRows(ctx context.Context, p *queueProject, rv deckReviewer, held waitingTerms, locales []string, records []contextop.Record) ([]queueRow, error) {
	in := held.suggested[p.ID]
	if len(in.writes) == 0 {
		return nil, nil
	}
	slices.SortFunc(records, func(a, b contextop.Record) int { return strings.Compare(a.ID, b.ID) })
	src := deckSource{project: p.Project, key: in.key, records: records, pushers: in.pushers}
	selfReviews := contextop.SelfReviews(records)
	var out []queueRow
	for _, sg := range in.writes {
		may, err := rv.terms.answers(p.ID, sg)
		if err != nil {
			return nil, err
		}
		if !may.drops {
			continue
		}
		card := contextDeckCard{Kind: deckKindConcept, Author: s.pusherAuthor(ctx, sg.by, held.names)}
		card.decidedBy = dropsWrite(p.ID, sg)
		card.judge(rv, platauth.PermManageTerms, true, true, false)
		if card.Basis == contextop.BasisSelfReview && sg.selfReviewed(src, rv, selfReviews) {
			continue
		}
		var e queueEntry
		first := slices.IndexFunc(held.projects, func(q *queueProject) (listed bool) {
			if slices.Contains(sg.holders(), q.ID) {
				e, listed = q.suggestedEntry(sg, held.concepts, locales)
			}
			return listed
		})
		if first < 0 || held.projects[first].ID != p.ID {
			continue
		}
		e.Project, e.ProjectName, e.Stream, e.Mine = p.ID, p.Name, p.stream, card.OwnWork
		out = append(out, queueRow{key: []string{"1", sg.op.ID}, entry: e})
	}
	return out, nil
}

// suggestedEntry is a suggested write as an entry of the project, for a caller
// whose languages reach it, narrowed to locales.
func (p *queueProject) suggestedEntry(sg suggestedTerm, held map[string]termtypes.Concept, locales []string) (queueEntry, bool) {
	e, ok := sg.queued(held, p.DefaultSourceLanguage)
	if !ok || e.Locale == "" {
		return e, ok
	}
	return e, p.may.ReachesLanguage(e.Locale) && (len(locales) == 0 || slices.Contains(locales, e.Locale))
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

// queued is the write as an entry of the review queue: what it adds, changes
// and removes in the projects whose logs hold it, and how many relations it
// writes. held are the concepts it names that the workspace holds. It reports
// false for a write that would change nothing there.
func (sg suggestedTerm) queued(held map[string]termtypes.Concept, source model.LocaleID) (queueEntry, bool) {
	ch := sg.change
	term := queueTerm{
		Item:  contextop.ItemRef{Kind: contextop.ItemOp, ID: sg.op.ID},
		Links: len(ch.PutRelations) + len(ch.DeleteRelations),
	}
	var parts []string
	removed := 0
	for _, id := range ch.DeleteConcepts {
		cp, ok := held[id]
		if !ok || !sg.appliesWhereHeld(cp) {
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
		case edits && !sg.appliesWhereHeld(was):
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

// projectsNamed is how many projects a card names of those a concept applies
// in.
const projectsNamed = 10

// contextDeckApplies is where a concept applies.
type contextDeckApplies struct {
	// Applies is project, projects or workspace.
	Applies string `json:"applies,omitempty"`
	// Projects names the projects of a concept that applies in others than the
	// card's, and MoreProjects counts those left out. A reader who manages no
	// terms in one of them gets neither (Server.nameProjects).
	Projects     []string `json:"projects,omitempty"`
	MoreProjects int      `json:"more_projects,omitempty"`

	ids []string
}

// contextDeckWrite is one concept as a kept write would leave it, its terms in
// the source language first.
type contextDeckWrite struct {
	Definition     string `json:"definition,omitempty"`
	DoNotTranslate bool   `json:"do_not_translate,omitempty"`
	// Advisory marks a concept whose rules report and fail no check.
	Advisory bool                     `json:"advisory,omitempty"`
	Terms    []contextDeckConceptTerm `json:"terms"`
	contextDeckApplies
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
	Text   string `json:"text"`
	Locale string `json:"locale,omitempty"`
	contextDeckApplies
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

// appliesIn is where a concept applies, as a card of the project says it.
func appliesIn(c *admission.WorkspaceConcept, projectID string) contextDeckApplies {
	switch {
	case c.Widened:
		return contextDeckApplies{Applies: appliesInWorkspace}
	case slices.Equal(c.Projects, []string{projectID}):
		return contextDeckApplies{Applies: appliesInProject}
	default:
		return contextDeckApplies{Applies: appliesInProjects, ids: c.Projects}
	}
}

// nameProjects names the projects the card says its concepts apply in, for a
// reader who manages terms in each.
func (s *Server) nameProjects(ctx context.Context, wsID string, card *contextDeckCard) error {
	var at []*contextDeckApplies
	for i := range card.Writes {
		at = append(at, &card.Writes[i].contextDeckApplies)
		if was := card.Writes[i].Was; was != nil {
			at = append(at, &was.contextDeckApplies)
		}
	}
	for i := range card.Removed {
		at = append(at, &card.Removed[i].contextDeckApplies)
	}
	if !slices.ContainsFunc(at, func(a *contextDeckApplies) bool { return len(a.ids) > 0 }) {
		return nil
	}
	listed, err := s.ContentStore.ListWorkspaceProjects(ctx, wsID)
	if err != nil {
		return fmt.Errorf("name the projects a term applies in: %w", err)
	}
	names := make(map[string]string, len(listed))
	for _, p := range listed {
		names[p.ID] = p.Name
	}
	for _, a := range at {
		for _, id := range a.ids {
			if name := names[id]; name != "" {
				a.Projects = append(a.Projects, name)
			}
		}
		slices.Sort(a.Projects)
		shown := min(len(a.Projects), projectsNamed)
		a.Projects, a.MoreProjects = a.Projects[:shown], len(a.ids)-shown
	}
	return nil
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
// does not only that it exists. keeps shows a reader who may keep the write
// what stands in each project whose log holds it. The concepts come in the
// order sg names them.
func (card *contextDeckCard) show(sg suggestedTerm, effect admission.Effect, projectID string, keeps bool, source model.LocaleID) {
	named := make(map[string]int, len(sg.change.PutConcepts))
	for i, cp := range sg.change.PutConcepts {
		named[cp.ID] = i - len(sg.change.PutConcepts)
	}
	concepts := slices.Clone(effect.Concepts)
	slices.SortStableFunc(concepts, func(a, b admission.ConceptEffect) int { return named[a.ID] - named[b.ID] })
	level := contextop.LevelProject
	for _, ce := range concepts {
		hidden := ce.Elsewhere || ce.Before != nil && !ce.Before.In(projectID) && !keeps
		if hidden && ce.After == nil {
			continue
		}
		if hidden {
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
				Text: name.Text, Locale: string(name.Locale), contextDeckApplies: appliesIn(ce.Before, projectID), Stays: ce.After != nil,
			})
			continue
		}
		w := deckWrite(ce.After.Concept, source)
		w.contextDeckApplies = appliesIn(ce.After, projectID)
		var before termtypes.Concept
		from := ""
		if ce.Before != nil {
			before, from = ce.Before.Concept, ce.Before.Stream
			was := deckWrite(before, source)
			was.contextDeckApplies = appliesIn(ce.Before, projectID)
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
func (s *Server) suggestedTermCard(ctx context.Context, src deckSource, rv deckReviewer, op string, suggests bool) (contextDeckCard, suggestedTerm, bool, error) {
	logs, err := s.suggestedTerms(ctx, src.project, func(projectID string, sg suggestedTerm) bool {
		return projectID == src.project.ID && sg.op.ID == op
	})
	if err != nil {
		return contextDeckCard{}, suggestedTerm{}, false, err
	}
	writes := logs[src.project.ID].writes
	i := slices.IndexFunc(writes, func(sg suggestedTerm) bool { return sg.op.ID == op })
	if i < 0 {
		return contextDeckCard{}, suggestedTerm{}, false, nil
	}
	sg := writes[i]
	card, err := s.cardOfSuggested(ctx, src.project, src.key, rv, sg, map[string]string{}, suggests)
	if err != nil {
		return contextDeckCard{}, suggestedTerm{}, false, err
	}
	may, err := rv.terms.answers(src.project.ID, sg)
	if err == nil && may.keeps {
		err = s.nameProjects(ctx, src.wsID, &card)
	}
	if err != nil {
		return contextDeckCard{}, suggestedTerm{}, false, err
	}
	reviews := contextop.SelfReviews(src.records)
	if card.Basis == contextop.BasisSelfReview && sg.selfReviewed(src, rv, reviews) {
		return contextDeckCard{}, sg, false, nil
	}
	if sr := reviews[sg.self()]; sr.Current(sg.op.ID) {
		card.SelfReview = &contextDeckSelfReview{By: sr.By.Name, At: sr.At}
	}
	return card, sg, true, nil
}

// dropsWrite is contextDeckCard.decidedBy for a suggested write of terms.
func dropsWrite(projectID string, sg suggestedTerm) func(*termDecider, platauth.Permission) (bool, error) {
	return decidedIn(projectID, func(other *termDecider, _ principal.Principal) (bool, error) {
		may, err := other.answers(projectID, sg)
		return may.drops, err
	})
}

// cardOfSuggested is the card of a write whose effect was read, before
// anybody's self-review of it. names caches the names of members.
func (s *Server) cardOfSuggested(ctx context.Context, project *platstore.Project, key workspace.ProjectKey, rv deckReviewer, sg suggestedTerm, names map[string]string, suggests bool) (contextDeckCard, error) {
	var none contextDeckCard
	effect := sg.effect
	base, err := effect.Revision()
	if err != nil {
		return none, err
	}
	may, err := rv.terms.answers(project.ID, sg)
	if err != nil {
		return none, err
	}
	source := project.DefaultSourceLanguage
	card := contextDeckCard{
		Item: contextop.ItemRef{Kind: contextop.ItemOp, ID: sg.op.ID}, Kind: deckKindConcept,
		Revision: sg.op.ID, BaseRevision: base,
		Status: string(optypes.StatusSuggested), Language: string(source), At: sg.op.At,
		Author:  s.pusherAuthor(ctx, sg.by, names),
		governs: len(effect.Rules) > 0,
	}
	card.secondPerson = card.governs
	card.show(sg, *effect, project.ID, may.keeps, source)
	card.decidedBy = dropsWrite(project.ID, sg)
	card.judge(rv, platauth.PermManageTerms, may.drops, key != "", suggests)
	switch {
	case effect.Elsewhere():
		card.refuseKeep(keepRefusedOtherProject)
	case !effect.Changes():
		card.refuseKeep(keepRefusedNoChange)
	case suggests:
		// Admission leaves a keep as a suggestion where it lands beyond the
		// reader's rights.
	case may.here && !may.drops:
		card.KeepRefused = keepRefusedElsewhere
	case !may.keeps:
		card.refuseKeep(keepRefusedElsewhere)
	}
	return card, nil
}

// settledBySuggestion is which of the server's proposals in waiting the
// reviewer meets as a member's suggestion: a write in the workspace's logs
// that brings the concept a term to use in the proposal's language, where its
// card offers them a keep. Each is named with the operation of the write. A
// proposal is shown again once the write is dropped.
func (s *Server) settledBySuggestion(ctx context.Context, rv deckReviewer, wsID, wsSlug string, logs suggestedByProject, waiting map[termproposal.Pair]bool) (map[termproposal.Pair]string, error) {
	out := map[termproposal.Pair]string{}
	if !slices.ContainsFunc(slices.Collect(maps.Values(logs)), func(in suggestedInProject) bool {
		return slices.ContainsFunc(in.writes, func(sg suggestedTerm) bool { return sg.effect != nil })
	}) {
		return out, nil
	}
	projects, err := s.ContentStore.ListWorkspaceProjects(ctx, wsID)
	if err != nil {
		return nil, fmt.Errorf("read the projects of the suggested terms: %w", err)
	}
	names := map[string]string{}
	for _, project := range projects {
		projectID, in := project.ID, logs[project.ID]
		for _, sg := range in.writes {
			if sg.effect == nil {
				continue
			}
			may, err := rv.terms.answers(projectID, sg)
			if err != nil {
				return nil, err
			}
			if !may.keeps {
				continue
			}
			// The other logs that hold the suggestion may have settled it already.
			adds := slices.DeleteFunc(sg.translates(waiting, project.DefaultSourceLanguage), func(pair termproposal.Pair) bool { return out[pair] != "" })
			if len(adds) == 0 {
				continue
			}
			there, err := rv.in(projectID)
			if err != nil {
				return nil, err
			}
			card, err := s.cardOfSuggested(ctx, project, in.key, there, sg, names, false)
			if err != nil {
				return nil, err
			}
			if !slices.Contains(card.Actions, deckActionKeep) {
				continue
			}
			if card.Basis == contextop.BasisSelfReview {
				src, err := s.contextDeckSource(ctx, project.WorkspaceID, wsSlug, project, rv.userID)
				if err != nil {
					return nil, err
				}
				if sg.selfReviewed(src, there, contextop.SelfReviews(src.records)) {
					continue
				}
			}
			for _, pair := range adds {
				out[pair] = sg.op.ID
			}
		}
	}
	return out, nil
}

// namedIn is the concepts an entry of the queue names: the first each write
// puts, and those it removes.
func namedIn(logs suggestedByProject) []string {
	named := map[string]bool{}
	for _, in := range logs {
		for _, sg := range in.writes {
			if puts := sg.change.PutConcepts; len(puts) > 0 {
				named[puts[0].ID] = true
			}
			for _, id := range sg.change.DeleteConcepts {
				named[id] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(named))
}

// touches reports whether the write puts a term in the language of a waiting
// proposal for its concept, which translates then reads more closely.
func (sg suggestedTerm) touches(waiting map[termproposal.Pair]bool) bool {
	for pair := range waiting {
		for _, cp := range sg.change.PutConcepts {
			if cp.ID == pair.Concept && slices.ContainsFunc(cp.Terms, func(t termtypes.Term) bool { return sameLanguage(t.Locale, pair.Locale) }) {
				return true
			}
		}
	}
	return false
}

// translates is the proposals in waiting that the write would settle with a
// term of its own.
func (sg suggestedTerm) translates(waiting map[termproposal.Pair]bool, source model.LocaleID) []termproposal.Pair {
	var out []termproposal.Pair
	for pair := range waiting {
		for _, cp := range sg.change.PutConcepts {
			if cp.ID == pair.Concept && termcandidate.Translated(cp, source, pair.Locale) {
				out = append(out, pair)
			}
		}
	}
	return out
}

// decideSuggestedTerm records the reader's answer to a suggested write of terms
// from its card. A keep says which terms its card showed (BaseRevision).
func (s *Server) decideSuggestedTerm(c *echo.Context, src deckSource, rv deckReviewer, req contextDeckDecideRequest) error {
	if req.Text != "" {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: "a wording is not offered on this card", Code: deckCodeNotOffered})
	}
	outcome, _, err := s.answerSuggestedTerm(c, src, rv, req, &req.BaseRevision, false)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: outcome})
}

// answerSuggestedTerm keeps or drops (deckActionReject) the write of terms
// req.Item that stands as a suggestion, for every route that answers one. The
// reader may do what the write's card offers them, and admission judges the
// answer again as it is recorded. Where suggests is set, the card offers an
// answer to a member who may not decide too, and admission records theirs as a
// suggestion.
//
// A keep records the change again under the member, a drop records that it is
// set aside, and the terms follow the log. shown is the revision of the terms
// a keep decided on, nil from a caller that does not say: where a keep would
// change something else by then it is refused as stale, with the card as it
// reads now. The keep of a tool's work by the member who directed it is a
// self-review where the workspace asks a second person.
//
// It returns how the answer ended and the operation that records it. It writes
// a refusal and a self-review itself and returns errAnswered then.
func (s *Server) answerSuggestedTerm(c *echo.Context, src deckSource, rv deckReviewer, req contextDeckDecideRequest, shown *string, suggests bool) (outcome, op string, err error) {
	ctx := c.Request().Context()
	card, sg, ok, err := s.suggestedTermCard(ctx, src, rv, req.Item.ID, suggests)
	keeps := req.Action == deckActionKeep
	switch {
	case err != nil:
		return "", "", answered(serverErr(c, err))
	case !ok:
		return "", "", answered(c.JSON(http.StatusConflict, ErrorResponse{Error: errNotOpen, Code: deckCodeNotPending}))
	case keeps && shown != nil && *shown != "" && *shown != card.BaseRevision:
		return "", "", answered(staleCard(c, card))
	case !slices.Contains(card.Actions, req.Action):
		code := deckCodeNotOffered
		if suggests {
			code = cmp.Or(card.KeepRefused, code)
		}
		return "", "", answered(c.JSON(http.StatusForbidden, ErrorResponse{Error: req.Action + " is not offered on this card", Code: code}))
	case keeps && shown != nil && *shown == "":
		return "", "", answered(c.JSON(http.StatusPreconditionRequired, ErrorResponse{
			Error: "this app did not send what it showed of these terms; update the app and refresh", Code: deckCodeUpdateApp,
		}))
	}
	card.Item = sg.self()
	by, outcome := projector.OriginDrop, deckOutcomeDropped
	if keeps {
		by, outcome = projector.OriginKeep, deckOutcomeKept
		// Whoever manages no terms has no review to record: their keep stands
		// as a suggestion.
		if card.Basis == contextop.BasisSelfReview && rv.person && rv.perms.Has(platauth.PermManageTerms) {
			return "", "", answered(s.selfReviewCard(c, src, rv, card, req, sg.heldBy[1:]...))
		}
	}
	judged, op, err := s.recordSuggestionAnswer(c, admission.Project{ID: src.project.ID, Key: src.key}, sg.op, by, shown)
	if errors.Is(err, errShownStale) {
		return "", "", answered(s.refuseStaleSuggested(c, src, rv, req.Item.ID))
	}
	if err != nil {
		return "", "", answered(suggestionAnswerErr(c, err))
	}
	if len(judged.IDs(contextop.Suggested)) > 0 {
		return deckOutcomeWaiting, op, nil
	}
	if err := s.materializeProjectTerms(ctx, src.project.ID); err != nil {
		return "", "", answered(serverErr(c, err))
	}
	if keeps {
		s.recordSelfReview(c, src, rv, card)
	}
	return outcome, op, nil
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
	card, _, ok, err := s.suggestedTermCard(ctx, src, rv, op, false)
	if err != nil {
		return serverErr(c, err)
	}
	if !ok {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: errNotOpen, Code: deckCodeNotPending})
	}
	return staleCard(c, card)
}

// errOtherProject refuses a keep that would write over a term of a project
// whose log does not hold the suggestion.
var errOtherProject = errors.New("the suggestion would change a term of another project")

// suggestionAnswerErr answers for an answer that recordSuggestionAnswer did not
// record.
func suggestionAnswerErr(c *echo.Context, err error) error {
	switch {
	case admission.IsNotWaiting(err):
		return c.JSON(http.StatusConflict, ErrorResponse{Error: errNotOpen, Code: deckCodeNotPending})
	case errors.Is(err, errOtherProject):
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error(), Code: keepRefusedOtherProject})
	}
	if resp, ok := admissionRefusal(c, err); ok {
		return resp
	}
	return serverErr(c, err)
}

// recordSuggestionAnswer records a keep or a drop (by) of the suggestion op of
// a project under the request's member, in every log that holds the suggestion.
// The answers stand or fall as one. It returns how admission judged them, and
// the id they share.
//
// A keep never writes over a term of another project (errOtherProject). shown,
// for an answer to a card, is the base_revision the card carried: the
// suggestion must still be open, and a keep must still change exactly that
// (errShownStale). Both are read on the transaction that records the answer,
// under the lock every write of the workspace's terms takes.
func (s *Server) recordSuggestionAnswer(c *echo.Context, project admission.Project, op workspace.Op, by string, shown *string) (contextop.Judged, string, error) {
	var judged contextop.Judged
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return judged, "", errNoContextTx
	}
	// An answer lands wherever the suggestion is held, and a keep wherever its
	// terms apply.
	member, err := s.memberEverywhere(c, s.ledgerMemberOf(c))
	if err != nil {
		return judged, "", err
	}
	id := ""
	err = txs.InContextTx(c.Request().Context(), func(ctx context.Context, tx platstore.ContextTx) error {
		if err := tx.LockWorkspace(ctx, project.ID); err != nil {
			return err
		}
		logs, err := admission.ReadWorkspace(ctx, tx, project)
		if err != nil {
			return err
		}
		if err := stillShown(ctx, logs, project.ID, op.ID, by == projector.OriginKeep, shown); err != nil {
			return err
		}
		copies := logs.Copies(project.ID, op.ID)
		if len(copies) == 0 {
			// A change that waits to settle the suggestion settled it
			// meanwhile, and the answer is recorded beside it.
			copies = []admission.Copy{{Project: project, Op: op}}
		}
		parts, err := logs.Answers(ctx, copies, by)
		if err != nil {
			return err
		}
		all, err := admission.AdmitAnswer(ctx, tx, member.admissionPrincipal(project.ID), parts)
		if err == nil {
			judged, id = all[0], parts[0].Batch.Ops[0].ID
		}
		return err
	})
	return judged, id, err
}

// stillShown refuses an answer to a suggestion that is not open any more, or
// whose keep would write over a term of another project or change something else
// than the card showed (recordSuggestionAnswer). A drop without a card is
// recorded whatever the suggestion would change.
func stillShown(ctx context.Context, logs *admission.Reading, projectID, op string, keeps bool, shown *string) error {
	if !keeps && shown == nil {
		return nil
	}
	effect, err := logs.EffectOf(ctx, projectID, op)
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
