package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/contextnav"
)

var _ platstore.ItemCoordinateStore = (*PostgresStore)(nil)

// ReplaceItemCoordinates implements platstore.ItemCoordinateStore. Every file
// holds the row with the empty axis, so a file at the project default point,
// which sits on no axis, is still a file the rows hold.
func (s *PostgresStore) ReplaceItemCoordinates(ctx context.Context, projectID, stream, digest string, files []contextnav.FileCoordinates) error {
	stream = storeutil.DefaultStream(stream)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("replace the coordinates of project %s: %w", projectID, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM item_coordinates WHERE project_id = $1 AND stream = $2`, projectID, stream); err != nil {
		return fmt.Errorf("replace the coordinates of project %s: %w", projectID, err)
	}
	var collections, documents, axes, values []string
	for _, f := range files {
		collections, documents, axes, values = append(collections, f.Collection), append(documents, f.Document), append(axes, ""), append(values, "")
		for axis, value := range f.Coordinates {
			collections, documents, axes, values = append(collections, f.Collection), append(documents, f.Document), append(axes, axis), append(values, value)
		}
	}
	// One statement per thousand rows: unnest takes the columns as arrays,
	// so a project of any size inserts in a few round trips.
	const batch = 1000
	for lo := 0; lo < len(axes); lo += batch {
		hi := min(lo+batch, len(axes))
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO item_coordinates (project_id, stream, collection, document, axis, value)
			SELECT $1, $2, c, d, a, v FROM unnest($3::text[], $4::text[], $5::text[], $6::text[]) AS r(c, d, a, v)
			ON CONFLICT (project_id, stream, collection, document, axis) DO UPDATE SET value = EXCLUDED.value`,
			projectID, stream, collections[lo:hi], documents[lo:hi], axes[lo:hi], values[lo:hi]); err != nil {
			return fmt.Errorf("replace the coordinates of project %s: %w", projectID, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO item_coordinate_state (project_id, stream, digest) VALUES ($1, $2, $3)
		ON CONFLICT (project_id, stream) DO UPDATE SET digest = EXCLUDED.digest, refreshed_at = NOW()`,
		projectID, stream, digest); err != nil {
		return fmt.Errorf("record the coordinates digest of project %s: %w", projectID, err)
	}
	return tx.Commit()
}

// ItemCoordinateIndex implements platstore.ItemCoordinateStore.
func (s *PostgresStore) ItemCoordinateIndex(projectID, stream string) contextnav.CoordinateIndex {
	return pgCoordinates{db: s.db.DB, projectID: projectID, stream: storeutil.DefaultStream(stream)}
}

// pgCoordinates reads one stream's coordinate rows (contextnav.CoordinateIndex).
type pgCoordinates struct {
	db        *sql.DB
	projectID string
	stream    string
}

func (c pgCoordinates) CoordinateState(ctx context.Context) (string, int, error) {
	var digest string
	var files int
	err := c.db.QueryRowContext(ctx, `
		SELECT COALESCE((SELECT digest FROM item_coordinate_state WHERE project_id = $1 AND stream = $2), ''),
		       (SELECT COUNT(*) FROM item_coordinates WHERE project_id = $1 AND stream = $2 AND axis = '')`,
		c.projectID, c.stream).Scan(&digest, &files)
	if err != nil {
		return "", 0, fmt.Errorf("read the coordinates state of project %s: %w", c.projectID, err)
	}
	return digest, files, nil
}

func (c pgCoordinates) AxisValues(ctx context.Context, axis string) ([]string, error) {
	if axis == "" {
		return nil, errors.New("name an axis")
	}
	rows, err := c.db.QueryContext(ctx, `
		SELECT DISTINCT value FROM item_coordinates
		 WHERE project_id = $1 AND stream = $2 AND axis = $3 ORDER BY value`, c.projectID, c.stream, axis)
	if err != nil {
		return nil, fmt.Errorf("read the values of axis %s: %w", axis, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (c pgCoordinates) SliceFiles(ctx context.Context, where []contextnav.AxisIn) ([]contextnav.FileCoordinates, error) {
	args := []any{c.projectID, c.stream}
	next := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	var cond strings.Builder
	for _, w := range where {
		switch w.Axis {
		case contextnav.GroupCollection:
			cond.WriteString(` AND f.collection = ANY(` + next(w.Values) + `)`)
		case contextnav.GroupFile:
			cond.WriteString(` AND f.document = ANY(` + next(w.Values) + `)`)
		default:
			if w.Unset {
				// A file holds no value on the axis when it has no row for
				// it, or only an empty one.
				cond.WriteString(` AND NOT EXISTS (SELECT 1 FROM item_coordinates w
				WHERE w.project_id = f.project_id AND w.stream = f.stream
				  AND w.collection = f.collection AND w.document = f.document
				  AND w.axis = ` + next(w.Axis) + ` AND w.value <> '')`)
				continue
			}
			cond.WriteString(` AND EXISTS (SELECT 1 FROM item_coordinates w
				WHERE w.project_id = f.project_id AND w.stream = f.stream
				  AND w.collection = f.collection AND w.document = f.document
				  AND w.axis = ` + next(w.Axis) + ` AND w.value = ANY(` + next(w.Values) + `))`)
		}
	}
	//nolint:gosec // cond is fixed literals and $N tokens; every value binds through args
	rows, err := c.db.QueryContext(ctx, `
		SELECT f.collection, f.document, COALESCE(x.axis, ''), COALESCE(x.value, '')
		  FROM item_coordinates f
		  LEFT JOIN item_coordinates x
		    ON x.project_id = f.project_id AND x.stream = f.stream
		   AND x.collection = f.collection AND x.document = f.document AND x.axis <> ''
		 WHERE f.project_id = $1 AND f.stream = $2 AND f.axis = ''`+cond.String()+`
		 ORDER BY f.collection, f.document`, args...)
	if err != nil {
		return nil, fmt.Errorf("read a slice of the coordinates of project %s: %w", c.projectID, err)
	}
	defer rows.Close()
	return contextnav.ScanFileCoordinates(rows)
}
