package jobs

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/governlog"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// materializeGovernance brings the project's governance document and recipe
// settings to the head of its governance writes (governlog.Materialize), on
// the push's transaction, when the ledger the push carried holds a
// governance write. Admission has already judged each one: a write its
// pusher may not make stands as a suggestion and moves no head. What changed
// is staged in the push's audit trail.
func (g *pushGovernor) materializeGovernance(ctx context.Context, tx store.PushApplier, projectID, workspaceID string, l pushLedger) error {
	if l.empty() {
		return nil
	}
	ctxTx := tx.ContextTx()
	key, err := ctxTx.ContextKey(ctx, projectID)
	if err != nil {
		return fmt.Errorf("read the project's context key: %w", err)
	}
	if key == "" || !carriesGovernance(l, workspace.ProjectKey(key)) {
		return nil
	}
	w, ok := tx.(store.GovernanceWriter)
	if !ok {
		return errors.New("this content store keeps no governance document")
	}
	res, err := governlog.Materialize(ctx, ctxTx, w, projectID, workspace.ProjectKey(key))
	if err != nil {
		return err
	}
	g.governance = append(g.governance, governlog.Events("sync-worker", projectID, workspaceID, g.actor, res)...)
	return nil
}

// carriesGovernance reports whether a pushed ledger holds a governance write.
func carriesGovernance(l pushLedger, key workspace.ProjectKey) bool {
	for _, obj := range l.Objects {
		if !strings.HasPrefix(obj.Name, workspace.RemoteLogDir) {
			continue
		}
		ops, err := workspace.DecodeSegment(obj.Data, key)
		if err != nil {
			continue
		}
		for _, op := range ops {
			if op.Kind == projector.KindGovernance {
				return true
			}
		}
	}
	return false
}
