package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

var _ platstore.WordingReader = (*PostgresStore)(nil)

// HadWordings implements platstore.WordingReader from the block history, which
// keeps the text of every translation a write brought.
func (s *PostgresStore) HadWordings(ctx context.Context, projectID, stream, language string, asked []venue.AskedWording) ([]bool, error) {
	had := make([]bool, len(asked))
	if len(asked) == 0 {
		return had, nil
	}
	texts, err := s.wordingsOfTexts(ctx, projectID, stream, language, asked)
	if err != nil {
		return nil, err
	}
	for i, a := range asked {
		t := texts[[2]string{a.Item, a.Unit}]
		had[i] = t.unknown || t.hashes[a.Hash]
	}
	return had, nil
}

// textWordings are the wordings a text has had in a language.
type textWordings struct {
	hashes map[string]bool
	// unknown is set for a text with a translation the history doesn't have.
	// It was stored before the history was kept, so no wording can be called
	// new to the server.
	unknown bool
}

// wordingsOfTexts reads what the history has of the texts asked names, on stream
// and those it took its content over from, or on any for no stream. The source
// wordings of a text count too: a file holds the source where it had no
// translation.
func (s *PostgresStore) wordingsOfTexts(ctx context.Context, projectID, stream, language string, asked []venue.AskedWording) (map[[2]string]textWordings, error) {
	items, units := make([]string, len(asked)), make([]string, len(asked))
	for i, a := range asked {
		items[i], units[i] = a.Item, a.Unit
	}
	streams := []string{}
	if stream != "" {
		from, err := takenOverFrom(ctx, s.db, projectID, stream)
		if err != nil {
			return nil, err
		}
		streams = append(historyStreams(stream), from...)
	}
	// The query is planned each time, for the number of texts asked about. A
	// stored plan is made for a few, and reads the whole project for each of
	// thousands.
	rows, err := s.db.QueryContext(ctx,
		`WITH texts AS (
			SELECT DISTINCT b.item_name, COALESCE(NULLIF(b.source_id, ''), b.id) AS unit, b.id
			FROM blocks b JOIN unnest($3::text[], $4::text[]) AS a(item, unit)
				ON b.item_name = a.item AND COALESCE(NULLIF(b.source_id, ''), b.id) = a.unit
			WHERE b.project_id = $1)
		 SELECT x.item_name, x.unit, 'history', h.coded_text, h.text FROM texts x JOIN block_history h ON h.block_id = x.id
			WHERE h.project_id = $1 AND h.locale = $2 AND h.change_type IN `+contentHistoryTypes+`
			AND (cardinality($5::text[]) = 0 OR h.stream = ANY($5::text[]))
		 UNION ALL SELECT x.item_name, x.unit, 'source', h.coded_text, '' FROM texts x JOIN block_history h ON h.block_id = x.id
			WHERE h.project_id = $1 AND h.locale = '' AND h.change_type = '`+historySourceReplaced+`'
		 UNION ALL SELECT x.item_name, x.unit, 'source', b.source_json, '' FROM texts x JOIN blocks b ON b.id = x.id
			WHERE b.project_id = $1
		 UNION ALL SELECT x.item_name, x.unit, 'held', '', t.text FROM texts x JOIN translations t ON t.block_id = x.id
			WHERE t.project_id = $1 AND t.locale = $2 AND t.text <> ''
			AND (cardinality($5::text[]) = 0 OR t.stream = ANY($5::text[]))`,
		pgx.QueryExecModeExec, projectID, language, items, units, streams)
	if err != nil {
		return nil, fmt.Errorf("read the wordings of the texts asked about: %w", err)
	}
	defer rows.Close()
	out := map[[2]string]textWordings{}
	recorded := map[[2]string]bool{}
	held := map[[2]string]bool{}
	for rows.Next() {
		var item, unit, kind, coded, text string
		if err := rows.Scan(&item, &unit, &kind, &coded, &text); err != nil {
			return nil, fmt.Errorf("read a wording: %w", err)
		}
		at := [2]string{item, unit}
		switch kind {
		case "history":
			recorded[at] = true
		case "held":
			held[at] = true
		}
		if out[at].hashes == nil {
			out[at] = textWordings{hashes: map[string]bool{}}
		}
		if text != "" {
			out[at].hashes[venue.WordingHash(text)] = true
		}
		// A character reference is a code in the runs. A client reads it as the
		// character.
		if runs := UnmarshalSourceRuns(coded); len(runs) > 0 {
			out[at].hashes[venue.WordingHash(model.RunsReadText(runs))] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the wordings of the texts asked about: %w", err)
	}
	for at := range held {
		if !recorded[at] {
			out[at] = textWordings{hashes: out[at].hashes, unknown: true}
		}
	}
	return out, nil
}

// EachWording implements platstore.WordingReader.
func (s *PostgresStore) EachWording(ctx context.Context, projectID, language string, fn func(text string) error) error {
	rows, err := s.db.QueryContext(ctx,
		`SELECT text FROM block_history WHERE project_id = $1 AND locale = $2 AND change_type IN `+contentHistoryTypes+`
		 UNION ALL SELECT text FROM translations WHERE project_id = $1 AND locale = $2`,
		projectID, language)
	if err != nil {
		return fmt.Errorf("read the translations of the project: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return fmt.Errorf("read a translation of the project: %w", err)
		}
		if err := fn(text); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read the translations of the project: %w", err)
	}
	return nil
}
