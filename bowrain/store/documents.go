package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/passage"
)

var _ platstore.DocumentLister = (*PostgresStore)(nil)

// pgShownPath is the path item i is shown under.
const pgShownPath = `COALESCE(NULLIF(i.properties::jsonb->>'` + platstore.ItemPropSourcePath + `', ''), i.name)`

// ListDocuments implements platstore.DocumentLister. One statement finds the
// documents and counts, so the page and its numbers agree.
func (s *PostgresStore) ListDocuments(ctx context.Context, q platstore.DocumentQuery) (platstore.DocumentPage, error) {
	defer observe.StartSpan(ctx, "db.query", "store.ListDocuments")()

	q.Stream = storeutil.DefaultStream(q.Stream)
	var none platstore.DocumentPage
	args := []any{q.ProjectID, q.Stream}
	bind := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	live := []string{`i.project_id = $1`, `i.stream = $2`, `i.` + itemIsLive}
	if q.Collections != nil {
		live = append(live, `COALESCE(i.collection_id, '') = ANY(`+bind(q.Collections)+`)`)
	}
	for _, word := range q.Words {
		live = append(live, `strpos(lower(`+pgShownPath+`), lower(`+bind(word)+`)) > 0`)
	}
	found := `SELECT i.name, ` + pgShownPath + ` AS path, i.format, COALESCE(i.collection_id, '') AS collection_id
		FROM items i WHERE ` + strings.Join(live, ` AND `)
	// The texts of the documents found that have a language to be written in.
	texts := `FROM found f JOIN blocks b ON b.project_id = $1 AND b.stream = $2 AND b.item_name = f.name AND b.translatable`
	if len(q.SourceOnly) > 0 {
		texts += ` AND f.collection_id <> ALL(` + bind(q.SourceOnly) + `)`
	}

	stands, kept := `SELECT ''::text AS name, 0 AS texts, 0 AS untranslated, 0 AS waiting, 0 AS rejected, 0 AS failing WHERE FALSE`, "TRUE"
	if q.Locale != "" {
		rejectedNow, err := s.pgRejectedNow(ctx, bind, q.ProjectID, q.Stream, []string{q.Locale}, nil)
		if err != nil {
			return none, err
		}
		locale, failing, verdicts := bind(q.Locale), "FALSE", ""
		if v := q.Verdicts; v != nil {
			own, err := json.Marshal(v.CollectionGates)
			if err != nil {
				return none, fmt.Errorf("name the gate of each collection: %w", err)
			}
			verdicts, failing = pgFailing(locale), pgFails(`COALESCE(`+bind(string(own))+`::jsonb->>f.collection_id, `+bind(v.Gate)+`)`)
		}
		stands = `SELECT f.name, count(*) FILTER (WHERE ` + storeutil.PgAsksForTranslation + `) AS texts,
				count(*) FILTER (WHERE ` + storeutil.PgAsksForTranslation + ` AND ` + pgUnwritten + `) AS untranslated,
				count(*) FILTER (WHERE ` + pgAwaits + `) AS waiting, count(*) FILTER (WHERE ` + rejectedNow + `) AS rejected,
				count(*) FILTER (WHERE ` + failing + `) AS failing
			` + texts + `
			LEFT JOIN translations t ON t.project_id = b.project_id AND t.stream = b.stream AND t.block_id = b.id AND t.locale = ` + locale + verdicts + `
			GROUP BY f.name`
	}
	switch q.Standing {
	case "":
	case passage.StandingUntranslated, passage.StandingWaiting, passage.StandingRejected, passage.StandingFailing:
		if q.Locale == "" {
			return none, fmt.Errorf("a document stands %s in a language, and none is named", q.Standing)
		}
		kept = `f.name IN (SELECT name FROM stands WHERE ` + string(q.Standing) + ` > 0)`
	default:
		return none, fmt.Errorf("a translation stands in no way called %q", q.Standing)
	}

	query := `WITH found AS MATERIALIZED (` + found + `), stands AS MATERIALIZED (` + stands + `),
			kept AS MATERIALIZED (SELECT f.* FROM found f WHERE ` + kept + `),
			waits AS (SELECT t.locale, count(*) AS n ` + texts + `
				JOIN translations t ON t.project_id = b.project_id AND t.stream = b.stream AND t.block_id = b.id
				WHERE ` + pgAwaits + ` GROUP BY t.locale)
		SELECT (SELECT count(*) FROM kept),
			(SELECT COALESCE(min(path COLLATE "C"), '') FROM kept), (SELECT COALESCE(max(path COLLATE "C"), '') FROM kept),
			(SELECT COALESCE(json_object_agg(locale, n), '{}')::text FROM waits),
			(SELECT json_build_object('all', COALESCE(sum(texts), 0), 'untranslated', COALESCE(sum(untranslated), 0),
				'waiting', COALESCE(sum(waiting), 0), 'rejected', COALESCE(sum(rejected), 0),
				'failing', COALESCE(sum(failing), 0))::text FROM stands),
			(SELECT COALESCE(json_agg(p), '[]')::text FROM (
				SELECT * FROM kept ORDER BY lower(path) COLLATE "C", name LIMIT ` + bind(q.Limit) + ` OFFSET ` + bind(q.Offset) + `) p)`

	var out platstore.DocumentPage
	var first, last, waiting, counts, page string
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&out.Total, &first, &last, &waiting, &counts, &page); err != nil {
		return none, fmt.Errorf("list the documents of a stream: %w", err)
	}
	for raw, into := range map[string]any{waiting: &out.Waiting, counts: &out.Counts, page: &out.Documents} {
		if err := json.Unmarshal([]byte(raw), into); err != nil {
			return none, fmt.Errorf("read the documents of a stream: %w", err)
		}
	}
	out.Base = sharedFolder(first, last)

	names := make([]string, len(out.Documents))
	for i, d := range out.Documents {
		names[i] = d.Name
	}
	totals, err := s.countItems(ctx, q.ProjectID, q.Stream, names)
	if err != nil {
		return none, err
	}
	for i := range out.Documents {
		d := &out.Documents[i]
		d.Texts, d.Words = totals[d.Name].translatable, totals[d.Name].Words
	}
	return out, nil
}

// sharedFolder is the folder that holds every path between first and last in
// byte order, with its slash.
func sharedFolder(first, last string) string {
	n := 0
	for n < len(first) && n < len(last) && first[n] == last[n] {
		n++
	}
	return first[:strings.LastIndexByte(first[:n], '/')+1]
}

// CountStandings implements platstore.DocumentLister.
func (s *PostgresStore) CountStandings(ctx context.Context, projectID, stream string, items, locales []string) (map[string]map[string]platstore.TranslationStandings, error) {
	defer observe.StartSpan(ctx, "db.query", "store.CountStandings")()

	stream = storeutil.DefaultStream(stream)
	out := map[string]map[string]platstore.TranslationStandings{}
	if len(items) == 0 || len(locales) == 0 {
		return out, nil
	}
	args := []any{projectID, stream, items, locales}
	bind := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	rejectedNow, err := s.pgRejectedNow(ctx, bind, projectID, stream, locales, items)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT b.item_name, t.locale, count(*) FILTER (WHERE `+storeutil.PgAsksForTranslation+` AND NOT (`+pgUnwritten+`)),
			count(*) FILTER (WHERE `+pgAwaits+`), count(*) FILTER (WHERE `+rejectedNow+`)
		 FROM blocks b
		 JOIN translations t ON t.project_id = b.project_id AND t.stream = b.stream AND t.block_id = b.id
		 WHERE b.project_id = $1 AND b.stream = $2 AND b.item_name = ANY($3) AND b.translatable AND t.locale = ANY($4)
		 GROUP BY 1, 2`, args...)
	if err != nil {
		return nil, fmt.Errorf("count where translations stand: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var item, locale string
		var n platstore.TranslationStandings
		if err := rows.Scan(&item, &locale, &n.Translated, &n.Waiting, &n.Rejected); err != nil {
			return nil, fmt.Errorf("scan where translations stand: %w", err)
		}
		if out[item] == nil {
			out[item] = map[string]platstore.TranslationStandings{}
		}
		out[item][locale] = n
	}
	return out, rows.Err()
}
