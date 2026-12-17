package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
)

var _ platstore.ReviewPlanCounter = (*PostgresStore)(nil)

// CountReviewPlanByLocale implements platstore.ReviewPlanCounter.
//
// The deck's waiting translations are read once, with the rows beside each
// one, into a materialized table, and the three answers are computed from
// it: the counts of each part of the split, the rules behind groupRank and
// the pages. Each answer keeps the predicate and the order of the query it
// stands for (CountReviewDeckByLocale, CountReviewDeckRulesByLocale,
// ListReviewDeckPagesByLocale), applied to that table: every row those
// queries read is a waiting translation.
//
// The read runs as a whole-set read: it joins every waiting translation of a
// language to its block, pre-review, decision and facts, which hash joins
// answer in one pass. Planned from the statistics alone, it probes four
// indexes per translation, about three times as long.
func (s *PostgresStore) CountReviewPlanByLocale(ctx context.Context, q platstore.ReviewDeckQuery, locales []string, split platstore.ReviewPlanSplit, groupRank, ruleLimit, pageLimit int) (map[string]platstore.ReviewPlanLanguage, error) {
	if q.CollectionID != nil {
		return nil, errors.New("count review plan: a plan counts the whole deck, not one collection")
	}
	query, args := reviewPlanQuery(q, locales, split, groupRank, ruleLimit, pageLimit)
	var countsJSON, rulesJSON, pagesJSON []byte
	err := storage.WholeSetRead(ctx, s.db.DB, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, query, args...).Scan(&countsJSON, &rulesJSON, &pagesJSON)
	})
	if err != nil {
		return nil, fmt.Errorf("count review plan: %w", err)
	}
	return reviewPlanLanguages(locales, split, countsJSON, rulesJSON, pagesJSON)
}

// reviewPlanQuery is CountReviewPlanByLocale's query and its arguments.
func reviewPlanQuery(q platstore.ReviewDeckQuery, locales []string, split platstore.ReviewPlanSplit, groupRank, ruleLimit, pageLimit int) (string, []any) {
	scope, args := reviewDeckLocalesArgs(q, locales)
	prio, args := reviewDeckPriority(q, args)
	// part is true for a row the Open part counts. With one part, that part
	// holds every row.
	var part string
	switch {
	case split.Rest && split.Open:
		args = append(args, split.Every)
		part = fmt.Sprintf(`(coll = ANY($%d))`, len(args))
	case split.Open:
		part = `true`
	default:
		part = `false`
	}
	args = append(args, groupRank)
	rank := len(args)
	args = append(args, ruleLimit)
	rules := len(args)
	args = append(args, pageLimit)
	pages := len(args)

	query := `WITH x AS MATERIALIZED (
		SELECT t.locale, b.id, b.item_name, b.position, COALESCE(i.collection_id, '') AS coll,
			COALESCE(b.properties::jsonb->>'component', '') AS component, ` + prio + ` AS prio,
			(CASE WHEN b.source_revision = '' THEN b.id ELSE b.source_revision END) AS same_source, t.text AS same_text,
			` + reviewDeckFresh + ` AS fresh, f.group_rank, COALESCE(f.failing, 0) AS failing, f.rules` +
		reviewDeckFrom + scope + reviewDeckWaiting + `
	),
	d AS (
		SELECT locale, id, item_name, position, coll, component, prio, same_source, same_text, rules,
			CASE WHEN fresh THEN group_rank ELSE -1 END AS rank,
			COALESCE(fresh AND failing > 0, false) AS failing,
			COALESCE(fresh AND group_rank = $` + strconv.Itoa(rank) + `, false) AS in_group,
			` + part + ` AS open
		FROM x
	),
	c AS (
		SELECT locale, open, rank, count(*) AS n FROM (
			SELECT DISTINCT ON (locale, open, same_source, same_text) locale, open, rank FROM d
			ORDER BY locale, open, same_source, same_text, (rank < 0), prio, rank) y
		GROUP BY locale, open, rank
	),
	r AS (
		SELECT locale, key, rule, subject, message, concept_id, fails, n, place FROM (
			SELECT y.locale, e->>'key' AS key, MIN(COALESCE(e->>'rule', '')) AS rule,
			MIN(COALESCE(e->>'subject', '')) AS subject, MIN(COALESCE(e->>'message', '')) AS message,
			MAX(COALESCE(e->>'concept_id', '')) AS concept_id,
			COALESCE(BOOL_OR((e->>'fails')::boolean), FALSE) AS fails, SUM(COALESCE((e->>'count')::integer, 0)) AS n,
			row_number() OVER (PARTITION BY y.locale ORDER BY SUM(COALESCE((e->>'count')::integer, 0)) DESC, e->>'key') AS place
			FROM (SELECT DISTINCT ON (locale, same_source, same_text) locale, rules FROM d WHERE in_group
				ORDER BY locale, same_source, same_text, prio, item_name, position, id) y
			CROSS JOIN LATERAL jsonb_array_elements(y.rules) e
			WHERE COALESCE(e->>'key', '') <> ''
			GROUP BY y.locale, e->>'key') z
		WHERE place <= $` + strconv.Itoa(rules) + `
	),
	p AS (
		SELECT locale, item_name, coll, component, prio, waiting, findings, first_block, place FROM (
			SELECT locale, item_name, coll, component, prio, count(*) AS waiting,
			count(*) FILTER (WHERE failing) AS findings,
			(array_agg(id ORDER BY position, id))[1] AS first_block,
			row_number() OVER (PARTITION BY locale ORDER BY prio, item_name, min(position), component) AS place
			FROM d GROUP BY locale, item_name, coll, component, prio) z
		WHERE place <= $` + strconv.Itoa(pages) + `
	)
	SELECT
		(SELECT COALESCE(json_agg(json_build_array(locale, open, rank, n)), '[]') FROM c),
		(SELECT COALESCE(json_agg(json_build_array(locale, key, rule, subject, message, concept_id, fails, n) ORDER BY locale, place), '[]') FROM r),
		(SELECT COALESCE(json_agg(json_build_array(locale, item_name, coll, component, prio, waiting, findings, first_block) ORDER BY locale, place), '[]') FROM p)`
	return query, args
}

// reviewPlanLanguages reads reviewPlanQuery's three columns into each
// language's counts.
func reviewPlanLanguages(locales []string, split platstore.ReviewPlanSplit, countsJSON, rulesJSON, pagesJSON []byte) (map[string]platstore.ReviewPlanLanguage, error) {
	out := make(map[string]platstore.ReviewPlanLanguage, len(locales))
	for _, loc := range locales {
		var l platstore.ReviewPlanLanguage
		if split.Rest {
			l.Rest = platstore.ReviewDeckCounts{ByRank: map[int]int{}}
		}
		if split.Open {
			l.Open = platstore.ReviewDeckCounts{ByRank: map[int]int{}}
		}
		out[loc] = l
	}

	var counts []struct {
		Locale string
		Open   bool
		Rank   int
		N      int
	}
	if err := decodeRows(countsJSON, &counts, func(i int) []any {
		return []any{&counts[i].Locale, &counts[i].Open, &counts[i].Rank, &counts[i].N}
	}); err != nil {
		return nil, fmt.Errorf("count review plan: read the counts: %w", err)
	}
	for _, c := range counts {
		l, ok := out[c.Locale]
		if !ok {
			continue
		}
		dst := &l.Rest
		if c.Open {
			dst = &l.Open
		}
		if dst.ByRank == nil {
			continue
		}
		if c.Rank < 0 {
			dst.Unclassified += c.N
		} else {
			dst.ByRank[c.Rank] += c.N
		}
		out[c.Locale] = l
	}

	var ruleRows []struct {
		Locale string
		T      platstore.RuleTally
	}
	if err := decodeRows(rulesJSON, &ruleRows, func(i int) []any {
		t := &ruleRows[i].T
		return []any{&ruleRows[i].Locale, &t.Key, &t.Rule, &t.Subject, &t.Message, &t.ConceptID, &t.Fails, &t.Count}
	}); err != nil {
		return nil, fmt.Errorf("count review plan: read the rules: %w", err)
	}
	for _, r := range ruleRows {
		if l, ok := out[r.Locale]; ok {
			l.Rules = append(l.Rules, r.T)
			out[r.Locale] = l
		}
	}

	var pageRows []struct {
		Locale string
		P      platstore.ReviewDeckPage
	}
	if err := decodeRows(pagesJSON, &pageRows, func(i int) []any {
		p := &pageRows[i].P
		return []any{&pageRows[i].Locale, &p.ItemName, &p.CollectionID, &p.Component, &p.Priority, &p.Waiting, &p.Findings, &p.FirstBlockID}
	}); err != nil {
		return nil, fmt.Errorf("count review plan: read the pages: %w", err)
	}
	for _, p := range pageRows {
		if l, ok := out[p.Locale]; ok {
			l.Pages = append(l.Pages, p.P)
			out[p.Locale] = l
		}
	}
	return out, nil
}

// decodeRows reads a JSON array of rows, each a JSON array of columns, into
// *dst, a slice it sizes to the rows; fields names where each
// column of row i goes.
func decodeRows[T any](data []byte, dst *[]T, fields func(i int) []any) error {
	var rows [][]json.RawMessage
	if err := json.Unmarshal(data, &rows); err != nil {
		return err
	}
	*dst = make([]T, len(rows))
	for i, row := range rows {
		targets := fields(i)
		if len(row) != len(targets) {
			return fmt.Errorf("row %d has %d columns, want %d", i, len(row), len(targets))
		}
		for j, col := range row {
			if err := json.Unmarshal(col, targets[j]); err != nil {
				return fmt.Errorf("row %d column %d: %w", i, j, err)
			}
		}
	}
	return nil
}
