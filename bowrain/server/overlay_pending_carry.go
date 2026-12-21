package server

import (
	"context"
	"log/slog"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
)

// Pending carries are judged again when main's convergence goes quiet, which
// is when content memory has recycled what main's push brought, and on an
// hourly sweep, which also drops the records that have expired
// (overlay_promote.go).
const (
	pendingCarryGroup = "overlay-pending-carry"
	// pendingCarryBatch bounds the records one pass reads for a project, and
	// the projects one sweep visits. A pass that leaves records behind is
	// followed by the next.
	pendingCarryBatch = 500
	pendingCarryEvery = time.Hour
	// pendingCarryLease is how long a pass holds its claim on records. A
	// pass that stops midway leaves them to the first pass after it.
	pendingCarryLease = 5 * time.Minute
)

// subscribePendingCarries judges a project's pending carries each time
// main's convergence goes quiet.
func (s *Server) subscribePendingCarries() {
	if s.EventBus == nil {
		return
	}
	if _, ok := platstore.PendingCarries(s.ContentStore); !ok {
		return
	}
	s.EventBus.SubscribeGroup(pendingCarryGroup, s.handlePendingCarryEvent)
}

// handlePendingCarryEvent judges the project's pending carries once main's
// activity is summarized.
func (s *Server) handlePendingCarryEvent(ev platev.Event) error {
	if ev.Type != platev.EventConvergenceActivitySummarized || ev.ProjectID == "" || ev.Data["stream"] != mainStream {
		return nil
	}
	s.carryPending(context.Background(), ev.ProjectID)
	return nil
}

// carryPending judges up to pendingCarryBatch of a project's pending carries
// against main, writes what main takes, and deletes the records main took or
// refused. The records are claimed for the pass, so a concurrent pass, here
// or on another server, judges other records or none, and only the rows the
// pass claimed are deleted or released: a record held again meanwhile stays
// for the next pass. A failure is logged and the records wait for the next
// pass, at the latest once their claim lapses.
func (s *Server) carryPending(ctx context.Context, projectID string) (carried, dropped, waiting int) {
	pc, ok := platstore.PendingCarries(s.ContentStore)
	if !ok {
		return 0, 0, 0
	}
	records, err := pc.ClaimPendingCarries(ctx, projectID, pendingCarryBatch, pendingCarryLease)
	if err != nil || len(records) == 0 {
		if err != nil {
			slog.WarnContext(ctx, "overlay: claiming pending carries failed", "project", projectID, "error", err)
		}
		return 0, 0, 0
	}
	release := func() {
		if err := pc.ReleasePendingCarries(ctx, records); err != nil {
			slog.WarnContext(ctx, "overlay: releasing pending carries failed", "project", projectID, "error", err)
		}
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil || proj == nil {
		slog.WarnContext(ctx, "overlay: the project of pending carries could not be read", "project", projectID, "error", err)
		release()
		return 0, 0, len(records)
	}
	list := make([]heldDecision, 0, len(records))
	byKey := make(map[platstore.DecisionKey]platstore.PendingCarry, len(records))
	for _, r := range records {
		list = append(list, heldFromPending(r))
		byKey[r.Key()] = r
	}
	out, err := s.carryOntoMain(ctx, proj, list, func(ctx context.Context) (map[platstore.DecisionKey]bool, error) {
		still, err := pc.StandingPendingCarries(ctx, records)
		if err != nil {
			return nil, err
		}
		stands := make(map[platstore.DecisionKey]bool, len(still))
		for _, r := range still {
			stands[r.Key()] = true
		}
		return stands, nil
	})
	if err != nil {
		slog.WarnContext(ctx, "overlay: carrying pending decisions onto main failed", "project", projectID, "error", err)
		release()
		return 0, 0, len(records)
	}
	settled := make([]platstore.PendingCarry, 0, len(out.settled))
	for _, k := range out.settled {
		settled = append(settled, byKey[k])
	}
	if err := pc.SettlePendingCarries(ctx, settled); err != nil {
		slog.WarnContext(ctx, "overlay: deleting settled pending carries failed", "project", projectID, "error", err)
	}
	unsettled := make([]platstore.PendingCarry, 0, len(out.waiting))
	for _, h := range out.waiting {
		unsettled = append(unsettled, byKey[h.key()])
	}
	if err := pc.ReleasePendingCarries(ctx, unsettled); err != nil {
		slog.WarnContext(ctx, "overlay: releasing waiting pending carries failed", "project", projectID, "error", err)
	}
	if out.carried > 0 || out.dropped > 0 {
		slog.InfoContext(ctx, "overlay: carried pending decisions onto main",
			"project", projectID, "decisions", out.carried, "dropped", out.dropped, "waiting", len(out.waiting))
	}
	return out.carried, out.dropped, len(out.waiting)
}

// sweepPendingCarries drops the pending carries held longer than
// platstore.PendingCarryExpiry, logging each, and judges the rest.
func (s *Server) sweepPendingCarries(ctx context.Context) {
	pc, ok := platstore.PendingCarries(s.ContentStore)
	if !ok {
		return
	}
	for {
		expired, err := pc.ExpirePendingCarries(ctx, platstore.PendingCarryExpiry, pendingCarryBatch)
		if err != nil {
			slog.WarnContext(ctx, "overlay: expiring pending carries failed", "error", err)
			break
		}
		for _, r := range expired {
			slog.InfoContext(ctx, "overlay: a decision was not carried onto main",
				"project", r.ProjectID, "stream", r.Overlay, "item", r.ItemName, "unit", r.Unit,
				"variant", r.Variant, "reason", "main did not hold the content before the pending carry expired",
				"held_at", r.HeldAt)
		}
		if len(expired) < pendingCarryBatch || ctx.Err() != nil {
			break
		}
	}
	projects, err := pc.PendingCarryProjects(ctx, pendingCarryBatch)
	if err != nil {
		slog.WarnContext(ctx, "overlay: listing projects with pending carries failed", "error", err)
		return
	}
	for _, id := range projects {
		s.carryPending(ctx, id)
	}
}

// startPendingCarrySweep sweeps once at start and then every
// pendingCarryEvery until the server closes.
func (s *Server) startPendingCarrySweep() {
	if _, ok := platstore.PendingCarries(s.ContentStore); !ok {
		return
	}
	done := make(chan struct{})
	s.pendingCarryStop = done
	sweep := func() {
		ctx := context.Background()
		_ = observe.Contain(ctx, "pending carry sweep", func() error {
			s.sweepPendingCarries(ctx)
			return nil
		})
	}
	go func() {
		sweep()
		ticker := time.NewTicker(pendingCarryEvery)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				sweep()
			}
		}
	}()
}
