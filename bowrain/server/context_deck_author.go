package server

import (
	"context"
	"log/slog"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Who wrote an item an import brought in.
//
// The stores record no writer for a concept or a voice rule a push created.
// The log does: the store write that first put the item names the import
// that read it as its cause (projector.Origin.Cause). The import is credited
// only when the same member pushed that write and the import. A later import
// credits nobody.
//
// The card is judged by the import's actor, the member who pushed it. The
// agent the file's git history names comes from the client, so it is shown
// and never decides a keep.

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
// created. An agent the history names is shown as the author, for the member
// who pushed the import, and that member is who the card is judged by.
func writtenAuthor(origin *contextDeckOrigin, keys []string) contextDeckAuthor {
	importer := origin.Author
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
// It reads the project's log in id order and stops once every item is found.
// The first write that puts an item created it.
func (s *Server) importCreators(ctx context.Context, src deckSource, concepts map[string]bool, voice []contextDeckCard) (byConcept map[string]string, byVoice map[int]string) {
	byConcept, byVoice = map[string]string{}, map[int]string{}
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
	objects, ok := s.contextObjects()
	if !ok || src.project == nil {
		return byConcept, byVoice
	}
	cache := s.contextLogs.project(src.project.ID)
	_, ops, pushers, err := cache.readPushers(ctx, objects, src.project.ID)
	if err != nil {
		slog.WarnContext(ctx, "context deck: read the log for import authorship", "project", src.project.ID, "error", err)
		return byConcept, byVoice
	}
	reader := &contextLog{objects: objects, cache: cache, project: src.project.ID}
	imports := map[string]bool{}
	for _, r := range src.records {
		if r.Kind == contextop.KindImport && r.Import != nil {
			imports[r.ID] = true
		}
	}
	// cause is the import a store write provably carries out, or "".
	cause := func(op workspace.Op) string {
		origin, err := projector.OriginOf(op)
		if err != nil || origin.By != "import" || !imports[origin.Cause] {
			return ""
		}
		if !samePusher(pushers[op.ID], pushers[origin.Cause]) {
			return ""
		}
		return origin.Cause
	}
	seen := map[string]bool{}
	for _, op := range ops {
		if pendingConcepts == 0 && len(pendingVoice) == 0 {
			break
		}
		switch op.Kind {
		case projector.KindTerms:
			if pendingConcepts == 0 {
				continue
			}
			change, err := projector.TermsChangeOf(ctx, reader, op)
			if err != nil {
				// A write the log cannot read may have created any item, so
				// no later write can be shown to be first.
				return byConcept, byVoice
			}
			by := ""
			for _, c := range change.PutConcepts {
				if !concepts[c.ID] || seen[c.ID] {
					continue
				}
				seen[c.ID] = true
				pendingConcepts--
				if by == "" {
					by = cause(op)
				}
				if by != "" {
					byConcept[c.ID] = by
				}
			}
		case projector.KindVoice:
			if len(pendingVoice) == 0 {
				continue
			}
			change, err := projector.VoiceChangeOf(ctx, reader, op)
			if err != nil {
				return byConcept, byVoice
			}
			by := ""
			for i := range pendingVoice {
				if !putsPattern(change.Put, voice[i]) {
					continue
				}
				delete(pendingVoice, i)
				if by == "" {
					by = cause(op)
				}
				if by != "" {
					byVoice[i] = by
				}
			}
		}
	}
	return byConcept, byVoice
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
