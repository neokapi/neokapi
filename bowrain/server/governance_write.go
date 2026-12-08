package server

import (
	"context"
	"errors"
	"fmt"
	"slices"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/governlog"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// materializeGovernance brings a project's governance document and recipe
// settings to the head of its governance writes (governlog.Materialize), in
// one transaction of its own, when ops hold a governance write admission has
// appended. A push commit does the same on the push's transaction in the
// worker; this is the direct context objects route's. It publishes the audit
// record of what changed once the transaction commits, attributed to actor.
func (s *Server) materializeGovernance(ctx context.Context, projectID, workspaceID, actor string, key workspace.ProjectKey, ops []workspace.Op) error {
	if key == "" || !slices.ContainsFunc(ops, func(op workspace.Op) bool { return op.Kind == projector.KindGovernance }) {
		return nil
	}
	applier, ok := s.ContentStore.(platstore.PushApplyStore)
	if !ok {
		// A store that applies no push keeps no governance document either,
		// so there is nothing to project.
		return nil
	}
	var res governlog.Result
	err := applier.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		w, ok := tx.(platstore.GovernanceWriter)
		if !ok {
			return errors.New("this content store keeps no governance document")
		}
		var err error
		res, err = governlog.Materialize(ctx, tx.ContextTx(), w, projectID, key)
		return err
	})
	if err != nil {
		return fmt.Errorf("write the governance of project %s: %w", projectID, err)
	}
	if s.EventBus != nil {
		for _, ev := range governlog.Events("context-objects", projectID, workspaceID, actor, res) {
			s.EventBus.Publish(ev)
		}
	}
	return nil
}
