package server

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/knowledge"
)

// changeSetProposerAdapter lets the MCP terms tools propose a governed concept
// through the path the server's direct creation paths use.
type changeSetProposerAdapter struct{ s *Server }

// ProposeConcept proposes concept in a change-set of its own, in the workspace
// with the id.
func (a *changeSetProposerAdapter) ProposeConcept(ctx context.Context, workspaceID, actor string, concept termtypes.Concept) (string, error) {
	address, err := a.s.addressOf(ctx, workspaceID)
	if err != nil {
		return "", err
	}
	op, err := conceptCreateOp(concept)
	if err != nil {
		return "", err
	}
	name := concept.ID
	if len(concept.Terms) > 0 {
		name = concept.Terms[0].Text
	}
	cs, err := a.s.proposeGovernedChange(ctx, address, workspaceID, actor, fmt.Sprintf("Add %q as do-not-translate", name), []knowledge.ChangeSetOp{op})
	if err != nil {
		return "", err
	}
	return cs.ID, nil
}
