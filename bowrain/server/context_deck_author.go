package server

import (
	"context"
	"log/slog"
	"slices"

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
	return (a.Kind == "" || a.Kind == string(contextop.ActorPerson)) && a.Name == "" && a.userID == "" && a.Host == ""
}

// judged is the author a card is judged by: the importer behind an agent
// claim, or the author itself.
func (a contextDeckAuthor) judged() contextDeckAuthor {
	if a.importer != nil {
		return *a.importer
	}
	return a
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
	if importer.Kind != string(contextop.ActorPerson) {
		forName = importer.OnBehalfOf
	}
	return contextDeckAuthor{
		Kind: string(contextop.ActorAgent), Name: claim.Agent, Session: claim.Session,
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
		Kind: string(contextop.ActorTool), Name: p.Tool, OnBehalfOf: member.Name,
		AgentAuthored: true, directedBy: directors(p.UserID),
	}
}

// importedBy is the import that provably created an item, and who the
// server stamped on its push.
type importedBy struct {
	cause  string
	pusher platstore.Pusher
}

// credit gives a card the import that created it, shown under the member
// the server stamped on the import's push.
func (s *Server) credit(ctx context.Context, origins []*contextDeckOrigin, by importedBy, keys []string, names map[string]string) (*contextDeckOrigin, contextDeckAuthor, bool) {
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
	importOps := map[string]bool{}
	for _, r := range src.records {
		if r.Kind == contextop.KindImport && r.Import != nil {
			importOps[r.ID] = true
		}
	}
	for _, e := range entries {
		if importOps[e.Op.ID] {
			imports[e.Op.ID] = e.PushedBy
		}
	}
	// cause is the import a store write provably carries out.
	cause := func(e admission.Entry) (importedBy, bool) {
		origin, err := projector.OriginOf(e.Op)
		if err != nil || origin.By != "import" {
			return importedBy{}, false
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

// scanWork marks a scan candidate card (scanConcept) as the scan's own
// work, which no member directed, when the log holds a system write that put
// its concept (admission.SystemWrite, a scan filing) and no other write that
// put it. The concept's proposer property alone marks nothing: a client can
// write it. A log that cannot be read marks nothing.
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
	bySystem, byOther := map[string]bool{}, map[string]bool{}
	for _, e := range entries {
		if e.Op.Kind != projector.KindTerms {
			continue
		}
		change, err := projector.TermsChangeOf(ctx, reader, e.Op)
		if err != nil {
			return
		}
		system := admission.SystemWrite(e)
		for _, c := range change.PutConcepts {
			if !claimed[c.ID] {
				continue
			}
			if system {
				bySystem[c.ID] = true
			} else {
				byOther[c.ID] = true
			}
		}
	}
	for i := range cards {
		if id := cards[i].scanConcept; id != "" && bySystem[id] && !byOther[id] {
			cards[i].Author.system = true
		}
	}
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
