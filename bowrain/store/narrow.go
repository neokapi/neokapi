package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/passage"
)

var _ platstore.ItemNarrower = (*PostgresStore)(nil)

// pgPlainSource is block b's own text without its inline codes, as
// translations.text holds a translation's.
const pgPlainSource = `(SELECT string_agg(r.v->>'text', '' ORDER BY r.n)
	FROM jsonb_array_elements(CASE WHEN NOT pg_input_is_valid(b.source_json, 'jsonb') THEN '[]'::jsonb
		WHEN jsonb_typeof(b.source_json::jsonb) = 'array' THEN b.source_json::jsonb ELSE '[]'::jsonb END)
	WITH ORDINALITY AS r(v, n))`

// pgAsSeen is passage.AsSeen of a text expression. Where a reader sees one
// plain space stand two or more spaces, or one of the others.
func pgAsSeen(text string) string {
	const others = `\t-\r\u0085\u00A0\u1680\u2000-\u200A\u2028\u2029\u202F\u205F\u3000`
	return `regexp_replace(replace(lower(COALESCE(` + text + `, '')), U&'\00AD', ''), '[ ` + others + `]{2,}|[` + others + `]', ' ', 'g')`
}

// NarrowItem implements platstore.ItemNarrower with one statement over the
// blocks of the item, so the numbers and the ids agree. What the statement
// cannot tell is read first, a row at a time: the translations that still have
// the wording a reviewer rejected, and what the texts say that hold more than
// their plain text (readForWords).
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

	// told is what was read of block b, by its id. The database looks an id up in
	// an object, and would go through a list of them for every block.
	told := func(read map[string]bool) (string, error) {
		raw, err := json.Marshal(read)
		return `(` + bind(string(raw)) + `::jsonb -> b.id)::boolean`, err
	}
	says := "TRUE"
	if q.Only.Text != "" {
		read, err := s.readForWords(ctx, q)
		if err != nil {
			return none, err
		}
		saidThere, err := told(read)
		if err != nil {
			return none, err
		}
		text := `(SELECT ` + pgAsSeen(bind(q.Only.Text)+`::text`) + `)`
		says = `strpos(` + pgAsSeen(pgPlainSource) + `, ` + text + `) > 0`
		if q.Locale != "" {
			says = `strpos(` + pgAsSeen(`t.text`) + `, ` + text + `) > 0 OR ` + says
		}
		says = `COALESCE(` + saidThere + `, ` + says + `)`
	}
	join, untranslated, waiting, rejected := "", "FALSE", "FALSE", "FALSE"
	if q.Locale != "" {
		still, err := s.rejectedAsWritten(ctx, q)
		if err != nil {
			return none, err
		}
		stillRejected, err := told(still)
		if err != nil {
			return none, err
		}
		join = `LEFT JOIN translations t ON t.project_id = b.project_id AND t.stream = b.stream AND t.block_id = b.id AND t.locale = ` + bind(q.Locale)
		untranslated = `b.translatable AND COALESCE(jsonb_array_length(NULLIF(t.target_json->'runs', 'null'::jsonb)), 0) = 0`
		waiting = `b.translatable AND NOT (` + untranslated + `) AND ` + pgUndecided
		rejected = `b.translatable AND (COALESCE(` + stillRejected + `, FALSE) OR ` + pgRejected + `)`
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

// readForWords reads the blocks of the item with a text that holds more than
// its plain text says, and reports for each whether it says the words. A plural
// or a select has a text for each form, and a character reference stands for
// characters the database does not know.
func (s *PostgresStore) readForWords(ctx context.Context, q platstore.ItemNarrowing) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT b.id, b.source_json, COALESCE((t.target_json->'runs')::text, '')
		 FROM blocks b
		 LEFT JOIN translations t ON t.project_id = b.project_id AND t.stream = b.stream AND t.block_id = b.id AND t.locale = $4
		 WHERE b.project_id = $1 AND b.stream = $2 AND b.item_name = $3
		   AND (b.source_json ~ '"(plural|select)":|"data": ?"(&|\\u0026)'
			OR jsonb_path_exists(t.target_json, '$.runs[*] ? (exists(@.plural) || exists(@.select) || @.ph.data starts with "&")'))`,
		q.ProjectID, q.Stream, q.ItemName, q.Locale)
	if err != nil {
		return nil, fmt.Errorf("read the texts with a plural or a character reference: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id, source, target string
		if err := rows.Scan(&id, &source, &target); err != nil {
			return nil, fmt.Errorf("scan a text with a plural or a character reference: %w", err)
		}
		out[id] = passage.Says(UnmarshalSourceRuns(source), q.Only.Text) || passage.Says(UnmarshalSourceRuns(target), q.Only.Text)
	}
	return out, rows.Err()
}

// rejectedAsWritten names the blocks of the item whose translation still has
// the wording a reviewer rejected. The wording's revision is not in the
// database, and the rejected translations are few.
func (s *PostgresStore) rejectedAsWritten(ctx context.Context, q platstore.ItemNarrowing) (map[string]bool, error) {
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
	out := map[string]bool{}
	for rows.Next() {
		var id, revision, target string
		if err := rows.Scan(&id, &revision, &target); err != nil {
			return nil, fmt.Errorf("scan a rejected translation of an item: %w", err)
		}
		if revision != "" && revision == TargetRevisionFromJSON(q.Locale, target) {
			out[id] = true
		}
	}
	return out, rows.Err()
}
