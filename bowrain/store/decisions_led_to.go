package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/core/model"
)

// What a decision about the terms or the voice led to. The change marks the
// documents it reaches for a check (WorkMark.Decisions). The run that checks them
// counts for each decision the translations it checked, and records the ones that
// failed. A translation belongs to the last decision it failed for, and to no
// other.

// Decision is a decision that asks for a check in a stream.
type Decision struct {
	// ID is the change set that was put into effect, or else the act that changed
	// the terms or the voice.
	ID string `json:"id"`
	// Concepts are the terms it changed.
	Concepts []string `json:"concepts,omitempty"`
	// Everything says it can reach any text: a change to the voice, or one to
	// the terms that names none.
	Everything bool `json:"everything,omitempty"`
	// Uncounted says a run counts only for decisions made after it.
	Uncounted bool `json:"uncounted,omitempty"`
	// At is when it was made.
	At time.Time `json:"at"`
}

// TranslationRef names a translation in a stream.
type TranslationRef struct {
	BlockID string `json:"block"`
	Locale  string `json:"locale"`
}

// DecisionRun is what a run checked for a decision, or that it did not count for it.
type DecisionRun struct {
	Decision  string
	Uncounted bool
	// Checked is how many translations it checked, and Texts the first of them.
	Checked int
	Texts   []TranslationRef
}

// AskForDecisions records that decisions ask for a check of the project's stream.
// It comes before the marks (MarkWork), so that a run that reads a mark finds the
// decision. One that asks again is checked again and keeps what it counted.
func (s *ConvergenceRunStore) AskForDecisions(ctx context.Context, projectID, stream string, decisions []Decision) error {
	for _, d := range decisions {
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO decision_checks (decision, project_id, stream, decided_at, concepts, everything, uncounted)
			 VALUES ($1, $2, $3, $4, COALESCE($5::text[], '{}'), $6, $7)
			 ON CONFLICT (decision, project_id, stream) DO UPDATE SET
				checked_at = NULL, uncounted = decision_checks.uncounted OR excluded.uncounted, everything = decision_checks.everything OR excluded.everything,
				concepts = ARRAY(SELECT DISTINCT unnest(decision_checks.concepts || excluded.concepts))`,
			d.ID, projectID, RunStream(stream), d.At, d.Concepts, d.Everything, d.Uncounted); err != nil {
			return fmt.Errorf("ask for a decision's check: %w", err)
		}
	}
	return nil
}

// ConceptsAsked returns the terms that decisions asked for a check of before, in any
// stream.
func (s *ConvergenceRunStore) ConceptsAsked(ctx context.Context, ids []string) ([]string, error) {
	var raw string
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(json_agg(DISTINCT x.concept), '[]')::text
		 FROM (SELECT unnest(concepts) AS concept FROM decision_checks WHERE decision = ANY($1::text[])) x`, ids).Scan(&raw); err != nil {
		return nil, fmt.Errorf("read the terms decisions asked about: %w", err)
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("read the terms decisions asked about: %w", err)
	}
	return out, nil
}

// ItemsWithTexts returns the items of a stream that hold one of the texts, by
// content key, in a stable order and at most limit of them.
func (s *ConvergenceRunStore) ItemsWithTexts(ctx context.Context, projectID, stream string, texts []string, limit int) ([]string, error) {
	var items string
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(json_agg(x.item_name), '[]')::text FROM (
			SELECT DISTINCT item_name FROM blocks
			WHERE project_id = $1 AND stream = $2 AND content_hash = ANY($3::text[]) ORDER BY item_name LIMIT $4) x`,
		projectID, RunStream(stream), texts, limit).Scan(&items); err != nil {
		return nil, fmt.Errorf("list the items that hold texts: %w", err)
	}
	var out []string
	if err := json.Unmarshal([]byte(items), &out); err != nil {
		return nil, fmt.Errorf("read the items that hold texts: %w", err)
	}
	return out, nil
}

// ItemOfStream names an item of a stream of a project.
type ItemOfStream struct {
	ProjectID string `json:"project_id"`
	Stream    string `json:"stream"`
	Item      string `json:"item"`
}

// ItemsWithFailingSource returns the items of the projects that hold a source
// text which failed its checks when it was last settled
// (model.PropSourceFailing), at most limit of them.
func (s *ConvergenceRunStore) ItemsWithFailingSource(ctx context.Context, projectIDs []string, limit int) ([]ItemOfStream, error) {
	var items string
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(json_agg(x), '[]')::text FROM (
			SELECT DISTINCT project_id, stream, item_name AS item FROM blocks
			WHERE project_id = ANY($1::text[]) AND strpos(properties, $2) > 0
			ORDER BY 1, 2, 3 LIMIT $3) x`,
		projectIDs, `"`+model.PropSourceFailing+`"`, limit).Scan(&items); err != nil {
		return nil, fmt.Errorf("list the items whose source fails: %w", err)
	}
	var out []ItemOfStream
	if err := json.Unmarshal([]byte(items), &out); err != nil {
		return nil, fmt.Errorf("read the items whose source fails: %w", err)
	}
	return out, nil
}

// DecisionsToCheck returns those of the decisions that a run counts for and none has
// finished for in the stream, the latest first.
func (s *ConvergenceRunStore) DecisionsToCheck(ctx context.Context, projectID, stream string, ids []string) ([]Decision, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT decision, to_json(concepts)::text, everything, decided_at FROM decision_checks
		 WHERE decision = ANY($3::text[]) AND project_id = $1 AND stream = $2 AND checked_at IS NULL AND NOT uncounted
		 ORDER BY decided_at DESC, decision`, projectID, RunStream(stream), ids)
	if err != nil {
		return nil, fmt.Errorf("read the decisions to check for: %w", err)
	}
	defer rows.Close()
	var out []Decision
	for rows.Next() {
		var d Decision
		var concepts string
		if err := rows.Scan(&d.ID, &concepts, &d.Everything, &d.At); err != nil {
			return nil, fmt.Errorf("scan a decision to check for: %w", err)
		}
		if err := json.Unmarshal([]byte(concepts), &d.Concepts); err != nil {
			return nil, fmt.Errorf("read the terms of a decision: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ConceptsToCheck returns the terms of the decisions that no run has finished
// checking for in the stream, the uncounted ones included.
func (s *ConvergenceRunStore) ConceptsToCheck(ctx context.Context, projectID, stream string) ([]string, error) {
	var raw string
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(json_agg(DISTINCT x.concept), '[]')::text
		 FROM (SELECT unnest(concepts) AS concept FROM decision_checks
		       WHERE project_id = $1 AND stream = $2 AND checked_at IS NULL) x`, projectID, RunStream(stream)).Scan(&raw); err != nil {
		return nil, fmt.Errorf("read the terms to check for: %w", err)
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("read the terms to check for: %w", err)
	}
	return out, nil
}

// RecordFailedFor records the translations that fail the check a decision asked
// for. One that failed for another decision before belongs to this one from here.
func (s *ConvergenceRunStore) RecordFailedFor(ctx context.Context, projectID, stream, decision string, failed []TranslationRef) error {
	if len(failed) == 0 {
		return nil
	}
	blocks, locales := splitRefs(failed)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO decision_texts (project_id, stream, block_id, locale, decision)
		 SELECT DISTINCT $1, $2, r.block_id, r.locale, $3 FROM unnest($4::text[], $5::text[]) AS r(block_id, locale)
		 ON CONFLICT (project_id, stream, block_id, locale) DO UPDATE SET
			decision = excluded.decision, drafted = FALSE
		 WHERE decision_texts.decision <> excluded.decision`,
		projectID, RunStream(stream), decision, blocks, locales); err != nil {
		return fmt.Errorf("record the translations that failed for a decision: %w", err)
	}
	return nil
}

func splitRefs(refs []TranslationRef) (blocks, locales []string) {
	for _, r := range refs {
		blocks, locales = append(blocks, r.BlockID), append(locales, r.Locale)
	}
	return blocks, locales
}

// RecordDraftedAgain records that the translations of the blocks in locale were
// drafted again after they failed.
func (s *ConvergenceRunStore) RecordDraftedAgain(ctx context.Context, projectID, stream, locale string, blockIDs []string) error {
	if len(blockIDs) == 0 {
		return nil
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE decision_texts SET drafted = TRUE
		 WHERE project_id = $1 AND stream = $2 AND locale = $3 AND block_id = ANY($4::text[])`,
		projectID, RunStream(stream), locale, blockIDs); err != nil {
		return fmt.Errorf("record the translations drafted again: %w", err)
	}
	return nil
}

// FinishDecisions records what a run checked for each decision, and takes the
// decisions off the marks it leaves behind. The uncounted ones made before them
// were checked with them.
func (s *ConvergenceRunStore) FinishDecisions(ctx context.Context, projectID, stream string, runs []DecisionRun) error {
	if len(runs) == 0 {
		return nil
	}
	stream = RunStream(stream)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("finish the check of a decision: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	ids := make([]string, len(runs))
	for i, r := range runs {
		ids[i] = r.Decision
		texts, err := json.Marshal(append([]TranslationRef{}, r.Texts...))
		if err != nil {
			return fmt.Errorf("finish the check of a decision: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE decision_checks SET checked_at = NOW(), uncounted = uncounted OR $6,
				texts = CASE WHEN $4 >= checked THEN $5::jsonb ELSE texts END, checked = GREATEST(checked, $4)
			 WHERE decision = $1 AND project_id = $2 AND stream = $3`,
			r.Decision, projectID, stream, r.Checked, string(texts), r.Uncounted); err != nil {
			return fmt.Errorf("finish the check of a decision: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE decision_checks SET checked_at = NOW()
		 WHERE project_id = $1 AND stream = $2 AND uncounted AND checked_at IS NULL AND decided_at <=
			(SELECT max(decided_at) FROM decision_checks WHERE project_id = $1 AND stream = $2 AND decision = ANY($3::text[]))`,
		projectID, stream, ids); err != nil {
		return fmt.Errorf("finish the check of a decision: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE convergence_work SET decisions = ''
		 WHERE project_id = $1 AND stream = $2 AND decisions <> '' AND generation = read_generation`, projectID, stream); err != nil {
		return fmt.Errorf("finish the check of a decision: %w", err)
	}
	return tx.Commit()
}

// LedToScope is a stream of a project that a reader sees, with the languages they
// review there.
type LedToScope struct {
	ProjectID string
	Stream    string
	Reviews   []string
}

// LedTo is how many translations a decision had checked, how many of those were
// drafted again, and how many failed and wait for the reader's review. Uncounted
// says they were checked with later decisions, which have the numbers.
type LedTo struct {
	Checked int `json:"checked"`
	Drafted int `json:"drafted,omitempty"`
	Waiting int `json:"waiting,omitempty"`

	Uncounted bool `json:"uncounted,omitempty"`
}

// The translations of a decision, by what is asked of them.
const (
	LedToChecked = "checked"
	LedToDrafted = "drafted"
	LedToWaiting = "waiting"
)

// ledToTexts are the translations d that failed for a decision, in the project
// ($1) and the stream ($2). One that is gone is left out.
const ledToTexts = ` FROM decision_texts d
	JOIN blocks b ON b.project_id = d.project_id AND b.stream = d.stream AND b.id = d.block_id
	JOIN translations t ON t.project_id = d.project_id AND t.stream = d.stream AND t.block_id = d.block_id AND t.locale = d.locale
	WHERE d.project_id = $1 AND d.stream = $2`

// WhatDecisionsLedTo adds up what each decision led to in the streams of scope, by
// id. One that no run has checked for is left out. It reads the checks of every
// stream at once, and the translations of each project that has some.
func (s *ConvergenceRunStore) WhatDecisionsLedTo(ctx context.Context, scope []LedToScope, ids []string) (map[string]LedTo, error) {
	in, err := s.checkedFor(ctx, scope, ids)
	if err != nil {
		return nil, err
	}
	out := map[string]LedTo{}
	for _, p := range scope {
		if len(in[p.ProjectID]) == 0 {
			continue
		}
		for id, had := range in[p.ProjectID] {
			sum := out[id]
			sum.Checked += had.Checked
			sum.Uncounted = sum.Uncounted || had.Uncounted
			out[id] = sum
		}
		if err := s.addFailed(ctx, p, ids, out); err != nil {
			return nil, err
		}
	}
	for id, sum := range out {
		if sum.Uncounted {
			out[id] = LedTo{Uncounted: true}
		}
	}
	return out, nil
}

// checkedFor returns, for each project of scope, how many translations were
// checked for each of the decisions, or that it was not counted for.
func (s *ConvergenceRunStore) checkedFor(ctx context.Context, scope []LedToScope, ids []string) (map[string]map[string]LedTo, error) {
	out := map[string]map[string]LedTo{}
	if len(ids) == 0 || len(scope) == 0 {
		return out, nil
	}
	var projects, streams []string
	for _, p := range scope {
		projects, streams = append(projects, p.ProjectID), append(streams, RunStream(p.Stream))
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT c.decision, c.project_id, c.checked, c.uncounted FROM decision_checks c
		 JOIN unnest($2::text[], $3::text[]) AS p(project_id, stream) ON p.project_id = c.project_id AND p.stream = c.stream
		 WHERE c.decision = ANY($1::text[]) AND c.checked_at IS NOT NULL AND (c.checked > 0 OR c.uncounted)`, ids, projects, streams)
	if err != nil {
		return nil, fmt.Errorf("read what was checked for decisions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, project string
		var had LedTo
		if err := rows.Scan(&id, &project, &had.Checked, &had.Uncounted); err != nil {
			return nil, fmt.Errorf("scan what was checked for a decision: %w", err)
		}
		if out[project] == nil {
			out[project] = map[string]LedTo{}
		}
		out[project][id] = had
	}
	return out, rows.Err()
}

// addFailed adds the translations that failed for the decisions in one stream.
func (s *ConvergenceRunStore) addFailed(ctx context.Context, p LedToScope, ids []string, out map[string]LedTo) error {
	rows, err := s.db.QueryContext(ctx,
		`SELECT d.decision, count(*) FILTER (WHERE d.drafted), count(*) FILTER (WHERE t.locale = ANY($4::text[]) AND `+pgAwaits+`)
		`+ledToTexts+` AND d.decision = ANY($3::text[]) GROUP BY d.decision`, p.ProjectID, RunStream(p.Stream), ids, p.Reviews)
	if err != nil {
		return fmt.Errorf("count the translations that failed for a decision: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var drafted, waiting int
		if err := rows.Scan(&id, &drafted, &waiting); err != nil {
			return fmt.Errorf("scan the translations that failed for a decision: %w", err)
		}
		if sum, ok := out[id]; ok {
			sum.Drafted += drafted
			sum.Waiting += waiting
			out[id] = sum
		}
	}
	return rows.Err()
}

// LedToText is a translation behind a number of WhatDecisionsLedTo.
type LedToText struct {
	ProjectID string
	Stream    string
	TranslationRef
}

// TextsOfDecision lists the translations behind a number of WhatDecisionsLedTo, a
// project after the other and in document order, and says how many there are. Of
// the ones checked it lists those the run kept (DecisionRun.Texts).
func (s *ConvergenceRunStore) TextsOfDecision(ctx context.Context, scope []LedToScope, id, show string, limit, offset int) ([]LedToText, int, error) {
	in, err := s.checkedFor(ctx, scope, []string{id})
	if err != nil {
		return nil, 0, err
	}
	var out []LedToText
	total := 0
	for _, p := range scope {
		if len(in[p.ProjectID]) == 0 {
			continue
		}
		refs, n, err := s.textsIn(ctx, p, id, show, limit-len(out), max(0, offset-total))
		if err != nil {
			return nil, 0, err
		}
		for _, r := range refs {
			out = append(out, LedToText{ProjectID: p.ProjectID, Stream: p.Stream, TranslationRef: r})
		}
		total += n
	}
	return out, total, nil
}

// textsIn is TextsOfDecision in one stream.
func (s *ConvergenceRunStore) textsIn(ctx context.Context, p LedToScope, id, show string, limit, offset int) (refs []TranslationRef, total int, err error) {
	args := []any{p.ProjectID, RunStream(p.Stream), id, limit, offset}
	var query string
	switch show {
	case LedToChecked:
		query = `SELECT c.checked, COALESCE((SELECT json_agg(json_build_object('block', x.block, 'locale', x.locale)) FROM (
				SELECT e.block, e.locale FROM jsonb_to_recordset(c.texts) AS e(block text, locale text)
				JOIN blocks b ON b.project_id = $1 AND b.stream = $2 AND b.id = e.block
				ORDER BY b.item_name, b.position, e.block, e.locale LIMIT $4 OFFSET $5) x), '[]')::text
			FROM decision_checks c WHERE c.project_id = $1 AND c.stream = $2 AND c.decision = $3`
	case LedToDrafted, LedToWaiting:
		keep := `d.drafted`
		if show == LedToWaiting {
			args = append(args, p.Reviews)
			keep = `t.locale = ANY($6::text[]) AND ` + pgAwaits
		}
		query = `WITH kept AS (SELECT d.block_id, d.locale, b.item_name, b.position` + ledToTexts + ` AND d.decision = $3 AND ` + keep + `)
			SELECT (SELECT count(*) FROM kept), COALESCE((SELECT json_agg(json_build_object('block', x.block_id, 'locale', x.locale)) FROM (
				SELECT * FROM kept ORDER BY item_name, position, block_id, locale LIMIT $4 OFFSET $5) x), '[]')::text`
	default:
		return nil, 0, fmt.Errorf("a decision has no blocks called %q", show)
	}
	var page string
	err = s.db.QueryRowContext(ctx, query, args...).Scan(&total, &page)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("list the texts of a decision: %w", err)
	}
	if err := json.Unmarshal([]byte(page), &refs); err != nil {
		return nil, 0, fmt.Errorf("read the texts of a decision: %w", err)
	}
	return refs, total, nil
}
