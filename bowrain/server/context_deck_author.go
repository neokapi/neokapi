package server

import (
	"context"
	"strings"

	"github.com/neokapi/neokapi/core/contextop"
)

// Who wrote an item an import brought in.
//
// A concept or a voice rule that arrived with an import has no author in its
// store: the terms store records no writer for a concept a push created, and
// a voice profile records none for its rules. The import operation does. Its
// actor is the person who imported, read as the member who pushed it (or the
// tool, for the member who issued the tool's token), and since kapi reads
// the file's git history at import, it also carries who wrote the file:
// the commit's author, and the AI agent its trailers name (ImportSource,
// gitauthor).
//
// writtenAuthor turns that into the card's author:
//
//   - The history names an agent: the agent wrote the item, for the commit's
//     author when that address is a member of the workspace, and for the
//     member who pushed the import otherwise.
//   - The history names a person alone: that member, when the address is one;
//     otherwise, or when a tool pushed the import, the import's actor.
//   - No history: the import's actor.
//
// The rules a card is judged by stay as they are (judge): an agent's work is
// kept by a person, as agent_authored; a person's own work needs another.

// unnamed reports an author no record names: neither a member nor a name.
func (a contextDeckAuthor) unnamed() bool {
	return (a.Kind == "" || a.Kind == string(contextop.ActorPerson)) && a.Name == "" && a.userID == "" && a.Host == ""
}

// writtenAuthor is who wrote the item keys name, of those the import origin
// brought in. It returns an author no record names when origin is nil or is
// no import: a whole-profile write names who wrote the rules it added, and
// voiceRuleCards reads those from the ledger already.
func (s *Server) writtenAuthor(ctx context.Context, wsID string, origin *contextDeckOrigin, keys []string, names map[string]string) contextDeckAuthor {
	if origin == nil || origin.Kind != originKindImport {
		return contextDeckAuthor{Kind: string(contextop.ActorPerson)}
	}
	importer := origin.Author
	if origin.imported == nil {
		return importer
	}
	claim, ok := origin.imported.AuthorshipOf(keys...)
	if !ok {
		return importer
	}
	memberID, memberName := s.memberByEmail(ctx, wsID, claim.Email, names)
	if claim.Agent != "" {
		forName := memberName
		if forName == "" {
			// The member the agent ran for is the one who pushed what it
			// wrote: the importer, or the member a tool ran for.
			forName = importer.Name
			if importer.Kind != string(contextop.ActorPerson) {
				forName = importer.OnBehalfOf
			}
		}
		return contextDeckAuthor{
			Kind: string(contextop.ActorAgent), Name: claim.Agent, Session: claim.Session,
			OnBehalfOf: forName, AgentAuthored: true,
		}
	}
	// A person wrote it alone. A tool's push stays the tool's: the history
	// it carries does not make its work a person's.
	if importer.AgentAuthored || memberID == "" {
		return importer
	}
	return contextDeckAuthor{Kind: string(contextop.ActorPerson), Name: memberName, userID: memberID}
}

// memberByEmail is the member of the workspace whose account address is
// email, with the name they are shown by, or empty strings when none is.
// names caches the shown names of one deal.
func (s *Server) memberByEmail(ctx context.Context, wsID, email string, names map[string]string) (string, string) {
	email = strings.TrimSpace(email)
	if s.AuthStore == nil || wsID == "" || email == "" || !strings.Contains(email, "@") {
		return "", ""
	}
	u, err := s.AuthStore.GetUserByEmail(ctx, email)
	if err != nil || u == nil {
		return "", ""
	}
	if m, err := s.AuthStore.GetMembership(ctx, wsID, u.ID); err != nil || m == nil {
		return "", ""
	}
	name, _ := s.memberName(ctx, u.ID, names)
	return u.ID, name
}

// conceptKeys are the texts a concept is looked up by in an import's
// authorship: its terms, the project's source language first.
func conceptKeys(card contextDeckCard) []string {
	keys := make([]string, 0, len(card.Terms))
	for _, t := range card.Terms {
		keys = append(keys, t.Text)
	}
	return keys
}

// conceptOriginFor is the import whose file carried the concept: the latest
// import whose authorship names one of its terms, or else the terms import
// the card shows as its origin. A concept a voice file's word rules brought
// in is found in that file's import.
func conceptOriginFor(origins []*contextDeckOrigin, card contextDeckCard) *contextDeckOrigin {
	keys := conceptKeys(card)
	for i := len(origins) - 1; i >= 0; i-- {
		o := origins[i]
		if o.imported != nil && o.imported.HoldsRow(keys...) {
			return o
		}
	}
	return card.Origin
}
