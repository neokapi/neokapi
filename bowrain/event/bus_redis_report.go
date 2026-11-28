package event

import (
	"log/slog"
	"sync"
	"time"
)

// failureReport logs a failure that repeats once per interval, with the count
// since its last line. A dependency that is down fails every call, and a line
// per call hides what else the log holds.
type failureReport struct {
	every time.Duration

	mu   sync.Mutex
	runs map[string]*failureRun
}

// failureRun is one kind of failure while it keeps happening.
type failureRun struct {
	logged   time.Time
	unlogged int
	total    int
}

func newFailureReport(every time.Duration) *failureReport {
	return &failureReport{every: every, runs: make(map[string]*failureRun)}
}

// failed records one failure of kind. The first is logged at once. While the
// failure repeats, one line per interval carries how many there were since the
// line before it.
func (r *failureReport) failed(kind, msg string, err error, attrs ...any) {
	now := time.Now()
	r.mu.Lock()
	run := r.runs[kind]
	if run == nil {
		run = &failureRun{}
		r.runs[kind] = run
	}
	run.total++
	run.unlogged++
	if run.total > 1 && now.Sub(run.logged) < r.every {
		r.mu.Unlock()
		return
	}
	count := run.unlogged
	run.unlogged, run.logged = 0, now
	r.mu.Unlock()

	slog.Warn(msg, append([]any{"error", err, "count", count}, attrs...)...)
}

// cleared ends the run of kind once the call works again, and logs the
// failures no line had counted yet.
func (r *failureReport) cleared(kind, msg string, attrs ...any) {
	r.mu.Lock()
	run := r.runs[kind]
	delete(r.runs, kind)
	r.mu.Unlock()
	if run == nil || run.unlogged == 0 {
		return
	}
	slog.Warn(msg, append([]any{"count", run.unlogged, "recovered", true}, attrs...)...)
}
