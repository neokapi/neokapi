package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/neokapi/neokapi/core/id"
)

// The activity of a stream (#4398). Each view of a stream that ends records
// what it did (RecordActivity). When the stream goes quiet, or its oldest
// record is an hour old, the reconciler takes the stream's records
// (TakeActivity) and publishes one set of events for all of them: the work,
// item and language events, and one summary.
//
// A stream is quiet when it has had no record for a while, no running view,
// no lease held and no unread mark (ActivityToSummarize).

// maxActivityItems is the most item names a record, or a summary, keeps for
// one list. The counts beside the list stay exact.
const maxActivityItems = 200

// StreamActivity is what one or more views of a stream did.
type StreamActivity struct {
	// At is when the record was made; Since, for a merged summary, is the
	// earliest record's time.
	At    time.Time `json:"-"`
	Since time.Time `json:"-"`

	// Views counts the views; Failed and Canceled the ones that ended so.
	Views    int `json:"views,omitempty"`
	Failed   int `json:"failed,omitempty"`
	Canceled int `json:"canceled,omitempty"`
	// Passes counts the production passes of the views.
	Passes int `json:"passes,omitempty"`
	// ViaMemory and ViaAI count the targets the views produced from content
	// memory and from the AI service; Tokens the AI tokens their drafts used.
	ViaMemory int `json:"via_memory,omitempty"`
	ViaAI     int `json:"via_ai,omitempty"`
	Tokens    int `json:"tokens,omitempty"`
	// Produced counts the same targets by language.
	Produced map[string]int `json:"produced,omitempty"`
	// BlockedOnSource counts the blocks the views held on unsettled source.
	BlockedOnSource int `json:"blocked_on_source,omitempty"`

	// Drafted names the items the views queued drafts for, by language, and
	// DraftedCount counts the item and language pairs.
	Drafted      map[string][]string `json:"drafted,omitempty"`
	DraftedCount int                 `json:"drafted_count,omitempty"`
	// CheckFailed counts the rows whose recheck failed and became drafts.
	CheckFailed int `json:"check_failed,omitempty"`
	// Held counts the rows a gate held, by hold reason.
	Held map[string]int `json:"held,omitempty"`
	// NeedsPerson counts the rows left to a person when a view ended.
	NeedsPerson int `json:"needs_person,omitempty"`
	// Converged names the items whose rows a view found current, and
	// ConvergedCount counts the item and language pairs. ConvergedAll says a
	// view found the whole stream current.
	Converged      []string `json:"converged,omitempty"`
	ConvergedCount int      `json:"converged_count,omitempty"`
	ConvergedAll   bool     `json:"converged_all,omitempty"`

	// RunID, State and StallReason are the last view's id and outcome.
	RunID       string `json:"run_id,omitempty"`
	State       string `json:"state,omitempty"`
	StallReason string `json:"stall_reason,omitempty"`

	// Deliver asks the next quiet summary to publish main. A view can
	// clear work marks or converge after drafting without marks.
	Deliver bool `json:"deliver,omitempty"`
}

// Empty reports whether the activity records nothing but a delivery owed.
func (a StreamActivity) Empty() bool { return a.Views == 0 }

// DraftedItems returns the items drafted in any language, sorted.
func (a StreamActivity) DraftedItems() []string {
	seen := map[string]bool{}
	for _, items := range a.Drafted {
		for _, it := range items {
			seen[it] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// DraftedLocales returns the languages drafted, sorted.
func (a StreamActivity) DraftedLocales() []string {
	return slices.Sorted(maps.Keys(a.Drafted))
}

// HeldCount counts the rows held, for any reason.
func (a StreamActivity) HeldCount() int {
	n := 0
	for _, c := range a.Held {
		n += c
	}
	return n
}

// MergeActivity folds records, in the order made, into one summary.
func MergeActivity(records []StreamActivity) StreamActivity {
	var out StreamActivity
	drafted := map[string]map[string]bool{}
	converged := map[string]bool{}
	for _, r := range records {
		if out.Since.IsZero() || (!r.At.IsZero() && r.At.Before(out.Since)) {
			out.Since = r.At
		}
		if r.At.After(out.At) {
			out.At = r.At
		}
		out.Views += r.Views
		out.Failed += r.Failed
		out.Canceled += r.Canceled
		out.Passes += r.Passes
		out.ViaMemory += r.ViaMemory
		out.ViaAI += r.ViaAI
		out.Tokens += r.Tokens
		out.BlockedOnSource += r.BlockedOnSource
		out.DraftedCount += r.DraftedCount
		out.CheckFailed += r.CheckFailed
		out.ConvergedCount += r.ConvergedCount
		out.ConvergedAll = out.ConvergedAll || r.ConvergedAll
		out.Deliver = out.Deliver || r.Deliver
		// NeedsPerson is a count of the stream's rows when a view ended, so
		// the last view's count stands.
		if r.Views > 0 {
			out.NeedsPerson = r.NeedsPerson
			out.RunID = r.RunID
			out.State = r.State
			out.StallReason = r.StallReason
		}
		for l, n := range r.Produced {
			if out.Produced == nil {
				out.Produced = map[string]int{}
			}
			out.Produced[l] += n
		}
		for l, items := range r.Drafted {
			if drafted[l] == nil {
				drafted[l] = map[string]bool{}
			}
			for _, it := range items {
				drafted[l][it] = true
			}
		}
		for reason, n := range r.Held {
			if out.Held == nil {
				out.Held = map[string]int{}
			}
			out.Held[reason] += n
		}
		for _, it := range r.Converged {
			converged[it] = true
		}
	}
	for l, items := range drafted {
		if out.Drafted == nil {
			out.Drafted = map[string][]string{}
		}
		out.Drafted[l] = capItems(slices.Sorted(maps.Keys(items)))
	}
	out.Converged = capItems(slices.Sorted(maps.Keys(converged)))
	return out
}

// capItems keeps the first maxActivityItems names.
func capItems(items []string) []string {
	if len(items) > maxActivityItems {
		return items[:maxActivityItems]
	}
	return items
}

// RecordActivity records what a view of the project's stream did.
func (s *ConvergenceRunStore) RecordActivity(ctx context.Context, projectID, stream string, a StreamActivity) error {
	at := a.At
	if at.IsZero() {
		at = time.Now()
	}
	for l, items := range a.Drafted {
		a.Drafted[l] = capItems(items)
	}
	a.Converged = capItems(a.Converged)
	data, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("record activity: %w", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO convergence_activity (id, project_id, stream, at, data) VALUES ($1, $2, $3, $4, $5)`,
		id.New(), projectID, RunStream(stream), stampText(at), string(data)); err != nil {
		return fmt.Errorf("record activity: %w", err)
	}
	return nil
}

// ActivityCandidate is a stream whose activity is due a summary.
type ActivityCandidate struct {
	ProjectID string
	Stream    string
	// Quiet reports the stream went quiet; otherwise its oldest record
	// reached the cap.
	Quiet bool
}

// ActivityToSummarize returns up to limit streams with activity due a
// summary, oldest first: the quiet ones, with no record since quietBefore, no
// running view, no lease held at now and no unread mark, and the ones whose
// oldest record was made before capBefore.
func (s *ConvergenceRunStore) ActivityToSummarize(ctx context.Context, quietBefore, capBefore, now time.Time, limit int) ([]ActivityCandidate, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT c.project_id, c.stream, c.quiet FROM (
			SELECT a.project_id, a.stream, MIN(a.at) AS since,
				CASE WHEN MAX(a.at) <= $1
				  AND NOT EXISTS (SELECT 1 FROM convergence_runs r
				                  WHERE r.project_id = a.project_id AND r.state = $3
				                    AND (CASE WHEN r.stream = '' THEN 'main' ELSE r.stream END) = a.stream)
				  AND NOT EXISTS (SELECT 1 FROM convergence_work w JOIN projects p ON p.id = w.project_id
				                  WHERE w.project_id = a.project_id AND w.stream = a.stream
				                    AND w.generation > w.read_generation AND w.state = $4
				                    AND p.converge_policy <> 'manual')
				  AND NOT EXISTS (SELECT 1 FROM convergence_streams l
				                  WHERE l.project_id = a.project_id AND l.stream = a.stream
				                    AND l.lease_owner <> '' AND l.lease_until >= $5)
				THEN 1 ELSE 0 END AS quiet
			FROM convergence_activity a
			GROUP BY a.project_id, a.stream
		 ) c
		 WHERE c.quiet = 1 OR c.since <= $2
		 ORDER BY c.since, c.project_id, c.stream
		 LIMIT $6`,
		stampText(quietBefore), stampText(capBefore), ConvergenceRunRunning, WorkNeedsWork, stampText(now), limit)
	if err != nil {
		return nil, fmt.Errorf("activity to summarize: %w", err)
	}
	defer rows.Close()
	var out []ActivityCandidate
	for rows.Next() {
		var c ActivityCandidate
		var quiet int
		if err := rows.Scan(&c.ProjectID, &c.Stream, &quiet); err != nil {
			return nil, fmt.Errorf("activity to summarize: %w", err)
		}
		c.Quiet = quiet == 1
		out = append(out, c)
	}
	return out, rows.Err()
}

// TakeActivity deletes the stream's records made up to upTo and returns them,
// oldest first. Of two servers taking the same stream, one gets the records.
func (s *ConvergenceRunStore) TakeActivity(ctx context.Context, projectID, stream string, upTo time.Time) ([]StreamActivity, error) {
	rows, err := s.db.QueryContext(ctx,
		`DELETE FROM convergence_activity WHERE project_id = $1 AND stream = $2 AND at <= $3
		 RETURNING at, data`,
		projectID, RunStream(stream), stampText(upTo))
	if err != nil {
		return nil, fmt.Errorf("take activity: %w", err)
	}
	defer rows.Close()
	var out []StreamActivity
	for rows.Next() {
		var at, data string
		if err := rows.Scan(&at, &data); err != nil {
			return nil, fmt.Errorf("take activity: %w", err)
		}
		var a StreamActivity
		if data != "" {
			if err := json.Unmarshal([]byte(data), &a); err != nil {
				return nil, fmt.Errorf("take activity: %w", err)
			}
		}
		a.At, _ = time.Parse(stampLayout, at)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("take activity: %w", err)
	}
	slices.SortStableFunc(out, func(a, b StreamActivity) int { return a.At.Compare(b.At) })
	return out, nil
}

// Language states on a stream.
const (
	// LanguagePassed is a language a whole-stream derive has answered for
	// (CoveredLanguages) that no row of the needs-work set names.
	LanguagePassed = "passed"
	// LanguageBehind is a language with work owed, held or left to a person.
	LanguageBehind = "behind"
)

// LanguagesOwed returns the languages the stream's needs-work rows name, in
// any state. all reports a row that names every language.
func (s *ConvergenceRunStore) LanguagesOwed(ctx context.Context, projectID, stream string) (locales map[string]bool, all bool, err error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT locale FROM convergence_work WHERE project_id = $1 AND stream = $2`,
		projectID, RunStream(stream))
	if err != nil {
		return nil, false, fmt.Errorf("languages owed: %w", err)
	}
	defer rows.Close()
	locales = map[string]bool{}
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			return nil, false, fmt.Errorf("languages owed: %w", err)
		}
		if l == "" {
			all = true
			continue
		}
		locales[l] = true
	}
	return locales, all, rows.Err()
}

// StreamLanguages returns each language's state on the stream when it last
// went quiet; empty when it never has.
func (s *ConvergenceRunStore) StreamLanguages(ctx context.Context, projectID, stream string) (map[string]string, error) {
	var raw string
	err := s.db.QueryRowContext(ctx,
		`SELECT languages FROM convergence_streams WHERE project_id = $1 AND stream = $2`,
		projectID, RunStream(stream)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && raw == "") {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stream languages: %w", err)
	}
	out := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("stream languages: %w", err)
	}
	return out, nil
}

// SetStreamLanguages records each language's state on the stream.
func (s *ConvergenceRunStore) SetStreamLanguages(ctx context.Context, projectID, stream string, states map[string]string) error {
	raw, err := json.Marshal(states)
	if err != nil {
		return fmt.Errorf("set stream languages: %w", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO convergence_streams (project_id, stream, languages) VALUES ($1, $2, $3)
		 ON CONFLICT (project_id, stream) DO UPDATE SET languages = excluded.languages`,
		projectID, RunStream(stream), string(raw)); err != nil {
		return fmt.Errorf("set stream languages: %w", err)
	}
	return nil
}

// CoveredLanguages returns the target languages a whole-stream derive of the
// stream has answered for; empty when none has.
func (s *ConvergenceRunStore) CoveredLanguages(ctx context.Context, projectID, stream string) (map[string]bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx,
		`SELECT covered_languages FROM convergence_streams WHERE project_id = $1 AND stream = $2`,
		projectID, RunStream(stream)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && raw == "") {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("covered languages: %w", err)
	}
	var list []string
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, fmt.Errorf("covered languages: %w", err)
	}
	out := make(map[string]bool, len(list))
	for _, l := range list {
		out[l] = true
	}
	return out, nil
}

// RecordCoveredLanguages records that a whole-stream derive answered for the
// languages. With all set, the derive answered for every target language of
// the project and the languages replace the record, so a language the
// project dropped leaves it; otherwise they join it. A stream's views hold
// its lease, so no two record at once.
func (s *ConvergenceRunStore) RecordCoveredLanguages(ctx context.Context, projectID, stream string, languages []string, all bool) error {
	covered := map[string]bool{}
	if !all {
		prev, err := s.CoveredLanguages(ctx, projectID, stream)
		if err != nil {
			return err
		}
		covered = prev
	}
	for _, l := range languages {
		covered[l] = true
	}
	raw, err := json.Marshal(slices.Sorted(maps.Keys(covered)))
	if err != nil {
		return fmt.Errorf("record covered languages: %w", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO convergence_streams (project_id, stream, covered_languages) VALUES ($1, $2, $3)
		 ON CONFLICT (project_id, stream) DO UPDATE SET covered_languages = excluded.covered_languages`,
		projectID, RunStream(stream), string(raw)); err != nil {
		return fmt.Errorf("record covered languages: %w", err)
	}
	return nil
}
