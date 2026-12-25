package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
)

var _ platstore.TouchedBlockReader = (*PostgresStore)(nil)

// touchedSelect describes blocks as a feed entry's touched list names them,
// with the collection their file belongs to. $1 is the project and $2 the
// stream.
const touchedSelect = `SELECT b.id, b.content_hash, b.source_id, b.item_name, COALESCE(c.name, '')
	FROM blocks b
	LEFT JOIN items i ON i.project_id = b.project_id AND i.stream = b.stream AND i.name = b.item_name
	LEFT JOIN collections c ON c.project_id = b.project_id AND c.id = i.collection_id`

// correlatedBlocks is the ids of the blocks one correlation id's writes
// changed: the change log a push writes for its source writes, and the block
// history it writes for its translations. Both are read on their
// (project_id, correlation_id) index. $1 is the project, $3 the correlation.
const correlatedBlocks = `SELECT block_id FROM change_log WHERE project_id = $1 AND correlation_id = $3
	UNION SELECT block_id FROM block_history WHERE project_id = $1 AND correlation_id = $3`

func scanTouched(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]platstore.TouchedBlock, error) {
	out := []platstore.TouchedBlock{}
	for rows.Next() {
		var t platstore.TouchedBlock
		if err := rows.Scan(&t.BlockID, &t.ContentHash, &t.SourceID, &t.ItemName, &t.Collection); err != nil {
			return nil, fmt.Errorf("scan touched block: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// BlocksWrittenUnder implements platstore.TouchedBlockReader.
func (s *PostgresStore) BlocksWrittenUnder(ctx context.Context, projectID, stream, correlationID string, limit, offset int) ([]platstore.TouchedBlock, int, error) {
	stream = storeutil.DefaultStream(stream)
	if correlationID == "" || limit <= 0 {
		return []platstore.TouchedBlock{}, 0, nil
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocks b
		WHERE b.project_id = $1 AND b.stream = $2 AND b.id IN (`+correlatedBlocks+`)`,
		projectID, stream, correlationID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count blocks written under %s: %w", correlationID, err)
	}
	rows, err := s.db.QueryContext(ctx, touchedSelect+`
		WHERE b.project_id = $1 AND b.stream = $2 AND b.id IN (`+correlatedBlocks+`)
		ORDER BY EXISTS (SELECT 1 FROM change_log l WHERE l.project_id = $1 AND l.correlation_id = $3
			AND l.block_id = b.id AND l.change_type = 'source_added'), b.item_name, b.position, b.id
		LIMIT $4 OFFSET $5`,
		projectID, stream, correlationID, limit, max(offset, 0))
	if err != nil {
		return nil, 0, fmt.Errorf("blocks written under %s: %w", correlationID, err)
	}
	defer rows.Close()
	out, err := scanTouched(rows)
	return out, total, err
}

// TouchedBlocksByID implements platstore.TouchedBlockReader.
func (s *PostgresStore) TouchedBlocksByID(ctx context.Context, projectID, stream string, ids []string) ([]platstore.TouchedBlock, error) {
	stream = storeutil.DefaultStream(stream)
	if len(ids) == 0 {
		return []platstore.TouchedBlock{}, nil
	}
	args := []any{projectID, stream}
	marks := make([]string, len(ids))
	for i, id := range ids {
		args = append(args, id)
		marks[i] = "$" + strconv.Itoa(len(args))
	}
	rows, err := s.db.QueryContext(ctx, touchedSelect+`
		WHERE b.project_id = $1 AND b.stream = $2 AND b.id IN (`+strings.Join(marks, ",")+`)
		ORDER BY b.item_name, b.position, b.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("touched blocks: %w", err)
	}
	defer rows.Close()
	return scanTouched(rows)
}

// TouchedBlockTexts implements platstore.TouchedBlockReader. The refs bind as
// two parallel arrays, and each block's translations aggregate into one JSON
// object of runs by language, so a page of any size is one query.
func (s *PostgresStore) TouchedBlockTexts(ctx context.Context, projectID, stream string, refs []platstore.TouchedBlockRef) (map[platstore.TouchedBlockRef]platstore.TouchedBlockText, error) {
	stream = storeutil.DefaultStream(stream)
	out := map[platstore.TouchedBlockRef]platstore.TouchedBlockText{}
	if len(refs) == 0 {
		return out, nil
	}
	items := make([]string, len(refs))
	units := make([]string, len(refs))
	for i, r := range refs {
		items[i], units[i] = r.ItemName, r.Unit
	}
	rows, err := s.db.QueryContext(ctx, `SELECT k.item, k.unit, b.source_json,
			COALESCE((SELECT jsonb_object_agg(t.locale, t.target_json->'runs') FROM translations t
				WHERE t.project_id = b.project_id AND t.stream = b.stream AND t.block_id = b.id AND t.text <> ''), '{}'::jsonb)
		FROM unnest($3::text[], $4::text[]) AS k(item, unit)
		JOIN blocks b ON b.project_id = $1 AND b.stream = $2 AND b.item_name = k.item
			AND (b.source_id = k.unit OR (b.source_id = '' AND b.id = k.unit))`,
		projectID, stream, items, units)
	if err != nil {
		return nil, fmt.Errorf("touched block texts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref platstore.TouchedBlockRef
		var source string
		var targets []byte
		if err := rows.Scan(&ref.ItemName, &ref.Unit, &source, &targets); err != nil {
			return nil, fmt.Errorf("scan touched block text: %w", err)
		}
		text := platstore.TouchedBlockText{Source: UnmarshalSourceRuns(source), Targets: map[string][]model.Run{}}
		if err := json.Unmarshal(targets, &text.Targets); err != nil {
			return nil, fmt.Errorf("decode translations of %s %s: %w", ref.ItemName, ref.Unit, err)
		}
		out[ref] = text
	}
	return out, rows.Err()
}

// WorkedTexts implements platstore.TouchedBlockReader. The wordings come from
// the block history: the last one written until the work ended, and the one the
// author's first change in that time replaced. A source wording is the one the
// next change replaced (historySourceReplaced), or the block's own. Each is found by
// the index on a block's history.
func (s *PostgresStore) WorkedTexts(ctx context.Context, refs []platstore.WorkedTextRef) ([]platstore.WorkedText, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	column := func(of func(platstore.WorkedTextRef) string) []string {
		out := make([]string, len(refs))
		for i, r := range refs {
			out[i] = of(r)
		}
		return out
	}
	since, until, agent := make([]time.Time, len(refs)), make([]time.Time, len(refs)), make([]bool, len(refs))
	for i, r := range refs {
		since[i], until[i], agent[i] = r.Since.UTC(), r.Until.UTC(), r.Agent
	}
	rows, err := s.db.QueryContext(ctx, `
		WITH k AS (
			SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::timestamptz[], $7::timestamptz[], $8::boolean[])
				WITH ORDINALITY AS k(project_id, stream, block_id, locale, author, since, until, agent, n)
		)
		SELECT k.n, k.locale, b.item_name, COALESCE(NULLIF(b.source_id, ''), b.id), COALESCE(later.coded_text, b.source_json),
			COALESCE(now.coded_text, (t.target_json->'runs')::text, ''), COALESCE(was.coded_text, replaced.coded_text, '')
		FROM k
		JOIN blocks b ON b.project_id = k.project_id AND b.stream = k.stream AND b.id = k.block_id
		LEFT JOIN translations t ON t.project_id = k.project_id AND t.stream = k.stream AND t.block_id = k.block_id AND t.locale = k.locale
		LEFT JOIN LATERAL (
			SELECT h.coded_text FROM block_history h
			WHERE h.project_id = k.project_id AND h.stream = k.stream AND h.block_id = k.block_id AND h.locale = k.locale
			  AND h.change_type IN `+contentHistoryTypes+` AND h.created_at <= k.until
			ORDER BY h.id DESC LIMIT 1
		) now ON TRUE
		LEFT JOIN LATERAL (
			SELECT h.id FROM block_history h
			WHERE h.project_id = k.project_id AND h.stream = k.stream AND h.block_id = k.block_id AND h.locale = k.locale
			  AND h.change_type IN `+contentHistoryTypes+` AND h.author = k.author AND k.author <> '' AND h.directed = k.agent
			  AND h.created_at BETWEEN k.since AND k.until
			ORDER BY h.id LIMIT 1
		) edit ON TRUE
		LEFT JOIN LATERAL (
			SELECT h.coded_text FROM block_history h
			WHERE h.project_id = k.project_id AND h.stream = k.stream AND h.block_id = k.block_id AND h.locale = k.locale
			  AND h.change_type IN `+contentHistoryTypes+` AND h.id < edit.id
			ORDER BY h.id DESC LIMIT 1
		) was ON TRUE
		LEFT JOIN LATERAL (
			SELECT h.coded_text FROM block_history h
			WHERE k.locale = '' AND h.project_id = k.project_id AND h.stream = k.stream AND h.block_id = k.block_id AND h.locale = ''
			  AND h.change_type = '`+historySourceReplaced+`' AND h.created_at BETWEEN k.since AND k.until
			ORDER BY h.id LIMIT 1
		) replaced ON TRUE
		LEFT JOIN LATERAL (
			SELECT h.coded_text FROM block_history h
			WHERE k.locale = '' AND h.project_id = k.project_id AND h.stream = k.stream AND h.block_id = k.block_id AND h.locale = ''
			  AND h.change_type = '`+historySourceReplaced+`' AND h.created_at > k.until
			ORDER BY h.id LIMIT 1
		) later ON TRUE
		ORDER BY k.n`,
		column(func(r platstore.WorkedTextRef) string { return r.ProjectID }),
		column(func(r platstore.WorkedTextRef) string { return storeutil.DefaultStream(r.Stream) }),
		column(func(r platstore.WorkedTextRef) string { return r.BlockID }),
		column(func(r platstore.WorkedTextRef) string { return r.Locale }),
		column(func(r platstore.WorkedTextRef) string { return r.Author }),
		since, until, agent)
	if err != nil {
		return nil, fmt.Errorf("worked texts: %w", err)
	}
	return scanWorkedTexts(rows)
}

// PushedTexts implements platstore.TouchedBlockReader. The change log names what a
// push wrote and in which order. Its number, seq, is unique, so the least of a rank
// and it finds the row of each block to show without a sort of all of them. A few
// more are read than asked for, because a block can be gone since.
func (s *PostgresStore) PushedTexts(ctx context.Context, pushes []platstore.PushRef, per int, blocks []string) ([]platstore.WorkedText, error) {
	if len(pushes) == 0 || per <= 0 {
		return nil, nil
	}
	projects, streams, ids := make([]string, len(pushes)), make([]string, len(pushes)), make([]string, len(pushes))
	for i, p := range pushes {
		projects[i], streams[i], ids[i] = p.ProjectID, storeutil.DefaultStream(p.Stream), p.CorrelationID
	}
	rows, err := s.db.QueryContext(ctx, `
		WITH k AS (
			SELECT * FROM unnest($1::text[], $2::text[], $3::text[]) WITH ORDINALITY AS k(project_id, stream, correlation_id, n)
			WHERE correlation_id <> ''
		)
		SELECT k.n, x.locale, x.item_name, x.unit, COALESCE(later.coded_text, x.source_json),
			CASE WHEN x.locale = '' THEN '' ELSE COALESCE(now.coded_text, (t.target_json->'runs')::text, '') END,
			COALESCE(replaced.coded_text, was.coded_text, '')
		FROM k
		CROSS JOIN LATERAL (
			SELECT b.id, b.item_name, COALESCE(NULLIF(b.source_id, ''), b.id) AS unit, b.source_json, COALESCE(l.locale, '') AS locale, f.first
			FROM (
				SELECT MIN((CASE c.change_type WHEN 'source_modified' THEN 0 WHEN 'target_modified' THEN 1 WHEN 'source_added' THEN 2 ELSE 3 END)::bigint * $5 + c.seq) AS first
				FROM change_log c
				WHERE c.project_id = k.project_id AND c.stream = k.stream AND c.correlation_id = k.correlation_id
				  AND c.change_type IN ('source_modified', 'target_modified', 'source_added', 'target_added')
				  AND ($6::text[] IS NULL OR c.block_id = ANY($6::text[]))
				GROUP BY c.block_id ORDER BY 1 LIMIT 4 * $4::int
			) f
			JOIN change_log l ON l.seq = f.first % $5
			JOIN blocks b ON b.project_id = l.project_id AND b.stream = l.stream AND b.id = l.block_id
			ORDER BY f.first LIMIT $4
		) x
		LEFT JOIN translations t ON t.project_id = k.project_id AND t.stream = k.stream AND t.block_id = x.id AND t.locale = x.locale
		LEFT JOIN LATERAL (
			SELECT h.id, h.coded_text FROM block_history h
			WHERE h.project_id = k.project_id AND h.stream = k.stream AND h.block_id = x.id AND h.locale = x.locale
			  AND h.correlation_id = k.correlation_id AND h.change_type IN `+contentHistoryTypes+`
			ORDER BY h.id DESC LIMIT 1
		) now ON TRUE
		LEFT JOIN LATERAL (
			SELECT h.coded_text FROM block_history h
			WHERE h.project_id = k.project_id AND h.stream = k.stream AND h.block_id = x.id AND h.locale = x.locale
			  AND h.change_type IN `+contentHistoryTypes+` AND h.id < now.id
			ORDER BY h.id DESC LIMIT 1
		) was ON TRUE
		LEFT JOIN LATERAL (
			SELECT h.id, h.coded_text FROM block_history h
			WHERE x.locale = '' AND h.project_id = k.project_id AND h.stream = k.stream AND h.block_id = x.id AND h.locale = ''
			  AND h.correlation_id = k.correlation_id AND h.change_type = '`+historySourceReplaced+`'
			ORDER BY h.id LIMIT 1
		) replaced ON TRUE
		LEFT JOIN LATERAL (
			SELECT h.coded_text FROM block_history h
			JOIN change_log l ON l.seq = x.first % $5
			WHERE x.locale = '' AND h.project_id = k.project_id AND h.stream = k.stream AND h.block_id = x.id AND h.locale = ''
			  AND h.change_type = '`+historySourceReplaced+`' AND h.correlation_id <> k.correlation_id
			  AND h.created_at > l.logged_at AND h.id > COALESCE(replaced.id, 0)
			ORDER BY h.id LIMIT 1
		) later ON TRUE
		ORDER BY k.n, x.first`,
		projects, streams, ids, per, int64(1)<<50, blocks)
	if err != nil {
		return nil, fmt.Errorf("texts of pushes: %w", err)
	}
	return scanWorkedTexts(rows)
}

func scanWorkedTexts(rows *sql.Rows) ([]platstore.WorkedText, error) {
	defer rows.Close()
	var out []platstore.WorkedText
	for rows.Next() {
		var n int
		var t platstore.WorkedText
		var source, now, was string
		if err := rows.Scan(&n, &t.Locale, &t.ItemName, &t.Unit, &source, &now, &was); err != nil {
			return nil, fmt.Errorf("scan worked text: %w", err)
		}
		t.Ref, t.Source = n-1, UnmarshalSourceRuns(source)
		for _, w := range []struct {
			raw string
			to  *[]model.Run
		}{{now, &t.Text}, {was, &t.Was}} {
			if w.raw == "" {
				continue
			}
			if err := json.Unmarshal([]byte(w.raw), w.to); err != nil {
				return nil, fmt.Errorf("decode a wording of %s %s: %w", t.ItemName, t.Unit, err)
			}
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
