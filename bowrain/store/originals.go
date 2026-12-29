package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/venue"
)

// EachOriginal joins the originals to three sets the database computes from the
// translations, the decisions and the annotations of the stream ($1, $2). Each
// is a whole set, so the read plans as one (storage.WholeSetRead).
//
// The first set counts the languages ($3) an original has a translation with
// text in. A translation of placeholders alone has none, so its original is
// open and the caller reads it. min and max of the recorded revisions are both
// the original's own exactly when every translation was made from it. OFFSET 0
// keeps the planner from sorting the rows with the translations in them, which
// it would write to disk.
//
// The second is the units with a decision that can make a draft due: one about
// another original, or a rejection, where no draft was made since.
//
// Without a language ($4 is 0) no draft can be due, and the first two sets are
// empty without a read of either table.
func (s *PostgresStore) EachOriginal(ctx context.Context, query platstore.OriginalsQuery, fn func(sb *venue.StoredBlock, at platstore.OriginalState) error) error {
	defer observe.StartSpan(ctx, "db.query", "store.EachOriginal")()

	languages, all := query.LanguageKeys()
	args := []any{query.ProjectID, storeutil.DefaultStream(query.Stream), languages, all, storeutil.WhiteSpace}
	items := ""
	if query.Items != nil {
		items = ` AND b.item_name = ANY($6)`
		args = append(args, query.Items)
	}
	return storage.WholeSetRead(ctx, s.db.DB, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx,
			`SELECT `+storedBlockColumns+`,
				COALESCE(w.languages, 0) < $4 OR o.id IS NOT NULL
					OR COALESCE(w.first_rev <> b.source_revision OR w.last_rev <> b.source_revision, FALSE),
				b.position, COALESCE(n.annotations::text, '')
			 FROM blocks b
			 LEFT JOIN (
				SELECT t.block_id, count(*) FILTER (WHERE t.written) AS languages, min(t.rev) AS first_rev, max(t.rev) AS last_rev
				FROM (
					SELECT t.block_id, t.locale = ANY($3) AND btrim(t.text, $5) <> '' AS written,
						NULLIF(t.target_json->'derived'->>'rev', '') AS rev
					FROM translations t
					WHERE $4 > 0 AND t.project_id = $1 AND t.stream = $2 AND split_part(t.locale, ';', 1) = ANY($3)
					OFFSET 0) t
				GROUP BY t.block_id) w ON w.block_id = b.id
			 LEFT JOIN (
				SELECT DISTINCT b.id FROM unit_decisions d
				JOIN blocks b ON b.project_id = d.project_id AND b.stream = d.stream
					AND b.item_name = d.item_name AND b.source_id = d.unit
				WHERE $4 > 0 AND d.project_id = $1 AND d.stream = $2 AND NOT `+pgDraftCurrent+`
					AND (d.review_state = '`+venue.ReviewStateRejected+`' OR `+pgBasisStale+`)) o ON o.id = b.id
			 LEFT JOIN (
				SELECT a.block_id, jsonb_object_agg(a.kind, a.payload::text) AS annotations FROM annotations a
				WHERE a.project_id = $1 AND a.stream = $2 GROUP BY a.block_id) n ON n.block_id = b.id
			 WHERE b.project_id = $1 AND b.stream = $2 AND b.translatable`+items, args...)
		if err != nil {
			return fmt.Errorf("read originals: %w", err)
		}
		defer rows.Close()
		return ScanOriginals(rows, scanStoredBlockPg, fn)
	})
}

// ScanOriginals hands fn each row of an EachOriginal query. scan reads the
// columns of the block. The SQLite store reads its rows through it too.
func ScanOriginals(rows *sql.Rows, scan func(row storage.Scanner) (*venue.StoredBlock, error), fn func(sb *venue.StoredBlock, at platstore.OriginalState) error) error {
	for rows.Next() {
		var at platstore.OriginalState
		var annotations string
		sb, err := scan(withMore{rows, []any{&at.Open, &at.Position, &annotations}})
		if err != nil {
			return err
		}
		if annotations != "" {
			var stored map[string]string
			if err := json.Unmarshal([]byte(annotations), &stored); err != nil {
				return fmt.Errorf("read the annotations of block %s: %w", sb.Block.ID, err)
			}
			for kind, payload := range stored {
				ann, err := deserializeSingleAnnotation(kind, []byte(payload))
				if err != nil {
					return fmt.Errorf("deserialize annotation block=%s kind=%s: %w", sb.Block.ID, kind, err)
				}
				sb.Block.SetAnno(kind, ann)
			}
		}
		if err := fn(sb, at); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read originals: %w", err)
	}
	return nil
}

// withMore scans a row that has more columns after the ones its reader knows.
type withMore struct {
	row  storage.Scanner
	more []any
}

func (w withMore) Scan(dest ...any) error { return w.row.Scan(append(dest, w.more...)...) }
