package jobs

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// auditIntentWriter is a push transaction that records audit intents on
// itself (bowrain/auditoutbox), so the trail's intent commits with the push.
type auditIntentWriter interface {
	WriteAuditIntents(ctx context.Context, evs []platev.Event) error
}

// pushCorrelation is a push transaction that names the correlation id its
// change log rows carry.
type pushCorrelation interface {
	CorrelationID() string
}

// stageAudit writes, on the push's transaction, the audit intents of what the
// push decided: the rungs it moved on rows it can name, the source approvals it
// sent for review, and the proposals its source writes lapsed. Once the push
// has committed, emitAudit and emitProposals publish the same events, with the
// ids the outbox rows carry. A rung on a unit the push stored for the first
// time has no row to name until the commit; it is published after the commit
// as before.
//
// Call it after the push's last block write and before the transaction
// commits. A transaction that cannot record intents leaves every event to be
// published after the commit.
func (g *pushGovernor) stageAudit(ctx context.Context, tx platstore.PushApplier, deps *WorkerDeps, projectID, stream string, lapses *platstore.SourceApprovalLapses) error {
	w, ok := tx.(auditIntentWriter)
	if !ok || deps.EventBus == nil {
		return nil
	}
	var evs []platev.Event
	rungs := map[acceptedKey]bool{}
	for _, key := range g.acceptedKeys() {
		a := g.accepted[key]
		if a.blockID == "" {
			continue
		}
		evs = append(evs, g.rungEvent(projectID, stream, a))
		rungs[key] = true
	}
	evs = append(evs, g.proposalEvents(projectID, stream)...)
	evs = append(evs, LapsedSourceApprovalEvents("sync-worker", g.actor, lapses.All())...)
	for i := range evs {
		evs[i] = auditoutbox.Stamp(evs[i])
	}
	if err := w.WriteAuditIntents(ctx, evs); err != nil {
		return fmt.Errorf("record the push's audit trail: %w", err)
	}
	g.staged = evs
	g.stagedRungs = rungs
	return nil
}
