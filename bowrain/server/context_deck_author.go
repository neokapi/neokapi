package server

import (
	"slices"

	"github.com/neokapi/neokapi/core/contextop"
)

// Who wrote an item an import brought in.
//
// The stores record no writer for a concept or a voice rule a push created.
// The import operation names the member or tool that pushed it, and the agent
// the file's git history names (ImportSource, gitauthor). When it names an
// agent, the agent wrote the item for the member who pushed it; otherwise the
// import's actor wrote it.
//
// The commit's author address never names a member: git takes any address,
// so a pusher could otherwise credit their own work to a colleague and keep
// it as a peer.

// unnamed reports an author no record names: neither a member nor a name.
func (a contextDeckAuthor) unnamed() bool {
	return (a.Kind == "" || a.Kind == string(contextop.ActorPerson)) && a.Name == "" && a.userID == "" && a.Host == ""
}

// writtenAuthor is who wrote the item keys name, of those the import origin
// brought in. It returns an author no record names when origin is nil or is
// no import: a whole-profile write names who wrote the rules it added, and
// voiceRuleCards reads those from the ledger already.
func writtenAuthor(origin *contextDeckOrigin, keys []string) contextDeckAuthor {
	if origin == nil || origin.Kind != originKindImport {
		return contextDeckAuthor{Kind: string(contextop.ActorPerson)}
	}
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
		OnBehalfOf: forName, AgentAuthored: true, directedBy: importer.userID,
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

// conceptOriginFor is the import whose file carried the concept: the latest
// import whose authorship names one of its terms, or else the terms import
// the card shows as its origin. A concept a voice file's word rules brought
// in is found in that file's import.
func conceptOriginFor(origins []*contextDeckOrigin, card contextDeckCard) *contextDeckOrigin {
	keys := conceptKeys(card)
	for _, o := range slices.Backward(origins) {
		if o.imported != nil && o.imported.HoldsRow(keys...) {
			return o
		}
	}
	return card.Origin
}
