package store

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"
)

// The state of a project's streams (#4398, stage 6): what the needs-work set,
// the stream's lease and its views say about each stream now. The apps read
// it in place of the run rows.

// StreamState is a stream's work, lease and languages now.
type StreamState struct {
	ProjectID string
	Stream    string
	// NeedsWork counts the rows owed and not held; Unread counts those no
	// derive has read yet. A project that starts no run by itself keeps no
	// first import back, so the files of one count here.
	NeedsWork int
	Unread    int
	// Held counts the held rows by hold reason.
	Held map[string]int
	// NeedsPerson counts the rows left to a person.
	NeedsPerson int
	// Leased reports that a server works the stream now.
	Leased bool
	// LastActiveAt is when a server last took or gave up the stream.
	LastActiveAt time.Time
	// Languages is each target language's state when the stream last went
	// quiet (LanguagePassed or LanguageBehind).
	Languages map[string]string
	// LatestRun is the stream's newest view, nil when it has none.
	LatestRun *ConvergenceRun
}

// HeldCount counts the held rows, for any reason.
func (st StreamState) HeldCount() int {
	n := 0
	for _, c := range st.Held {
		n += c
	}
	return n
}

// HoldReasons returns the reasons the stream holds work for, sorted.
func (st StreamState) HoldReasons() []string {
	return slices.Sorted(maps.Keys(st.Held))
}

// Running reports that the stream is being worked: a server holds its lease,
// or its newest view is still running.
func (st StreamState) Running() bool {
	return st.Leased || (st.LatestRun != nil && st.LatestRun.State == ConvergenceRunRunning)
}

// StreamStates returns the state of each stream of the project the
// reconciler knows: the streams with needs-work rows, a lease record or a
// view, sorted with main first.
func (s *ConvergenceRunStore) StreamStates(ctx context.Context, projectID string, now time.Time) ([]*StreamState, error) {
	byStream := map[string]*StreamState{}
	get := func(stream string) *StreamState {
		stream = RunStream(stream)
		st := byStream[stream]
		if st == nil {
			st = &StreamState{ProjectID: projectID, Stream: stream}
			byStream[stream] = st
		}
		return st
	}

	var manual bool
	if err := s.db.QueryRowContext(ctx, `SELECT `+manualProject, projectID).Scan(&manual); err != nil {
		return nil, fmt.Errorf("stream states: %w", err)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT stream, state, hold_reason, COUNT(*),
			SUM(CASE WHEN generation > read_generation THEN 1 ELSE 0 END)
		 FROM convergence_work WHERE project_id = $1
		 GROUP BY stream, state, hold_reason`, projectID)
	if err != nil {
		return nil, fmt.Errorf("stream states: %w", err)
	}
	for rows.Next() {
		var stream, state, reason string
		var n, unread int
		if err := rows.Scan(&stream, &state, &reason, &n, &unread); err != nil {
			rows.Close()
			return nil, fmt.Errorf("stream states: %w", err)
		}
		st := get(stream)
		if manual && reason == FirstImportHold {
			state = WorkNeedsWork
		}
		switch state {
		case WorkHeld:
			if st.Held == nil {
				st.Held = map[string]int{}
			}
			st.Held[reason] += n
		case WorkNeedsPerson:
			st.NeedsPerson += n
		default:
			st.NeedsWork += n
			st.Unread += unread
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("stream states: %w", err)
	}
	rows.Close()

	rows, err = s.db.QueryContext(ctx,
		`SELECT stream, lease_owner, lease_until, last_active_at, languages
		 FROM convergence_streams WHERE project_id = $1`, projectID)
	if err != nil {
		return nil, fmt.Errorf("stream states: %w", err)
	}
	for rows.Next() {
		var stream, owner, until, active, languages string
		if err := rows.Scan(&stream, &owner, &until, &active, &languages); err != nil {
			rows.Close()
			return nil, fmt.Errorf("stream states: %w", err)
		}
		st := get(stream)
		st.Leased = owner != "" && until >= stampText(now)
		if active != "" {
			if st.LastActiveAt, err = time.Parse(stampLayout, active); err != nil {
				rows.Close()
				return nil, fmt.Errorf("stream states of project %s, stream %s: parse last_active_at: %w", projectID, stream, err)
			}
		}
		if languages != "" {
			if err := json.Unmarshal([]byte(languages), &st.Languages); err != nil {
				rows.Close()
				return nil, fmt.Errorf("stream states: %w", err)
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("stream states: %w", err)
	}
	rows.Close()

	rows, err = s.db.QueryContext(ctx,
		`SELECT DISTINCT CASE WHEN stream = '' THEN 'main' ELSE stream END
		 FROM convergence_runs WHERE project_id = $1`, projectID)
	if err != nil {
		return nil, fmt.Errorf("stream states: %w", err)
	}
	for rows.Next() {
		var stream string
		if err := rows.Scan(&stream); err != nil {
			rows.Close()
			return nil, fmt.Errorf("stream states: %w", err)
		}
		get(stream)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("stream states: %w", err)
	}
	rows.Close()

	out := make([]*StreamState, 0, len(byStream))
	for _, st := range byStream {
		views, err := s.ListStreamRuns(ctx, projectID, st.Stream, 1)
		if err != nil {
			return nil, err
		}
		if len(views) > 0 {
			st.LatestRun = views[0]
		}
		out = append(out, st)
	}
	slices.SortFunc(out, func(a, b *StreamState) int {
		am, bm := a.Stream == "main", b.Stream == "main"
		switch {
		case am && !bm:
			return -1
		case bm && !am:
			return 1
		}
		if a.Stream < b.Stream {
			return -1
		}
		if a.Stream > b.Stream {
			return 1
		}
		return 0
	})
	return out, nil
}

// StreamStateOf returns the state of one stream of the project. A stream the
// reconciler has never touched has an empty state: nothing owed, no view.
func (s *ConvergenceRunStore) StreamStateOf(ctx context.Context, projectID, stream string, now time.Time) (*StreamState, error) {
	stream = RunStream(stream)
	all, err := s.StreamStates(ctx, projectID, now)
	if err != nil {
		return nil, err
	}
	for _, st := range all {
		if st.Stream == stream {
			return st, nil
		}
	}
	return &StreamState{ProjectID: projectID, Stream: stream}, nil
}

// ListStreamRuns returns the views of the project's stream, newest first.
// limit <= 0 uses 20.
func (s *ConvergenceRunStore) ListStreamRuns(ctx context.Context, projectID, stream string, limit int) ([]*ConvergenceRun, error) {
	if limit <= 0 {
		limit = 20
	}
	stream = RunStream(stream)
	// A view stored with no stream is a view of main.
	legacy := stream
	if stream == "main" {
		legacy = ""
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, stream, trigger, state, passes, standing, failing_checks, error, stall_reason, current_stage, current_locale, last_activity, blocked_on_source, created_at, finished_at, locales
		 FROM convergence_runs WHERE project_id = $1 AND (stream = $2 OR stream = $3)
		 ORDER BY created_at DESC LIMIT $4`, projectID, stream, legacy, limit)
	if err != nil {
		return nil, fmt.Errorf("list stream runs: %w", err)
	}
	defer rows.Close()
	var out []*ConvergenceRun
	for rows.Next() {
		r, err := scanConvergenceRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
