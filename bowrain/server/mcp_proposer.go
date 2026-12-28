package server

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/terms/termtypes"
)

// changeSetProposerAdapter lets the MCP terms tools propose a governed concept
// through the path the server's direct creation paths use.
type changeSetProposerAdapter struct{ s *Server }

// ProposeConcept proposes concept in a change-set of its own, in the workspace
// with the id, and returns the one in review when there is one (proposeConcept).
func (a *changeSetProposerAdapter) ProposeConcept(ctx context.Context, workspaceID, actor string, concept termtypes.Concept) (string, error) {
	address, err := a.s.addressOf(ctx, workspaceID)
	if err != nil {
		return "", err
	}
	name := concept.ID
	if len(concept.Terms) > 0 {
		name = concept.Terms[0].Text
	}
	changeSet, _, err := a.s.proposeConcept(ctx, address, workspaceID, actor, fmt.Sprintf("Add %q as do-not-translate", name), concept)
	return changeSet, err
}
