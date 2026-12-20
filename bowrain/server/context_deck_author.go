package server

import (
	"context"
	"log/slog"
	"slices"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
)

// Who wrote an item an import brought in.
//
// The store write that first put the item names the import that read it as
// its cause (projector.Origin.Cause). The import is credited only when one
// member pushed both. "First" is the server's accept order, which no client
// chooses, so a later import credits nobody.
//
// The card is judged by the member the server stamped on the import's push.
// The import's actor and the agent the git history names come from the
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

// importedBy is the import that provably created an item, and who the
// server stamped on its push.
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

// credit gives a card the import that created it, shown under the member
// the server stamped on the import's push.
func (s *Server) credit(ctx context.Context, origins []*contextDeckOrigin, by importedBy, keys []string, names map[string]string) (*contextDeckOrigin, contextDeckAuthor, bool) {
	if by.cause == "" {
		// A write from before imports named their operation: the member
		// stamped on it, with the history a later record of its file shows.
		if by.pusher.UserID == "" {
			return nil, contextDeckAuthor{}, false
		}
		importer := s.pusherAuthor(ctx, by.pusher, names)
		if by.shown == nil {
			return nil, importer, true
		}
		return nil, writtenAuthor(&contextDeckOrigin{imported: by.shown}, importer, keys), true
	}
	o := originByID(origins, by.cause)
	if o == nil {
		return nil, contextDeckAuthor{}, false
	}
	importer := s.pusherAuthor(ctx, by.pusher, names)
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

// importCreators names the import that provably created each item asked
// for: concepts by id, and voice rules by their card's index in voice. An
// item missing from the answer was created by no import, by an import whose
// write another member pushed, or by a write the log cannot read.
//
// It reads the project's log in the order the server accepted it
// (admission.ReadProjectLog) and stops once every item is found. The first
// write that puts an item created it.
func (s *Server) importCreators(ctx context.Context, src deckSource, concepts map[string]bool, voice []contextDeckCard) (byConcept map[string]importedBy, byVoice map[int]importedBy) {
	byConcept, byVoice = map[string]importedBy{}, map[int]importedBy{}
	pendingVoice := map[int]bool{}
	for i, c := range voice {
		if c.Pattern != nil {
			pendingVoice[i] = true
		}
	}
	pendingConcepts := len(concepts)
	if pendingConcepts == 0 && len(pendingVoice) == 0 {
		return byConcept, byVoice
	}
	entries, reader, ok := s.deckLog(ctx, src)
	if !ok {
		return byConcept, byVoice
	}
	imports := map[string]platstore.Pusher{}
	importOps := map[string]*contextop.ImportSource{}
	for _, r := range src.records {
		if r.Kind == contextop.KindImport && r.Import != nil {
			importOps[r.ID] = r.Import
		}
	}
	// latest is, per file and member, the last import record of the file
	// the member pushed that carries its git authorship, in the server's
	// accept order.
	type fileBy struct{ path, user, tool string }
	latest := map[fileBy]*contextop.ImportSource{}
	latestKey := func(path string, p platstore.Pusher) fileBy { return fileBy{path, p.UserID, p.Tool} }
	for _, e := range entries {
		in, ok := importOps[e.Op.ID]
		if !ok {
			continue
		}
		if !in.Attributes {
			imports[e.Op.ID] = e.PushedBy
		}
		if in.Path != "" && e.PushedBy.UserID != "" && (in.WrittenBy != nil || len(in.Rows) > 0) {
			latest[latestKey(in.Path, e.PushedBy)] = in
		}
	}
	// cause is the import a store write provably carries out.
	cause := func(e admission.Entry) (importedBy, bool) {
		origin, err := projector.OriginOf(e.Op)
		if err != nil || origin.By != "import" {
			return importedBy{}, false
		}
		if origin.Cause == "" {
			// Recorded before imports named their operation: the member
			// stamped on the write, shown with the latest import of the
			// same file they pushed.
			if e.PushedBy.UserID == "" {
				return importedBy{}, false
			}
			by := importedBy{pusher: e.PushedBy}
			if origin.Source != "" {
				by.shown = latest[latestKey(origin.Source, e.PushedBy)]
			}
			return by, true
		}
		pusher, ok := imports[origin.Cause]
		if !ok || !samePusher(e.PushedBy, pusher) {
			return importedBy{}, false
		}
		return importedBy{cause: origin.Cause, pusher: pusher}, true
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if pendingConcepts == 0 && len(pendingVoice) == 0 {
			break
		}
		switch e.Op.Kind {
		case projector.KindTerms:
			if pendingConcepts == 0 {
				continue
			}
			change, err := projector.TermsChangeOf(ctx, reader, e.Op)
			if err != nil {
				// A write the log cannot read may have created any item, so
				// no later write can be shown to be first.
				return byConcept, byVoice
			}
			by, ok := cause(e)
			for _, c := range change.PutConcepts {
				if !concepts[c.ID] || seen[c.ID] {
					continue
				}
				seen[c.ID] = true
				pendingConcepts--
				if ok {
					byConcept[c.ID] = by
				}
			}
		case projector.KindVoice:
			if len(pendingVoice) == 0 {
				continue
			}
			change, err := projector.VoiceChangeOf(ctx, reader, e.Op)
			if err != nil {
				return byConcept, byVoice
			}
			by, ok := cause(e)
			for i := range pendingVoice {
				if !putsPattern(change.Put, voice[i]) {
					continue
				}
				delete(pendingVoice, i)
				if ok {
					byVoice[i] = by
				}
			}
		}
	}
	return byConcept, byVoice
}

// deckLog reads the project's log in the order the server accepted it, with
// a reader for the blobs its operations name. ok is false when there is no
// log to read or it cannot be read.
func (s *Server) deckLog(ctx context.Context, src deckSource) ([]admission.Entry, *contextLog, bool) {
	objects, ok := s.contextObjects()
	if !ok || src.project == nil || src.key == "" {
		return nil, nil, false
	}
	entries := src.log
	if entries == nil {
		var err error
		if entries, err = admission.ReadProjectLog(ctx, objects, src.project.ID, src.key); err != nil {
			slog.WarnContext(ctx, "context deck: read the log", "project", src.project.ID, "error", err)
			return nil, nil, false
		}
	}
	return entries, &contextLog{objects: objects, cache: s.contextLogs.project(src.project.ID), project: src.project.ID}, true
}

// scanWork names the members who requested the scan as directing a scan
// candidate card (scanConcept), when the log shows the scan alone wrote its
// concept (admission.ScanWork). Under block, the member who asked for a scan
// then reviews its candidates as their own work, and another person keeps
// them. The concept's properties alone direct nothing, because a client can
// write them. A card left with no director stays undirected, and a log that
// cannot be read directs nothing.
func (s *Server) scanWork(ctx context.Context, src deckSource, cards []contextDeckCard) {
	claimed := map[string]bool{}
	for _, c := range cards {
		if c.scanConcept != "" {
			claimed[c.scanConcept] = true
		}
	}
	if len(claimed) == 0 {
		return
	}
	entries, reader, ok := s.deckLog(ctx, src)
	if !ok {
		return
	}
	scan, _, err := admission.ScanWork(ctx, reader, entries, claimed)
	if err != nil {
		slog.WarnContext(ctx, "context deck: read the scan's writes", "error", err)
		return
	}
	for i := range cards {
		if id := cards[i].scanConcept; id != "" && scan[id] {
			cards[i].Author.directedBy = directors(append(cards[i].Author.directedBy, cards[i].scanRequesters...)...)
			s.verifyRule(ctx, src, &cards[i])
		}
	}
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
