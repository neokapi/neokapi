package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/passage"
)

var _ platstore.ItemNarrower = (*PostgresStore)(nil)

// pgPlainSource is block b's own text without its inline codes, as passage.Says
// reads it. A plural or a select leaves a character no word holds (U+0001), and
// saidInForms reads its forms.
const pgPlainSource = `(SELECT string_agg(CASE WHEN r.v ? 'plural' OR r.v ? 'select' THEN chr(1) ELSE r.v->>'text' END, '' ORDER BY r.n)
	FROM jsonb_array_elements(CASE WHEN NOT pg_input_is_valid(b.source_json, 'jsonb') THEN '[]'::jsonb
		WHEN jsonb_typeof(b.source_json::jsonb) = 'array' THEN b.source_json::jsonb ELSE '[]'::jsonb END)
	WITH ORDINALITY AS r(v, n))`

// NarrowItem implements platstore.ItemNarrower with one statement over the
// blocks of the item, so the numbers and the ids agree. Two short lists come
// first, of what the statement cannot tell: the translations that still have
// the wording a reviewer rejected, and the texts with a plural or a select one
// of whose forms says the words.
func (s *PostgresStore) NarrowItem(ctx context.Context, q platstore.ItemNarrowing) (platstore.NarrowedItem, error) {
	defer observe.StartSpan(ctx, "db.query", "store.NarrowItem")()

	q.Stream = storeutil.DefaultStream(q.Stream)
	var none platstore.NarrowedItem
	args := []any{q.ProjectID, q.Stream}
	bind := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	item := bind(q.ItemName)

	says := "TRUE"
	if q.Only.Text != "" {
		forms, err := s.saidInForms(ctx, q)
		if err != nil {
			return none, err
		}
		text := bind(q.Only.Text)
		says = `(strpos(lower(COALESCE(` + pgPlainSource + `, '')), lower(` + text + `)) > 0 OR b.id = ANY(` + bind(forms) + `))`
		if q.Locale != "" {
			says = `(strpos(lower(COALESCE(t.text, '')), lower(` + text + `)) > 0 OR ` + says + `)`
		}
	}
	join, untranslated, waiting, rejected := "", "FALSE", "FALSE", "FALSE"
	if q.Locale != "" {
		still, err := s.rejectedAsWritten(ctx, q)
		if err != nil {
			return none, err
		}
		join = `LEFT JOIN translations t ON t.project_id = b.project_id AND t.stream = b.stream AND t.block_id = b.id AND t.locale = ` + bind(q.Locale)
		untranslated = `b.translatable AND COALESCE(jsonb_array_length(NULLIF(t.target_json->'runs', 'null'::jsonb)), 0) = 0`
		waiting = `b.translatable AND ` + pgWaits
		rejected = `b.translatable AND (b.id = ANY(` + bind(still) + `) OR ` + pgRejected + `)`
	}
	keep := map[passage.Standing]string{
		"": "x.says", passage.StandingUntranslated: "x.says AND x.untranslated",
		passage.StandingWaiting: "x.says AND x.waiting", passage.StandingRejected: "x.says AND x.rejected",
	}[q.Only.Standing]
	if keep == "" {
		return none, fmt.Errorf("a translation stands in no way called %q", q.Only.Standing)
	}
	before, after := "FALSE", "TRUE"
	if q.Block != "" {
		point := `(SELECT a.position, a.id FROM blocks a WHERE a.project_id = $1 AND a.stream = $2 AND a.id = ` + bind(q.Block) + `)`
		before, after = "(x.position, x.id) < "+point, "(x.position, x.id) > "+point
	}
	// ids are the nearest blocks on one side, as a JSON array in reading order.
	ids := func(side, order string, limit int) string {
		return `(SELECT COALESCE(json_agg(w.id ORDER BY w.position, w.id), '[]')::text FROM (
			SELECT x.id, x.position FROM x WHERE ` + side + ` AND ` + keep + ` ORDER BY ` + order + ` LIMIT ` + bind(limit) + `) w)`
	}
	query := `WITH x AS MATERIALIZED (
			SELECT b.id, b.position, ` + says + ` AS says, COALESCE(` + untranslated + `, FALSE) AS untranslated,
				COALESCE(` + waiting + `, FALSE) AS waiting, COALESCE(` + rejected + `, FALSE) AS rejected
			FROM blocks b ` + join + `
			WHERE b.project_id = $1 AND b.stream = $2 AND b.item_name = ` + item + `)
		SELECT count(*) FILTER (WHERE x.says), count(*) FILTER (WHERE x.says AND x.untranslated),
			count(*) FILTER (WHERE x.says AND x.waiting), count(*) FILTER (WHERE x.says AND x.rejected),
			` + ids(before, "x.position DESC, x.id DESC", q.Before) + `, ` + ids(after, "x.position, x.id", q.After) + `
		FROM x`

	var out platstore.NarrowedItem
	var head, tail string
	c := &out.Counts
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&c.All, &c.Untranslated, &c.Waiting, &c.Rejected, &head, &tail); err != nil {
		return none, fmt.Errorf("narrow an item: %w", err)
	}
	if err := errors.Join(json.Unmarshal([]byte(head), &out.Before), json.Unmarshal([]byte(tail), &out.After)); err != nil {
		return none, fmt.Errorf("read the blocks an item was narrowed to: %w", err)
	}
	return out, nil
}

// saidInForms names the blocks of the item one of whose texts holds a plural or
// a select and says the words in one of its forms.
func (s *PostgresStore) saidInForms(ctx context.Context, q platstore.ItemNarrowing) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT b.id, CASE WHEN bt.locale = '' THEN b.source_json ELSE (t.target_json->'runs')::text END
		 FROM block_texts bt
		 JOIN blocks b ON b.project_id = bt.project_id AND b.stream = bt.stream AND b.id = bt.block_id
		 LEFT JOIN translations t ON t.project_id = bt.project_id AND t.stream = bt.stream AND t.block_id = bt.block_id AND t.locale = bt.locale
		 WHERE bt.project_id = $1 AND bt.stream = $2 AND bt.nested AND b.item_name = $3 AND bt.locale IN ('', $4)`,
		q.ProjectID, q.Stream, q.ItemName, q.Locale)
	if err != nil {
		return nil, fmt.Errorf("read the texts with a plural: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		var runs *string
		if err := rows.Scan(&id, &runs); err != nil {
			return nil, fmt.Errorf("scan a text with a plural: %w", err)
		}
		if runs != nil && passage.Says(UnmarshalSourceRuns(*runs), q.Only.Text) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

// rejectedAsWritten names the blocks of the item whose translation still has
// the wording a reviewer rejected. The wording's revision is not in the
// database, and the rejected translations are few.
func (s *PostgresStore) rejectedAsWritten(ctx context.Context, q platstore.ItemNarrowing) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT b.id, d.revision, t.target_json::text FROM unit_decisions d
		 JOIN blocks b ON b.project_id = d.project_id AND b.stream = d.stream AND b.item_id = d.item_id AND b.source_id = d.unit
		 JOIN translations t ON t.project_id = b.project_id AND t.stream = b.stream AND t.block_id = b.id AND t.locale = d.variant
		 WHERE d.project_id = $1 AND d.stream = $2 AND d.variant = $3 AND d.review_state = 'rejected' AND b.item_name = $4`,
		q.ProjectID, q.Stream, q.Locale, q.ItemName)
	if err != nil {
		return nil, fmt.Errorf("read the rejected translations of an item: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id, revision, target string
		if err := rows.Scan(&id, &revision, &target); err != nil {
			return nil, fmt.Errorf("scan a rejected translation of an item: %w", err)
		}
		if revision != "" && revision == TargetRevisionFromJSON(q.Locale, target) {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}
