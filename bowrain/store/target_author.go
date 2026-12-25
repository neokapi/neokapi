package store

import (
	"context"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

var _ platstore.TargetAuthorStore = (*PostgresStore)(nil)

// targetContentChangeTypes are the block_history change types that record a
// translation being written. The same table holds the decision rows the ledger
// files (change_type 'decision', whose author is the decider) and the rows a
// settled projection writes (author 'system'), and neither of those names who
// wrote the wording now under review.
const targetContentChangeTypes = `('target_added', 'target_modified')`

// targetAuthorColumn is who answers for a translation row: the person who
// wrote it by hand, or else the member who directed the tool, agent or push
// that wrote it (directed_by). Empty names nobody: a run or a connector fetch
// wrote it with no acting member.
const targetAuthorColumn = `COALESCE(NULLIF(author, ''), directed_by)`

// targetDirectedColumn is whether the member targetAuthorColumn names
// directed the wording rather than wrote it by hand: an agent, a model or a
// tool wrote it for them. A push sets it only for a write it declares an
// agent's or a tool's, and a row written before the column reads as
// written by hand.
const targetDirectedColumn = `directed`

// latestTargetRows selects, for each pair of a block of $3 and a locale of $4,
// who answers for its current wording on the streams $2 and whether they directed
// it: block_id, locale, who, directed.
//
// The latest content change decides, whoever it names: wording a run or a
// fetch wrote over a person's is no longer that person's. A latest row that
// names nobody changes nothing about who wrote the text it holds, so the
// latest row that names somebody and holds the same text decides instead: an
// import, a fetch or a revert that stores a person's words again leaves them
// theirs, whoever wrote the wording in between. The plain
// text is compared, so a write that records no coded text, or changes only
// inline codes, still leaves the wording theirs.
//
// $5 are the streams whose content $2 took over, the nearest first. A
// translation $2 took over and never changed has no row there, and its text is
// the one the translation holds. The nearest of $5 that names somebody for that
// text decides.
//
// Both lists are arrays: a push asks about every text of its files at once, and
// PostgreSQL takes 65,535 parameters in one statement.
const latestTargetRows = `WITH scope AS (
			SELECT id, block_id, locale, text,
				` + targetAuthorColumn + ` AS who, ` + targetDirectedColumn + ` AS directed,
				(author <> '' OR directed_by <> '') AS attributed,
				CASE WHEN stream = ANY($2::text[]) THEN 0 ELSE array_position($5::text[], stream) END AS far
			FROM block_history
			WHERE project_id = $1 AND stream = ANY($2::text[] || $5::text[])
			  AND change_type IN ` + targetContentChangeTypes + `
			  AND block_id = ANY($3::text[])
			  AND locale = ANY($4::text[])
		), written AS (
			SELECT DISTINCT ON (block_id, locale) block_id, locale, text, who, directed
			FROM scope WHERE far = 0 ORDER BY block_id, locale, id DESC
		), latest AS (
			SELECT * FROM written
			UNION ALL
			SELECT t.block_id, t.locale, t.text, '', FALSE FROM translations t
			WHERE cardinality($5::text[]) > 0 AND t.project_id = $1 AND t.stream = ANY($2::text[])
			  AND t.block_id = ANY($3::text[]) AND t.locale = ANY($4::text[])
			  AND NOT EXISTS (SELECT 1 FROM written w WHERE w.block_id = t.block_id AND w.locale = t.locale)
		), attributed AS (
			SELECT DISTINCT ON (h.block_id, h.locale) h.block_id, h.locale, h.who, h.directed
			FROM scope h JOIN latest l ON l.block_id = h.block_id AND l.locale = h.locale AND h.text = l.text
			WHERE h.attributed
			ORDER BY h.block_id, h.locale, h.far, h.id DESC
		)
		SELECT l.block_id, l.locale,
			CASE WHEN l.who = '' AND a.who IS NOT NULL THEN a.who ELSE l.who END,
			CASE WHEN l.who = '' AND a.who IS NOT NULL THEN a.directed ELSE l.directed END
		FROM latest l LEFT JOIN attributed a ON a.block_id = l.block_id AND a.locale = l.locale`

// takenOverFrom are the streams a stream took its content over from, the
// nearest first and main last: its parent, the parent of that, and so on. Main
// took over none.
func takenOverFrom(ctx context.Context, q Runner, projectID, stream string) ([]string, error) {
	stream = storeutil.DefaultStream(stream)
	if stream == mainStream {
		return []string{}, nil
	}
	rows, err := q.QueryContext(ctx, `WITH RECURSIVE line AS (
			SELECT name, parent, 0 AS far FROM streams WHERE project_id = $1 AND name = $2
			UNION
			SELECT s.name, s.parent, line.far + 1 FROM line JOIN streams s ON s.project_id = $1 AND s.name = line.parent
		) CYCLE name SET again USING path
		SELECT name FROM line WHERE far > 0 AND NOT again AND name <> $3 ORDER BY far`, projectID, stream, mainStream)
	if err != nil {
		return nil, fmt.Errorf("read which streams %q took its content over from: %w", stream, err)
	}
	names, err := storage.ScanRows(rows, func(sc storage.Scanner) (string, error) {
		var name string
		err := sc.Scan(&name)
		return name, err
	})
	if err != nil {
		return nil, fmt.Errorf("read which streams %q took its content over from: %w", stream, err)
	}
	return append(names, historyStreams(mainStream)...), nil
}

// LastTargetAuthors returns who answers for the current wording of each
// (block, locale) target (latestTargetRows). The whole batch travels in one
// query so a bulk approval costs one round trip rather than one per block.
func (s *PostgresStore) LastTargetAuthors(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]string, error) {
	return lastTargetAuthorsOn(ctx, s.db, projectID, stream, blockIDs, locales)
}

// lastTargetAuthorsOn is LastTargetAuthors on q, which is the pool or one
// transaction.
func lastTargetAuthorsOn(ctx context.Context, q Runner, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]string, error) {
	out := map[platstore.TargetRef]string{}
	if len(blockIDs) == 0 || len(locales) == 0 {
		return out, nil
	}
	from, err := takenOverFrom(ctx, q, projectID, stream)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, latestTargetRows, projectID, historyStreams(stream), blockIDs, locales, from)
	if err != nil {
		return nil, fmt.Errorf("query last target authors: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref platstore.TargetRef
		var author string
		var directed bool
		if err := rows.Scan(&ref.BlockID, &ref.Locale, &author, &directed); err != nil {
			return nil, fmt.Errorf("scan last target author: %w", err)
		}
		if author != "" {
			out[ref] = author
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate last target authors: %w", err)
	}
	return out, nil
}

// DirectedTargets implements platstore.TargetAuthorStore.
func (s *PostgresStore) DirectedTargets(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]bool, error) {
	out := map[platstore.TargetRef]bool{}
	if len(blockIDs) == 0 || len(locales) == 0 {
		return out, nil
	}
	from, err := takenOverFrom(ctx, s.db, projectID, stream)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, latestTargetRows, projectID, historyStreams(stream), blockIDs, locales, from)
	if err != nil {
		return nil, fmt.Errorf("query directed targets: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref platstore.TargetRef
		var answers string
		var directed bool
		if err := rows.Scan(&ref.BlockID, &ref.Locale, &answers, &directed); err != nil {
			return nil, fmt.Errorf("scan directed target: %w", err)
		}
		if answers != "" {
			out[ref] = directed
		}
	}
	return out, rows.Err()
}

// RecordSelfReview implements platstore.TargetAuthorStore.
func (s *PostgresStore) RecordSelfReview(ctx context.Context, projectID, stream, blockID, locale, member, text string) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO block_history (project_id, stream, block_id, locale, change_type, text, author)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		projectID, storeutil.DefaultStream(stream), blockID, locale, platstore.HistorySelfReview, text, member); err != nil {
		return fmt.Errorf("record the self-review of %s/%s: %w", blockID, locale, err)
	}
	return nil
}

// SelfReviews implements platstore.TargetAuthorStore.
func (s *PostgresStore) SelfReviews(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]platstore.SelfReview, error) {
	out := map[platstore.TargetRef]platstore.SelfReview{}
	if len(blockIDs) == 0 || len(locales) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT ON (block_id, locale) block_id, locale, author, created_at, text
		FROM block_history
		WHERE project_id = $1 AND stream = $2 AND change_type = $3
		  AND block_id = ANY($4::text[]) AND locale = ANY($5::text[])
		ORDER BY block_id, locale, id DESC`,
		projectID, storeutil.DefaultStream(stream), platstore.HistorySelfReview, blockIDs, locales)
	if err != nil {
		return nil, fmt.Errorf("query self-reviews: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref platstore.TargetRef
		var sr platstore.SelfReview
		if err := rows.Scan(&ref.BlockID, &ref.Locale, &sr.By, &sr.At, &sr.Text); err != nil {
			return nil, fmt.Errorf("scan self-review: %w", err)
		}
		out[ref] = sr
	}
	return out, rows.Err()
}
