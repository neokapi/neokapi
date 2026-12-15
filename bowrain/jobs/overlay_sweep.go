package jobs

import (
	"context"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
)

// OverlaySweepConfig configures the idle overlay sweep.
type OverlaySweepConfig struct {
	// List reads every overlay, and Delete removes one. Delete goes through
	// the decorated content store, so caches drop the overlay with it.
	List interface {
		ListOverlays(context.Context) ([]*store.Stream, error)
	}
	Delete interface {
		DeleteStream(ctx context.Context, projectID, name string) error
	}
	Interval time.Duration // zero means an hour
	// IdleAfter is how long an overlay is kept after its latest preview;
	// zero means store.OverlayIdleAfter.
	IdleAfter time.Duration
	Now       func() time.Time
}

// OverlayIdleSweeper deletes overlays no preview has touched for
// IdleAfter (#4487). An overlay whose origin closes it (a merged or closed
// pull request) is deleted then; the sweep removes the rest, such as a
// named preview nobody closes or a pull request the server never heard close.
type OverlayIdleSweeper struct {
	cfg  OverlaySweepConfig
	done chan struct{}
}

// NewOverlayIdleSweeper starts the sweep loop; Close stops it.
func NewOverlayIdleSweeper(cfg OverlaySweepConfig) *OverlayIdleSweeper {
	w := newOverlayIdleSweeper(cfg)
	go w.loop()
	return w
}

func newOverlayIdleSweeper(cfg OverlaySweepConfig) *OverlayIdleSweeper {
	if cfg.Interval <= 0 {
		cfg.Interval = time.Hour
	}
	if cfg.IdleAfter <= 0 {
		cfg.IdleAfter = store.OverlayIdleAfter
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &OverlayIdleSweeper{cfg: cfg, done: make(chan struct{})}
}

// Close stops the sweep loop.
func (w *OverlayIdleSweeper) Close() { close(w.done) }

// loop sweeps once at start and then every Interval, so a server redeployed
// more often than Interval still sweeps.
func (w *OverlayIdleSweeper) loop() {
	w.SweepOnce(context.Background())
	ticker := time.NewTicker(w.cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-w.done:
			return
		case <-ticker.C:
			w.SweepOnce(context.Background())
		}
	}
}

// SweepOnce deletes every overlay idle for longer than IdleAfter and returns
// how many it deleted. A failure is logged, and the next sweep tries again.
func (w *OverlayIdleSweeper) SweepOnce(ctx context.Context) int {
	overlays, err := w.cfg.List.ListOverlays(ctx)
	if err != nil {
		slog.WarnContext(ctx, "overlay sweep: listing overlays failed", "error", err)
		return 0
	}
	cutoff := w.cfg.Now().Add(-w.cfg.IdleAfter)
	deleted := 0
	for _, st := range overlays {
		if !st.IsOverlay() || !st.LastPreviewed().Before(cutoff) {
			continue
		}
		if err := w.cfg.Delete.DeleteStream(ctx, st.ProjectID, st.Name); err != nil {
			slog.WarnContext(ctx, "overlay sweep: deleting an idle overlay failed",
				"project", st.ProjectID, "stream", st.Name, "error", err)
			continue
		}
		deleted++
		slog.InfoContext(ctx, "overlay sweep: deleted an idle overlay",
			"project", st.ProjectID, "stream", st.Name, "origin", st.Origin().String(), "last_preview", st.LastPreviewed())
	}
	return deleted
}
