package projectdb

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/storage"
)

// The coordinates table holds the point every extracted file sits at
// (project.KapiProject.CoordinatesAt), one row per axis, so the map groups and
// filters a project's files by an axis with indexed queries instead of
// resolving every file again (contextnav.CoordinateIndex).
//
// It is derived: extraction replaces it whole beside the blocks, and
// MetaCoordinatesDigest names the governance document it was resolved under. A
// reader holding other governance answers through its resolver instead. Its
// ledger is its own, and a change to its shape drops and recreates the table
// rather than migrating rows the next extraction rewrites anyway.

// MetaCoordinatesDigest records the governance digest the coordinates table
// was filled under (project.EncodeGovernance).
const MetaCoordinatesDigest = "coordinates.digest"

const coordinatesMigrationsTable = "file_coordinates_migrations"

var coordinatesMigrations = []storage.Migration{{
	Version:     1,
	Description: "the point each extracted file sits at",
	SQL: `
-- One row per file and axis. Every file also holds the row with the empty
-- axis, so a file at the project default point, which sits on no axis, is
-- still a file the table holds.
CREATE TABLE IF NOT EXISTS file_coordinates (
    collection TEXT NOT NULL,
    document   TEXT NOT NULL,
    axis       TEXT NOT NULL,
    value      TEXT NOT NULL,
    PRIMARY KEY (collection, document, axis)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_file_coordinates_axis ON file_coordinates (axis, value);`,
}}

// migrateCoordinates creates the coordinates table in the projection.
func migrateCoordinates(db *storage.DB) error {
	if err := storage.Migrate(db, coordinatesMigrationsTable, coordinatesMigrations); err != nil {
		return fmt.Errorf("projectdb: migrate the coordinates table: %w", err)
	}
	return nil
}

// RecordFileCoordinates replaces the coordinates table with the point each
// file of the block cache sits at, resolved through p, and records the
// governance digest it was filled under. Extraction calls it after the blocks
// commit (project.CoordinateRecorder).
func (d *DB) RecordFileCoordinates(ctx context.Context, p *project.KapiProject) error {
	if d.projection == nil {
		return ErrNoStore
	}
	cat, ok := d.blocksAuto.(blockstore.Catalog)
	if !ok {
		return errors.New("projectdb: the block cache counts no files")
	}
	resolver := contextnav.NewRecipeCoordinates(p, "")
	if resolver.Digest == "" {
		return errors.New("projectdb: the recipe encodes no governance document")
	}
	files, err := contextnav.CoordinateRows(ctx, cat, resolver)
	if err != nil {
		return err
	}
	digest := resolver.Digest
	tx, err := d.projection.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("projectdb: record file coordinates: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM file_coordinates`); err != nil {
		return fmt.Errorf("projectdb: clear file coordinates: %w", err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO file_coordinates (collection, document, axis, value) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("projectdb: record file coordinates: %w", err)
	}
	defer func() { _ = stmt.Close() }()
	for _, f := range files {
		if _, err := stmt.ExecContext(ctx, f.Collection, f.Document, "", ""); err != nil {
			return fmt.Errorf("projectdb: record file coordinates: %w", err)
		}
		for axis, value := range f.Coordinates {
			if _, err := stmt.ExecContext(ctx, f.Collection, f.Document, axis, value); err != nil {
				return fmt.Errorf("projectdb: record file coordinates: %w", err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO store_meta (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, MetaCoordinatesDigest, digest); err != nil {
		return fmt.Errorf("projectdb: record the coordinates digest: %w", err)
	}
	return tx.Commit()
}

// RefreshFileCoordinates fills the coordinates table again when it was
// filled under other governance than p's, and leaves it as it is otherwise.
// It reports whether it wrote. A failure leaves the table as it was, and the
// map then resolves each file's point when asked.
func (d *DB) RefreshFileCoordinates(ctx context.Context, p *project.KapiProject) bool {
	if p == nil || d.projection == nil {
		return false
	}
	_, digest, err := project.EncodeGovernance(p)
	if err != nil {
		return false
	}
	if held, _, err := d.Meta(ctx, MetaCoordinatesDigest); err != nil || held == digest {
		return false
	}
	return d.RecordFileCoordinates(ctx, p) == nil
}

// Coordinates returns the coordinates table as navigation reads it.
func (d *DB) Coordinates() contextnav.CoordinateIndex { return coordinateIndex{d: d} }

// coordinateIndex reads the coordinates table (contextnav.CoordinateIndex).
type coordinateIndex struct{ d *DB }

func (c coordinateIndex) CoordinateState(ctx context.Context) (string, int, error) {
	if c.d.projection == nil {
		return "", 0, ErrNoStore
	}
	digest, _, err := c.d.Meta(ctx, MetaCoordinatesDigest)
	if err != nil {
		return "", 0, err
	}
	var n int
	if err := c.d.projection.QueryRowContext(ctx, `SELECT COUNT(*) FROM file_coordinates WHERE axis = ''`).Scan(&n); err != nil {
		return "", 0, fmt.Errorf("projectdb: count coordinate files: %w", err)
	}
	return digest, n, nil
}

func (c coordinateIndex) AxisValues(ctx context.Context, axis string) ([]string, error) {
	if c.d.projection == nil {
		return nil, ErrNoStore
	}
	if axis == "" {
		return nil, errors.New("projectdb: name an axis")
	}
	rows, err := c.d.projection.QueryContext(ctx, `SELECT DISTINCT value FROM file_coordinates WHERE axis = ? ORDER BY value`, axis)
	if err != nil {
		return nil, fmt.Errorf("projectdb: read axis values: %w", err)
	}
	defer func() { _ = rows.Close() }()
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

func (c coordinateIndex) SliceFiles(ctx context.Context, where []contextnav.AxisIn) ([]contextnav.FileCoordinates, error) {
	if c.d.projection == nil {
		return nil, ErrNoStore
	}
	cond, args := sliceConditions(where, "f", "?")
	rows, err := c.d.projection.QueryContext(ctx, `
SELECT f.collection, f.document, COALESCE(x.axis, ''), COALESCE(x.value, '')
  FROM file_coordinates f
  LEFT JOIN file_coordinates x
    ON x.collection = f.collection AND x.document = f.document AND x.axis <> ''
 WHERE f.axis = ''`+cond+`
 ORDER BY f.collection, f.document`, args...)
	if err != nil {
		return nil, fmt.Errorf("projectdb: read a slice of the coordinates: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return contextnav.ScanFileCoordinates(rows)
}

// sliceConditions writes the filters of a slice as SQL over the file row
// aliased f, with placeholders written by mark (? for SQLite).
func sliceConditions(where []contextnav.AxisIn, f, mark string) (string, []any) {
	var b strings.Builder
	var args []any
	list := func(values []string) string {
		marks := make([]string, len(values))
		for i, v := range values {
			marks[i] = mark
			args = append(args, v)
		}
		return strings.Join(marks, ", ")
	}
	for _, w := range where {
		switch w.Axis {
		case contextnav.GroupCollection:
			b.WriteString(` AND ` + f + `.collection IN (` + list(w.Values) + `)`)
		case contextnav.GroupFile:
			b.WriteString(` AND ` + f + `.document IN (` + list(w.Values) + `)`)
		default:
			args = append(args, w.Axis)
			if w.Unset {
				// A file holds no value on the axis when it has no row for
				// it, or only an empty one.
				b.WriteString(` AND NOT EXISTS (SELECT 1 FROM file_coordinates w WHERE w.collection = ` + f + `.collection AND w.document = ` + f +
					`.document AND w.axis = ` + mark + ` AND w.value <> '')`)
				continue
			}
			b.WriteString(` AND EXISTS (SELECT 1 FROM file_coordinates w WHERE w.collection = ` + f + `.collection AND w.document = ` + f +
				`.document AND w.axis = ` + mark + ` AND w.value IN (` + list(w.Values) + `))`)
		}
	}
	return b.String(), args
}
