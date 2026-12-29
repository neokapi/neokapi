package server

import (
	"context"
	"database/sql"
	"log/slog"
	"slices"
	"sync"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
)

const (
	// deckSortInterval is how often the sorter looks at every deck. Facts
	// expire after one to one and a half days (reviewDeckFresh), so a sweep
	// also renews the few that came due since the last.
	deckSortInterval = 5 * time.Minute
	// deckSortSlack is how much sooner than deckSortInterval a timed sweep
	// may follow another task's, so tickers of tasks started a few seconds
	// apart do not each skip the other's turn.
	deckSortSlack = 30 * time.Second
	// deckSortSettle is how long the sorter waits after a push or a run
	// before it sweeps, so a burst of events is one sweep.
	deckSortSettle = 20 * time.Second
	// deckSortTimeout bounds one sweep; what is left waits for the next.
	deckSortTimeout = 10 * time.Minute
	// deckSortLockKey names the advisory lock that lets one server instance
	// sweep at a time.
	deckSortLockKey = "bowrain_deck_sorter"
)

// deckSorter sorts every project's review deck in the background: it
// classifies each translation waiting for review into the deck's groups, as
// a deck request does for the part it reaches, so the counts a reviewer
// sees settle without anyone opening the deck. It sweeps on a timer and
// shortly after a push or after a stream that drafted goes quiet. Deck requests still
// classify what the sorter has not reached.
//
// Every server task runs a sorter, and between them they sweep once: the
// advisory lock keeps two sweeps from overlapping, and the review_deck_sorter
// row keeps a task from repeating a sweep another task has just made. A
// timed sweep runs when no task finished one within deckSortInterval, and a
// sweep after an event runs when no task started one since the event.
type deckSorter struct {
	s    *Server
	db   *sql.DB
	kick chan struct{}
	stop chan struct{}
	done chan struct{}
	subs []*platev.Subscription
	once sync.Once
}

// startDeckSorter starts the sorter over the server's PostgreSQL database.
func (s *Server) startDeckSorter(db *sql.DB) *deckSorter {
	d := &deckSorter{
		s:    s,
		db:   db,
		kick: make(chan struct{}, 1),
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	if s.EventBus != nil {
		for _, t := range []platev.EventType{platev.EventPushCompleted, platev.EventItemsRetired, platev.EventWorkDrafted} {
			d.subs = append(d.subs, s.EventBus.Subscribe(t, func(platev.Event) { d.nudge() }))
		}
	}
	go d.loop()
	return d
}

// nudge asks for a sweep after deckSortSettle.
func (d *deckSorter) nudge() {
	select {
	case d.kick <- struct{}{}:
	default:
	}
}

func (d *deckSorter) loop() {
	defer close(d.done)
	ticker := time.NewTicker(deckSortInterval)
	defer ticker.Stop()
	var settle <-chan time.Time
	var kicked time.Time
	// The first sweep waits for the server to settle after start, and runs
	// only when no other task swept within the interval.
	first := time.After(deckSortSettle)
	for {
		select {
		case <-d.stop:
			return
		case <-first:
			first = nil
			d.sweepContained(time.Time{})
		case <-ticker.C:
			d.sweepContained(time.Time{})
		case <-d.kick:
			if settle == nil {
				kicked = time.Now()
				settle = time.After(deckSortSettle)
			}
		case <-settle:
			settle = nil
			d.sweepContained(kicked)
		}
	}
}

// sweepContained is one sweep, whose panic is reported and ends only that
// sweep.
func (d *deckSorter) sweepContained(kicked time.Time) {
	_ = observe.Contain(context.Background(), "deck sort sweep", func() error {
		d.sweep(kicked)
		return nil
	})
}

// Close stops the sorter and waits for a running sweep to stop.
func (d *deckSorter) Close() {
	d.once.Do(func() {
		if d.s.EventBus != nil {
			for _, sub := range d.subs {
				d.s.EventBus.Unsubscribe(sub)
			}
		}
		close(d.stop)
		<-d.done
	})
}

// sweep classifies every unclassified translation of every project's
// languages, under the advisory lock so one instance sweeps at a time.
// kicked is when the event that asked for the sweep arrived, zero for a
// timed sweep; deckSweepDue says whether another task already made it.
func (d *deckSorter) sweep(kicked time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), deckSortTimeout)
	defer cancel()
	go func() {
		select {
		case <-d.stop:
			cancel()
		case <-ctx.Done():
		}
	}()

	conn, err := d.db.Conn(ctx)
	if err != nil {
		slog.Warn("deck sorter: no database connection", "error", err)
		return
	}
	defer conn.Close()
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, deckSortLockKey).Scan(&locked); err != nil || !locked {
		return
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, deckSortLockKey)
	}()

	due, err := deckSweepDue(ctx, conn, kicked)
	if err != nil {
		slog.Warn("deck sorter: read the last sweep", "error", err)
		return
	}
	if !due {
		return
	}

	// One transaction for each sweep. It holds a count, and no id or name.
	sweepCtx, end := observe.Transaction(ctx, "background.task", "deck sorter")
	sorted, err := d.s.sortDecks(sweepCtx)
	observe.CountOnTransaction(sweepCtx, "sorted", sorted)
	end(err)
	if err != nil && ctx.Err() == nil {
		slog.Warn("deck sorter: sweep failed", "sorted", sorted, "error", err)
		return
	}
	// A sweep cut short by its timeout still counts as made: what it left
	// waits for the next one, as it would on this task.
	if _, err := conn.ExecContext(context.WithoutCancel(ctx),
		`UPDATE review_deck_sorter SET finished_at = NOW() WHERE id = 1`); err != nil {
		slog.Warn("deck sorter: record the sweep", "error", err)
	}
	if sorted > 0 {
		slog.Info("deck sorter: sorted translations", "count", sorted)
	}
}

// sqlExecer is what deckSweepDue writes its claim through: the sweep's
// connection, or a transaction a test rolls back.
type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// deckSweepDue claims a sweep for this task and reports whether it should
// run. A timed sweep (kicked zero) is due when no task finished one within
// deckSortInterval less deckSortSlack. A sweep after an event is due when no
// task started one since the event arrived. Both are compared on the
// database's clock: the event's age is measured on this task's monotonic
// clock and handed over as an interval, never as a wall time. The caller
// holds the advisory lock, so the read and the claim do not race.
func deckSweepDue(ctx context.Context, conn sqlExecer, kicked time.Time) (bool, error) {
	cond := `finished_at IS NULL OR finished_at < NOW() - make_interval(secs => $1)`
	arg := (deckSortInterval - deckSortSlack).Seconds()
	if !kicked.IsZero() {
		cond = `started_at IS NULL OR started_at < NOW() - make_interval(secs => $1)`
		arg = time.Since(kicked).Seconds()
	}
	res, err := conn.ExecContext(ctx,
		`UPDATE review_deck_sorter SET started_at = NOW() WHERE id = 1 AND (`+cond+`)`, arg)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// sortDecks classifies what waits unclassified in every language of every
// project that is not archived, and returns how many it classified.
func (s *Server) sortDecks(ctx context.Context) (int, error) {
	if s.ContentStore == nil {
		return 0, nil
	}
	decks, ok := store.ReviewDeckStores(s.ContentStore)
	if !ok {
		return 0, nil
	}
	projects, err := s.ContentStore.ListProjects(ctx)
	if err != nil {
		return 0, err
	}
	policy := s.deckPolicy()
	total := 0
	for _, p := range projects {
		if p.Archived {
			continue
		}
		streams := []string{reviewInboxStream}
		if p.DefaultStream != "" && !slices.Contains(streams, p.DefaultStream) {
			streams = append(streams, p.DefaultStream)
		}
		for _, stream := range streams {
			scope, err := deckScopeOf(ctx, s.ContentStore, p.ID, stream)
			if err != nil {
				return total, err
			}
			for _, loc := range p.TargetLanguages {
				q := store.ReviewDeckQuery{ProjectID: p.ID, Stream: stream, Locale: string(loc), Policy: deckPolicyKey(policy)}
				scope.apply(&q)
				for {
					if err := ctx.Err(); err != nil {
						return total, err
					}
					n, err := s.classifyDeck(ctx, p.WorkspaceID, decks, p, q, policy, deckClassifyBudget)
					total += n
					if err != nil {
						return total, err
					}
					if n < deckClassifyBudget {
						break
					}
				}
			}
		}
	}
	return total, nil
}
