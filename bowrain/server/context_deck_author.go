package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/contextop"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Who wrote an item.
//
// A concept's author is the member the server stamped on the write that last
// changed its words (conceptWriters), or, for words a change-set brought,
// the author of its op (mergedWriters). A voice rule's author is the member
// who pushed the import that created it (voiceImporters), or the one the
// ledger names for the edit. "Last" and "first" are the server's accept
// order, which no client chooses.
//
// A store write that carries out an import names it as its cause
// (projector.Origin.Cause). The import is shown only when one member pushed
// both. The import's actor and the agent the git history names come from the
// client: they are shown and never decide a keep.

// unnamed reports an author no record names: neither a member nor a name.
func (a contextDeckAuthor) unnamed() bool {
	return (a.Kind == "" || a.Kind == string(optypes.ActorPerson)) && a.Name == "" && a.userID == "" && a.Host == ""
}

// judged is the author a card is judged by: the importer behind an agent
// claim, or the author itself.
func (a contextDeckAuthor) judged() contextDeckAuthor {
	if a.importer != nil {
		return *a.importer
	}
	return a
}

// coAuthorship reports whether an agent or a tool co-authored the item and
// the members who directed that work. An agent a file's git history names
// (a Co-Authored-By trailer, say) was directed by the member who pushed the
// import, or by whoever issued the token a tool pushed it with. As in git,
// co-authorship is the pushing client's declaration.
func (a contextDeckAuthor) coAuthorship() (bool, []string) {
	if a.importer != nil {
		return true, directors(append([]string{a.importer.userID}, a.importer.directedBy...)...)
	}
	return a.AgentAuthored, a.directedBy
}

// writtenAuthor is who wrote the item keys name, of those the import origin
// created, where importer is the member who pushed the import. An agent the
// history names is shown as the author, for that member, and that member is
// who the card is judged by.
func writtenAuthor(origin *contextDeckOrigin, importer contextDeckAuthor, keys []string) contextDeckAuthor {
	if origin.imported == nil {
		return importer
	}
	claim, ok := origin.imported.AuthorshipOf(keys...)
	if !ok || claim.Agent == "" {
		return importer
	}
	// The member the agent ran for is the one who pushed what it wrote: the
	// importer, or the member a tool ran for.
	forName := importer.Name
	if importer.Kind != string(optypes.ActorPerson) {
		forName = importer.OnBehalfOf
	}
	return contextDeckAuthor{
		Kind: string(optypes.ActorAgent), Name: claim.Agent, Session: claim.Session,
		OnBehalfOf: forName, AgentAuthored: true, importer: &importer,
	}
}

// pusherAuthor is the author a segment stamp names: the member, or the tool
// a member's token ran.
func (s *Server) pusherAuthor(ctx context.Context, p platstore.Pusher, names map[string]string) contextDeckAuthor {
	member := s.memberAuthor(ctx, p.UserID, names)
	if p.Tool == "" {
		return member
	}
	return contextDeckAuthor{
		Kind: string(optypes.ActorTool), Name: p.Tool, OnBehalfOf: member.Name,
		AgentAuthored: true, directedBy: directors(p.UserID),
	}
}

// importedBy is who the server stamped on the write that put an item, and
// the import the write provably carries out, if any.
//
// A store write recorded before imports named their operation
// (projector.Origin.Cause) is credited to the member stamped on the write
// itself. The server set that stamp and no client chose it. shown is then
// the latest record of the same file that member pushed with its git
// authorship, which is shown and decides nothing.
type importedBy struct {
	cause  string
	pusher platstore.Pusher
	shown  *contextop.ImportSource
}

// credit names the author of what an import or another write put: the member
// the server stamped on it. The import comes with it as the
// card's origin, where one is recorded.
func (s *Server) credit(ctx context.Context, origins []*contextDeckOrigin, by importedBy, keys []string, names map[string]string) (*contextDeckOrigin, contextDeckAuthor, bool) {
	if by.cause == "" {
		// A write that carries out no import, or one from before imports
		// named their operation: the member stamped on it, with the history a
		// later record of its file shows.
		if by.pusher.UserID == "" {
			return nil, contextDeckAuthor{}, false
		}
		importer := s.pusherAuthor(ctx, by.pusher, names)
		if by.shown == nil {
			return nil, importer, true
		}
		return nil, writtenAuthor(&contextDeckOrigin{imported: by.shown}, importer, keys), true
	}
	importer := s.pusherAuthor(ctx, by.pusher, names)
	o := originByID(origins, by.cause)
	if o == nil {
		return nil, importer, true
	}
	shown := *o
	shown.Author = importer
	return &shown, writtenAuthor(o, importer, keys), true
}

// conceptKeys are the texts a concept is looked up by in an import's
// authorship: its terms.
func conceptKeys(card contextDeckCard) []string {
	keys := make([]string, 0, len(card.Terms))
	for _, t := range card.Terms {
		keys = append(keys, t.Text)
	}
	return keys
}

// deckImports are the imports of a project's log, for telling which of them
// a store write carries out.
type deckImports struct {
	// pushers names who pushed each import that read items in, by operation
	// id.
	pushers map[string]platstore.Pusher
	// latest is, per file and member, the last import record of the file the
	// member pushed that carries its git authorship, in the server's accept
	// order.
	latest map[fileBy]*contextop.ImportSource
}

type fileBy struct{ path, user, tool string }

// importsOf reads the imports of the log.
func importsOf(src deckSource, entries []admission.Entry) deckImports {
	ops := map[string]*contextop.ImportSource{}
	for _, r := range src.records {
		if r.Kind == contextop.KindImport && r.Import != nil {
			ops[r.ID] = r.Import
		}
	}
	out := deckImports{pushers: map[string]platstore.Pusher{}, latest: map[fileBy]*contextop.ImportSource{}}
	for _, e := range entries {
		in, ok := ops[e.Op.ID]
		if !ok {
			continue
		}
		if !in.Attributes {
			out.pushers[e.Op.ID] = e.PushedBy
		}
		if in.Path != "" && e.PushedBy.UserID != "" && (in.WrittenBy != nil || len(in.Rows) > 0) {
			out.latest[fileBy{in.Path, e.PushedBy.UserID, e.PushedBy.Tool}] = in
		}
	}
	return out
}

// carriedOut is the import a store write provably carries out.
func (d deckImports) carriedOut(pushedBy platstore.Pusher, origin projector.Origin) (importedBy, bool) {
	if origin.By != "import" {
		return importedBy{}, false
	}
	if origin.Cause == "" {
		// Recorded before imports named their operation: the member stamped
		// on the write, shown with the latest import of the same file they
		// pushed.
		if pushedBy.UserID == "" {
			return importedBy{}, false
		}
		by := importedBy{pusher: pushedBy}
		if origin.Source != "" {
			by.shown = d.latest[fileBy{origin.Source, pushedBy.UserID, pushedBy.Tool}]
		}
		return by, true
	}
	pusher, ok := d.pushers[origin.Cause]
	if !ok || !samePusher(pushedBy, pusher) {
		return importedBy{}, false
	}
	return importedBy{cause: origin.Cause, pusher: pusher}, true
}

// conceptWriter is who the log shows wrote what a concept says.
type conceptWriter struct {
	by importedBy
	// filed says only the server wrote it: the concept names who filed it.
	filed bool
	// before is the concept as it was before its words last changed, empty
	// where that write created it.
	before termtypes.Concept
	// rules are the decided rules that the latest writes of the concept carried
	// out (ruleDecisions.carriedOut), asked is the concept as it was before
	// them, empty where they made it, and says is the concept as they left it.
	rules       []string
	asked, says termtypes.Concept
}

// logWriters is what the log shows of who wrote the concepts.
type logWriters struct {
	of map[string]conceptWriter
	// gap says that a terms write of the log could not be read. It may have
	// put any concept.
	gap bool
	// decisions are the answers to the project's term rules.
	decisions ruleDecisions
	// alone and hand are what the owner of the workspace decided alone, and what
	// a member made by hand (conceptRuns).
	alone, hand *decidedRuns
}

// runs are the runs that the changes of a concept end in.
func (w logWriters) runs(conceptID string) (out conceptRuns) {
	if w.alone != nil {
		out.alone, out.hand = w.alone.of[conceptID], w.hand.of[conceptID]
	}
	return out
}

// settledBy reports a concept whose words only carry out rules that somebody
// decided on cards of their own, so nobody is asked about them again, and
// returns the concept as it was before those rules, empty where they made it.
// The concept is compared with what the rules give now (sameConcept), so a rule
// that says something else since, or a write that did more, is asked about. So
// is a concept that somebody put in force across the workspace, where a rule
// holds in its project.
func (w logWriters) settledBy(cp termtypes.Concept) (before termtypes.Concept, ok bool) {
	writer := w.of[cp.ID]
	// The log says what a concept is, and the workspace which projects hold it.
	if len(writer.rules) == 0 || termscope.Workspace(cp) || !sameConcept(admission.PlacedAs(cp, writer.says), writer.says) {
		return termtypes.Concept{}, false
	}
	return writer.asked, w.decisions.give(writer.asked, writer.says, writer.rules)
}

// unknown reports a concept that a write nobody can read may have changed
// last. Nothing says who wrote its words, and what the concept says of itself
// does not count.
func (w logWriters) unknown(conceptID string) bool {
	_, ok := w.of[conceptID]
	return w.gap && !ok
}

// ruleDecisions is what the log shows of the answers to a project's term rules.
type ruleDecisions struct {
	// rules are the ones a person decided, in force or set aside, by id, as
	// they read now.
	rules map[string]contextop.Record
	// by are the members whose admitted answers decided each of them.
	by       map[string][]platstore.Pusher
	language model.LocaleID
}

// readDecisions reads the answers among the operations admitted, about the term
// rules of records.
func readDecisions(admitted []admission.Entry, records []contextop.Record, language model.LocaleID) ruleDecisions {
	d := ruleDecisions{rules: map[string]contextop.Record{}, by: map[string][]platstore.Pusher{}, language: language}
	for _, r := range records {
		if _, ok := r.Rule(); ok && (r.Established || r.Status == optypes.StatusDropped) {
			d.rules[r.ID] = r
		}
	}
	for _, e := range admitted {
		rule, err := contextop.RuleOf(e.Op.Kind)
		if err != nil || !rule.Context() || !rule.Governs() || e.PushedBy.UserID == "" {
			continue
		}
		var body struct {
			Target string `json:"target"`
		}
		if json.Unmarshal(e.Op.Payload, &body) != nil {
			continue
		}
		id := cmp.Or(body.Target, e.Op.ID)
		d.by[id] = append(d.by[id], e.PushedBy)
	}
	return d
}

// carriedOut names the decided rule that a terms write carries out, empty when
// nothing shows that it does. A write says itself what its cause is, so that
// alone shows nothing: either the server wrote it, with an answer it recorded
// (admission.Writer, a name no push may use), or whoever pushed it also made
// an answer about the rule that was let in. A write that also changes how
// concepts relate, or that is made on a stream, does more than a rule.
func (d ruleDecisions) carriedOut(e admission.Entry, w *termsWrite) string {
	if _, ok := d.rules[w.cause]; !ok || w.more {
		return ""
	}
	if e.Writer == admission.Writer && w.origin == admission.Writer {
		return w.cause
	}
	if e.PushedBy.UserID != "" && slices.ContainsFunc(d.by[w.cause], func(by platstore.Pusher) bool { return samePusher(e.PushedBy, by) }) {
		return w.cause
	}
	return ""
}

// give reports whether carrying out the rules named, as they read now, turns
// the concept was into now, in everything a rule sets (sameConcept). A rule that
// is set aside gives no word.
func (d ruleDecisions) give(was, now termtypes.Concept, rules []string) bool {
	var concepts []termtypes.Concept
	if was.ID != "" {
		concepts = append(concepts, was)
	}
	for _, id := range rules {
		r := d.rules[id]
		change := projector.WithoutRule(concepts, r, d.language, "en")
		if r.Established {
			change = projector.WithRule(concepts, r, d.language, false)
		}
		for _, id := range change.DeleteConcepts {
			concepts = slices.DeleteFunc(concepts, func(c termtypes.Concept) bool { return c.ID == id })
		}
		for _, put := range change.PutConcepts {
			if i := slices.IndexFunc(concepts, func(c termtypes.Concept) bool { return c.ID == put.ID }); i >= 0 {
				concepts[i] = put
			} else {
				concepts = append(concepts, put)
			}
		}
	}
	return slices.ContainsFunc(concepts, func(c termtypes.Concept) bool { return sameConcept(c, now) })
}

// sameConcept reports whether two versions of a concept are the same in
// everything but when each was written: the words with their standing, forms,
// notes and dates, the advisory and Do not translate marks, and where it
// applies. knowledge.SameWords answers another question, who wrote the words,
// and leaves out what a check goes by.
func sameConcept(a, b termtypes.Concept) bool {
	plain := func(c termtypes.Concept) termtypes.Concept {
		c = terms.NormalizedConcept(c)
		c.CreatedAt, c.UpdatedAt = time.Time{}, time.Time{}
		// The store gives a source to a concept that names none.
		c.Source = cmp.Or(c.Source, termtypes.TermSourceTerminology)
		if len(c.Properties) == 0 {
			c.Properties = nil
		}
		c.Terms = slices.Clone(c.Terms)
		for i, t := range c.Terms {
			if t.Validity == nil {
				continue
			}
			v := *t.Validity
			for _, at := range []**time.Time{&v.ValidFrom, &v.ValidTo} {
				if *at != nil {
					utc := (*at).UTC()
					*at = &utc
				}
			}
			c.Terms[i].Validity = &v
		}
		slices.SortFunc(c.Terms, func(x, y termtypes.Term) int {
			return cmp.Or(cmp.Compare(x.Locale, y.Locale), cmp.Compare(x.Text, y.Text))
		})
		return c
	}
	x, errX := json.Marshal(plain(a))
	y, errY := json.Marshal(plain(b))
	return errX == nil && errY == nil && string(x) == string(y)
}

// conceptWriters names who wrote what each concept of the project's log says
// now: the member or the tool the server stamped on the last admitted write
// that changed its words (knowledge.SameWords), whatever route the write
// came by. A concept no write in the log put is missing from the answer, and so
// is one whose words did not change after a write that cannot be read.
//
// A keep puts a suggestion in force under the member who decided it, and the
// words stay those of whoever pushed the suggestion. The server's own writes
// (a scan's filing, a translation it proposes) credit nobody and take no
// concept from the member who wrote it.
func (s *Server) conceptWriters(ctx context.Context, src deckSource) (logWriters, error) {
	entries, _, err := s.deckLog(ctx, src)
	if err != nil {
		return logWriters{}, err
	}
	src.log = entries
	admitted, reader, err := s.admittedLog(ctx, src)
	if err != nil || reader == nil {
		return logWriters{}, err
	}
	reads := &storeReads{LogReader: reader}
	log := &termsWrites{reader: reads, imports: importsOf(src, entries),
		entries: make(map[string]admission.Entry, len(entries)), admitted: map[string]bool{}, kept: map[string]*termsWrite{}}
	for _, e := range entries {
		log.entries[e.Op.ID] = e
	}
	for _, e := range admitted {
		log.admitted[e.Op.ID] = true
	}
	decisions := readDecisions(admitted, src.records, src.project.DefaultSourceLanguage)
	alone, hand := newDecidedRuns(), newDecidedRuns()
	hands := &handWrites{entries: log.entries}
	out := logWriters{of: map[string]conceptWriter{}, decisions: decisions, alone: alone, hand: hand}
	says := map[string]termtypes.Concept{}
	for _, e := range admitted {
		decided := ""
		if src.decidedAlone[e.Op.ID] {
			decided = ownerAlone
		}
		if e.Op.Kind == projector.KindRules {
			ids, err := widened(ctx, reads, e.Op)
			if err != nil {
				alone.unread()
				hand.unread()
			}
			for _, id := range ids {
				was, held := says[id]
				alone.spread(decided, was, held, id)
				hand.spread(hands.by(e.Op.ID), was, held, id)
			}
			continue
		}
		if e.Op.Kind != projector.KindTerms {
			continue
		}
		w, err := log.read(ctx, e)
		if err != nil {
			// Nobody can be shown to have written what a concept says until a
			// later write changes it.
			slog.WarnContext(ctx, "context deck: read a terms write", "project", src.project.ID, "op", e.Op.ID, "error", err)
			out = logWriters{of: map[string]conceptWriter{}, gap: true, decisions: decisions, alone: alone, hand: hand}
			alone.unread()
			hand.unread()
			continue
		}
		for _, id := range w.deletes {
			// Whoever writes it again is its author, also with the same words.
			delete(says, id)
			delete(out.of, id)
			alone.remove(id)
			hand.remove(id)
		}
		rule := decisions.carriedOut(e, w)
		for _, c := range w.puts {
			was, held := says[c.ID]
			says[c.ID] = c
			alone.change(decided, was, held, c)
			hand.change(log.handOf(ctx, hands, w, c), was, held, c)
			prior := out.of[c.ID]
			// Any other write ends the run of those that carry out rules.
			settle := func(cw conceptWriter) {
				cw.rules, cw.asked, cw.says = nil, termtypes.Concept{}, termtypes.Concept{}
				if rule != "" {
					cw.asked, cw.says = was, c
					if len(prior.rules) > 0 {
						cw.asked = prior.asked
					}
					cw.rules = append(slices.Clone(prior.rules), rule)
				}
				out.of[c.ID] = cw
			}
			if held && knowledge.SameWords(was, c) {
				if _, ok := out.of[c.ID]; ok {
					settle(prior)
				}
				continue
			}
			if e.PushedBy.Server {
				if _, ok := out.of[c.ID]; !ok && !out.gap {
					settle(conceptWriter{filed: true, before: was})
				}
				continue
			}
			settle(conceptWriter{by: log.writerOf(ctx, w, c), before: was})
		}
	}
	if reads.failed != nil {
		return logWriters{}, fmt.Errorf("read the project's terms writes: %w", reads.failed)
	}
	return out, nil
}

// storeReads is a log reader that keeps a read the store failed, as opposed
// to a blob nobody holds.
type storeReads struct {
	projector.LogReader
	failed error
}

func (r *storeReads) Blob(ctx context.Context, digest string) ([]byte, error) {
	data, err := r.LogReader.Blob(ctx, digest)
	if err != nil && !errors.Is(err, workspace.ErrNoBlob) {
		r.failed = err
	}
	return data, err
}

// termsWrite is one terms write of a log.
type termsWrite struct {
	id string
	// by is who pushed it, with the import it carries out.
	by importedBy
	// keeps is the suggestion it says it puts in force.
	keeps string
	// origin and cause are who it says wrote it, and the operation it says it
	// carries out.
	origin, cause string
	// more says that it does more than put and delete concepts.
	more bool
	// deletes are the concepts it removes, before it puts any.
	deletes []string
	puts    []termtypes.Concept
	// unread says that the log cannot read it.
	unread bool
}

// termsWrites reads the terms writes of a project's log.
type termsWrites struct {
	reader  projector.LogReader
	imports deckImports
	entries map[string]admission.Entry
	// admitted are the operations in force. The others are suggestions.
	admitted map[string]bool
	// kept holds the suggestions read so far, nil for an id that names none.
	kept map[string]*termsWrite
}

func (l *termsWrites) read(ctx context.Context, e admission.Entry) (*termsWrite, error) {
	change, err := projector.TermsChangeOf(ctx, l.reader, e.Op)
	if err != nil {
		return nil, err
	}
	origin, err := projector.OriginOf(e.Op)
	if err != nil {
		return nil, err
	}
	w := &termsWrite{id: e.Op.ID, by: importedBy{pusher: e.PushedBy}, deletes: change.DeleteConcepts, puts: change.PutConcepts}
	if by, ok := l.imports.carriedOut(e.PushedBy, origin); ok {
		w.by = by
	}
	if origin.By == projector.OriginKeep {
		w.keeps = origin.Cause
	}
	w.origin, w.cause = origin.By, origin.Cause
	w.more = change.Stream != "" || len(change.PutRelations) > 0 || len(change.DeleteRelations) > 0
	return w, nil
}

// writerOf is who wrote the words of c in the write w. The words of a keep are
// those of the suggestion it names, as long as the suggestion says the same.
func (l *termsWrites) writerOf(ctx context.Context, w *termsWrite, c termtypes.Concept) importedBy {
	return l.from(ctx, w, c, func(_ *termsWrite, suggested termtypes.Concept) bool {
		return knowledge.SameWords(suggested, c)
	}).by
}

// handOf is the member who made c by hand as the write w left it, empty where
// nobody is shown to have. A member who keeps a suggestion as it is leaves it the
// work of whoever made it. With any change it is their own.
func (l *termsWrites) handOf(ctx context.Context, hands *handWrites, w *termsWrite, c termtypes.Concept) string {
	return hands.by(l.from(ctx, w, c, func(keep *termsWrite, suggested termtypes.Concept) bool {
		return hands.by(keep.id) != "" && !l.admitted[keep.keeps] && sameConcept(admission.PlacedAs(suggested, c), c)
	}).id)
}

// from is the write that c in the write w comes from: the one a keep names, where
// follows says so of the keep and of the concept it kept. One that cannot be read
// is nobody's.
func (l *termsWrites) from(ctx context.Context, w *termsWrite, c termtypes.Concept, follows func(keep *termsWrite, suggested termtypes.Concept) bool) *termsWrite {
	for seen := map[string]bool{}; w.keeps != "" && !seen[w.id]; {
		seen[w.id] = true
		s, ok := l.kept[w.keeps]
		if !ok {
			if e, held := l.entries[w.keeps]; held && e.Op.Kind == projector.KindTerms {
				var err error
				if s, err = l.read(ctx, e); err != nil {
					s = &termsWrite{unread: true}
				}
			}
			l.kept[w.keeps] = s
		}
		if s != nil && s.unread {
			return &termsWrite{unread: true}
		}
		if s == nil || !slices.ContainsFunc(s.puts, func(p termtypes.Concept) bool {
			return p.ID == c.ID && follows(w, p)
		}) {
			break
		}
		w = s
	}
	return w
}

// mergedWriters names who wrote the words each concept got from a merged
// change-set: the author of the op, since the write itself is stamped with
// the member who merged (merged). It walks a concept's revisions back from the
// latest while they say what the concept says now, so a merge that changed only
// a note names nobody. A concept edited after its merge is missing from the
// answer, and so is one no change-set wrote or whose writer is unknown
// (conceptWriters).
//
// An agent's or a tool's op is directed by the member it ran for, or, where
// the change-set names none, by the member who merged it.
func (s *Server) mergedWriters(ctx context.Context, wsID string, concepts []termtypes.Concept, latest map[string]*knowledge.ConceptRevision, writers logWriters, names map[string]string) (map[string]contextDeckAuthor, error) {
	revisions := map[string][]*knowledge.ConceptRevision{}
	for _, cp := range concepts {
		if rev := latest[cp.ID]; rev != nil && !writers.unknown(cp.ID) {
			revisions[cp.ID] = []*knowledge.ConceptRevision{rev}
		}
	}
	if len(revisions) == 0 {
		return nil, nil
	}
	found := map[string]mergedOp{}
	// The latest revision answers for almost every concept. The older ones
	// are read only for those a later merge touched without changing a word.
	older, err := s.findMergedOps(ctx, wsID, concepts, revisions, writers, found)
	if err != nil {
		return nil, err
	}
	if len(older) > 0 {
		if revisions, err = s.KnowledgeStore.RevisionsOf(ctx, wsID, older); err != nil {
			return nil, err
		}
		if _, err = s.findMergedOps(ctx, wsID, concepts, revisions, writers, found); err != nil {
			return nil, err
		}
	}
	var origins map[string]string
	out := make(map[string]contextDeckAuthor, len(found))
	for id, m := range found {
		author := s.memberAuthor(ctx, m.op.CreatedBy, names)
		if author.AgentAuthored {
			if origins == nil {
				merged, err := s.KnowledgeStore.ListChangeSets(ctx, wsID, knowledge.ChangeSetMerged)
				if err != nil {
					return nil, err
				}
				origins = make(map[string]string, len(merged))
				for _, cs := range merged {
					origins[cs.ID] = cs.Origin
				}
			}
			_, _, member, _ := knowledge.PushOriginOf(origins[m.op.ChangesetID])
			if member != "" {
				author.OnBehalfOf, _ = s.memberName(ctx, member, names)
			}
			author.directedBy = directors(cmp.Or(member, m.mergedBy))
		}
		out[id] = author
	}
	return out, nil
}

// mergedOp is the op of a merged change-set that gave a concept its words,
// and the member who merged it.
type mergedOp struct {
	op       *knowledge.ChangeSetOp
	mergedBy string
}

// findMergedOps adds to found the op that gave each concept its words, among
// the change-sets of the revisions given, oldest first. It returns the
// concepts for which only an older revision can name one.
func (s *Server) findMergedOps(ctx context.Context, wsID string, concepts []termtypes.Concept, revisions map[string][]*knowledge.ConceptRevision, writers logWriters, found map[string]mergedOp) (older []string, err error) {
	var changeSets []string
	for _, revs := range revisions {
		for _, rev := range revs {
			changeSets = append(changeSets, rev.ChangesetID)
		}
	}
	slices.Sort(changeSets)
	ops, err := s.KnowledgeStore.OpsOf(ctx, wsID, slices.Compact(changeSets))
	if err != nil {
		return nil, err
	}
	byConcept := make(map[string]map[string][]*knowledge.ChangeSetOp, len(ops))
	for id, of := range ops {
		byConcept[id] = knowledge.OpsByConcept(of)
	}
	for _, cp := range concepts {
		revs := revisions[cp.ID]
		if len(revs) == 0 {
			continue
		}
		var before *termtypes.Concept
		writer, written := writers.of[cp.ID]
		if written {
			before = &writer.before
		}
		further := revs[0].Rev > 1
		for i, rev := range slices.Backward(revs) {
			if !says(rev, cp) {
				further = false
				break
			}
			op, guessed := knowledge.WordsOp(ctx, byConcept[rev.ChangesetID][cp.ID], cp.ID, before)
			if op == nil || written && !merged(writer, rev) {
				continue
			}
			if guessed && i == 0 && further {
				// The revision before it may say the same already.
				break
			}
			if guessed && i > 0 && says(revs[i-1], cp) {
				continue
			}
			found[cp.ID] = mergedOp{op: op, mergedBy: rev.Actor}
			further = false
			break
		}
		if further {
			older = append(older, cp.ID)
		}
	}
	return older, nil
}

// says reports whether the concept said at the revision what it says now.
func says(rev *knowledge.ConceptRevision, now termtypes.Concept) bool {
	said := rev.Concept()
	return said != nil && knowledge.SameWords(*said, now)
}

// merged reports whether the merge recorded as rev can have made the write w:
// the server stamped the write with whoever merged. A concept taken out and
// written again says what a merge said, and is the work of whoever wrote it
// again.
func merged(w conceptWriter, rev *knowledge.ConceptRevision) bool {
	by := w.by.pusher.UserID
	if w.by.pusher.Tool != "" {
		by = platauth.ToolIdentityPrefix + w.by.pusher.Tool
	}
	return by != "" && by == rev.Actor
}

// voiceImporters names the import that provably created each voice rule card
// asked for, by the card's index. A rule missing from the answer was created
// by no import, by an import whose write another member pushed, or by a write
// the log cannot read.
//
// It reads the project's log in the order the server accepted it
// (admission.ReadProjectLog) and stops once every rule is found. The first
// write that puts a rule created it.
func (s *Server) voiceImporters(ctx context.Context, src deckSource, voice []contextDeckCard) (map[int]importedBy, error) {
	out := map[int]importedBy{}
	pending := map[int]bool{}
	for i, c := range voice {
		if c.Pattern != nil {
			pending[i] = true
		}
	}
	if len(pending) == 0 {
		return out, nil
	}
	entries, reader, err := s.deckLog(ctx, src)
	if err != nil || reader == nil {
		return out, err
	}
	imports := importsOf(src, entries)
	for _, e := range entries {
		if len(pending) == 0 {
			break
		}
		if e.Op.Kind != projector.KindVoice {
			continue
		}
		change, err := projector.VoiceChangeOf(ctx, reader, e.Op)
		if err != nil {
			// A write the log cannot read may have created any rule, so no
			// later write can be shown to be first.
			return out, nil
		}
		origin, err := projector.OriginOf(e.Op)
		if err != nil {
			return out, nil
		}
		by, ok := imports.carriedOut(e.PushedBy, origin)
		for i := range pending {
			if !putsPattern(change.Put, voice[i]) {
				continue
			}
			delete(pending, i)
			if ok {
				out[i] = by
			}
		}
	}
	return out, nil
}

// deckLog reads the project's log in the order the server accepted it, with
// a reader for the blobs its operations name. The reader is nil for a project
// that keeps no log.
func (s *Server) deckLog(ctx context.Context, src deckSource) ([]admission.Entry, *contextLog, error) {
	objects, ok := s.contextObjects()
	if !ok || src.project == nil || src.key == "" {
		return nil, nil, nil
	}
	entries := src.log
	if entries == nil {
		var err error
		if entries, err = admission.ReadProjectLog(ctx, objects, src.project.ID, src.key); err != nil {
			return nil, nil, fmt.Errorf("read the project's log: %w", err)
		}
	}
	return entries, &contextLog{objects: objects, cache: s.contextLogs.project(src.project.ID), project: src.project.ID}, nil
}

// scanWork names the members who requested the scan as directing a scan
// candidate card (scanConcept), when the log shows the scan alone wrote its
// concept (admission.ScanWork). Under block, the member who asked for a scan
// then reviews its candidates as their own work, and another person keeps
// them. The concept's properties alone direct nothing, because a client can
// write them. A card left with no director stays undirected, and a log that
// holds a write nobody can read directs nothing.
func (s *Server) scanWork(ctx context.Context, src deckSource, cards []contextDeckCard) error {
	claimed := map[string]bool{}
	for _, c := range cards {
		if c.scanConcept != "" {
			claimed[c.scanConcept] = true
		}
	}
	if len(claimed) == 0 {
		return nil
	}
	entries, reader, err := s.deckLog(ctx, src)
	if err != nil || reader == nil {
		return err
	}
	scan, _, err := admission.ScanWork(ctx, reader, entries, claimed)
	if err != nil {
		slog.WarnContext(ctx, "context deck: read the scan's writes", "error", err)
		return nil
	}
	for i := range cards {
		if id := cards[i].scanConcept; id != "" && scan[id] {
			cards[i].Author.directedBy = directors(append(cards[i].Author.directedBy, cards[i].scanRequesters...)...)
			s.verifyRule(ctx, src, &cards[i])
		}
	}
	return nil
}

// verifyRule believes the word rule a candidate claims the corrections loop
// proposed (claimedRule) when its profile belongs to the workspace; scanWork
// calls it only for a concept the log shows the server alone wrote. A
// verified rule shows on the card, and keeping it puts a governed rule in
// force, so it is decided as any other governed keep: with the review
// permission too. An unverified claim leaves an ordinary candidate.
func (s *Server) verifyRule(ctx context.Context, src deckSource, card *contextDeckCard) {
	claim := card.claimedRule
	if claim == nil || claim.profileID == "" || s.VoiceStore == nil || src.wsID == "" {
		return
	}
	profile, err := s.voiceIn(src.wsID).GetProfile(ctx, claim.profileID)
	if err != nil || profile == nil || profile.Scope != src.wsID {
		return
	}
	card.rule = claim
	card.governs = true
	card.Term = &contextDeckTermRule{Term: claim.rule.Term, Replacement: claim.rule.Replacement}
}

// directors are the member ids the records link to a piece of work, each
// once.
func directors(ids ...string) []string {
	var out []string
	for _, id := range ids {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// samePusher reports two segment stamps that name one member, through the
// same tool or none.
func samePusher(a, b platstore.Pusher) bool {
	return a.UserID != "" && a.UserID == b.UserID && a.Tool == b.Tool
}

// putsPattern reports whether a voice write puts the profile a voice rule
// card belongs to, holding the card's pattern in the card's list.
func putsPattern(put []*coreprofile.VoiceProfile, card contextDeckCard) bool {
	for _, p := range put {
		if p == nil || !sameProfile(p.ID, card.Item.Profile, card.Pattern.Profile) && !sameProfile(p.Name, card.Item.Profile, card.Pattern.Profile) {
			continue
		}
		list := p.Style.ProhibitedPatterns
		if card.Pattern.List == "required" {
			list = p.Style.RequiredPatterns
		}
		for _, pat := range list {
			if pat.Regex == card.Pattern.Regex {
				return true
			}
		}
	}
	return false
}
