package store

import (
	"context"
	"fmt"
	"slices"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

var _ platstore.WordingReader = (*PostgresStore)(nil)

// NeverHadWordings implements platstore.WordingReader from the block history,
// which keeps the text of every translation a write brought. It reads the
// history of the texts the wordings belong to first. Only a wording that is not
// in it is looked for in all of the project, which reads every translation into
// the language.
func (s *PostgresStore) NeverHadWordings(ctx context.Context, projectID, language string, asked []venue.AskedWording) ([]bool, error) {
	never := make([]bool, len(asked))
	if len(asked) == 0 {
		return never, nil
	}
	had, err := s.wordingsOfTexts(ctx, projectID, language, asked)
	if err != nil {
		return nil, err
	}
	var rest []string
	for i, a := range asked {
		h := had[[2]string{a.Item, a.Unit}]
		never[i] = !h.unknown && !h.hashes[a.Hash]
		if never[i] {
			rest = append(rest, a.Hash)
		}
	}
	if len(rest) == 0 {
		return never, nil
	}
	elsewhere, err := s.wordingsOfProject(ctx, projectID, language, rest)
	if err != nil {
		return nil, err
	}
	for i, a := range asked {
		never[i] = never[i] && !slices.Contains(elsewhere, a.Hash)
	}
	return never, nil
}

// textWordings are the wordings a text has had in a language.
type textWordings struct {
	hashes map[string]bool
	// unknown is set for a text with a translation the history doesn't have.
	// It was stored before the history was kept, so no wording can be called
	// new to the server.
	unknown bool
}

// wordingsOfTexts reads what the history has of the texts asked names, on any
// stream. The source wordings of a text count too: a file holds the source
// where it had no translation.
func (s *PostgresStore) wordingsOfTexts(ctx context.Context, projectID, language string, asked []venue.AskedWording) (map[[2]string]textWordings, error) {
	items, units := make([]string, len(asked)), make([]string, len(asked))
	for i, a := range asked {
		items[i], units[i] = a.Item, a.Unit
	}
	rows, err := s.db.QueryContext(ctx,
		`WITH texts AS (
			SELECT DISTINCT b.item_name, COALESCE(NULLIF(b.source_id, ''), b.id) AS unit, b.id
			FROM blocks b JOIN unnest($3::text[], $4::text[]) AS a(item, unit)
				ON b.item_name = a.item AND COALESCE(NULLIF(b.source_id, ''), b.id) = a.unit
			WHERE b.project_id = $1)
		 SELECT x.item_name, x.unit, 'history', h.coded_text, h.text FROM texts x JOIN block_history h ON h.block_id = x.id
			WHERE h.project_id = $1 AND h.locale = $2 AND h.change_type IN `+contentHistoryTypes+`
		 UNION ALL SELECT x.item_name, x.unit, 'source', h.coded_text, '' FROM texts x JOIN block_history h ON h.block_id = x.id
			WHERE h.project_id = $1 AND h.locale = '' AND h.change_type = '`+historySourceReplaced+`'
		 UNION ALL SELECT x.item_name, x.unit, 'source', b.source_json, '' FROM texts x JOIN blocks b ON b.id = x.id
			WHERE b.project_id = $1
		 UNION ALL SELECT x.item_name, x.unit, 'held', '', t.text FROM texts x JOIN translations t ON t.block_id = x.id
			WHERE t.project_id = $1 AND t.locale = $2 AND t.text <> ''`,
		projectID, language, items, units)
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

// wordingsOfProject returns those of hashes that some text of the project has had
// as a translation into language, on any stream. The query computes
// venue.WordingHash.
func (s *PostgresStore) wordingsOfProject(ctx context.Context, projectID, language string, hashes []string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT hash FROM (
			SELECT encode(sha256(convert_to(btrim(regexp_replace(
				translate(w.text, $4, repeat(' ', char_length($4))), '  +', ' ', 'g')), 'UTF8')), 'hex') AS hash
			FROM (
				SELECT text FROM block_history WHERE project_id = $1 AND locale = $2 AND change_type IN `+contentHistoryTypes+`
				UNION ALL SELECT text FROM translations WHERE project_id = $1 AND locale = $2) w) had
		 WHERE hash = ANY($3)`,
		projectID, language, hashes, venue.WordingSpaces)
	if err != nil {
		return nil, fmt.Errorf("look for wordings in the project: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, fmt.Errorf("read a wording of the project: %w", err)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
