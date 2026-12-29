package store

import (
	"context"
	"fmt"
	"slices"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

var _ platstore.UntranslatedReader = (*PostgresStore)(nil)

// ListUntranslated implements platstore.UntranslatedReader. It reads the
// translations of the languages once and the blocks once, whatever their
// number.
func (s *PostgresStore) ListUntranslated(ctx context.Context, projectID, stream string, languages []string) ([]platstore.UntranslatedUnit, error) {
	return listUntranslated(ctx, s.db, projectID, storeutil.DefaultStream(stream), languages)
}

func listUntranslated(ctx context.Context, q Runner, projectID, stream string, languages []string) ([]platstore.UntranslatedUnit, error) {
	defer observe.StartSpan(ctx, "db.query", "store.ListUntranslated")()
	var asked []string
	for _, l := range languages {
		if !slices.Contains(asked, l) {
			asked = append(asked, l)
		}
	}
	if len(asked) == 0 {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx,
		`WITH held AS (
			SELECT block_id, array_agg(locale) AS locales FROM translations
			WHERE project_id = $1 AND stream = $2 AND locale = ANY($3) GROUP BY block_id)
		 SELECT b.item_name, COALESCE(NULLIF(b.source_id, ''), b.id),
			array_to_string(ARRAY(SELECT l FROM unnest($3::text[]) WITH ORDINALITY a(l, n)
				WHERE l <> ALL(COALESCE(h.locales, '{}')) ORDER BY n), E'\n')
		 FROM blocks b LEFT JOIN held h ON h.block_id = b.id
		 WHERE b.project_id = $1 AND b.stream = $2 AND COALESCE(cardinality(h.locales), 0) < cardinality($3::text[])
			AND `+storeutil.PgAsksForTranslation+`
		 ORDER BY b.item_name, 2`,
		projectID, stream, asked)
	if err != nil {
		return nil, fmt.Errorf("list the texts without a translation: %w", err)
	}
	defer rows.Close()
	var out []platstore.UntranslatedUnit
	for rows.Next() {
		var u platstore.UntranslatedUnit
		var lacks string
		if err := rows.Scan(&u.ItemName, &u.Unit, &lacks); err != nil {
			return nil, fmt.Errorf("read a text without a translation: %w", err)
		}
		u.Languages = strings.Split(lacks, "\n")
		out = append(out, u)
	}
	return out, rows.Err()
}
