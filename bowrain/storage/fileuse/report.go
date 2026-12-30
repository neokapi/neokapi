package fileuse

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage/blobverify"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	"github.com/neokapi/neokapi/bowrain/store"
)

// State is whether something uses a file.
type State string

const (
	// Used is a file that a row uses, or a part of a workspace with a push that runs.
	Used State = "used"
	// Unused is a file that the store has under a key, and that no row uses.
	Unused State = "unused"
	// Unknown is a file with a name that the store gives no file.
	Unknown State = "unknown"
)

// The kinds of files that no row uses. Those of the files in use are in uses.
const (
	kindEarlier = "earlier picture"
	kindPart    = "part of a push"
	kindOther   = "other"
)

// Found is a file with its state.
type Found struct {
	blobverify.File
	State State
	Kind  string
}

// Line is the number and the size of the files of one state, kind and month.
type Line struct {
	State State
	Kind  string
	// Month is when the files were stored, as year and month in UTC.
	Month string
	Total
}

// Total is a number of files and their size in bytes.
type Total struct {
	Files int
	Size  int64
}

func (t *Total) add(f blobverify.File) {
	t.Files++
	t.Size += f.Size
}

// Report is the files of a store, counted.
type Report struct {
	Lines []Line
	// Recent is the files that were stored after the limit. They have no state: the row
	// that uses a new file can be written later than the file.
	Recent Total
}

// Beginner begins a transaction, like *sql.DB.
type Beginner interface {
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}

// reportPage is the number of files that one query looks up.
const reportPage = 1000

// Count compares the files that were stored before the limit with the rows of the
// database. It lists the files and reads rows in a read-only transaction, and changes
// nothing. each gets every file with its state.
//
// The result is a report. A file can get a new use at any time, so a deletion looks
// again, with the lock on the file (DeleteUnused).
func Count(ctx context.Context, db Beginner, files blobverify.Lister, limit time.Time, each func(Found) error) (*Report, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin the report: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	c := &counter{tx: tx, each: each, lines: map[Line]*Total{}}
	if c.pushing, err = pushing(ctx, tx); err != nil {
		return nil, err
	}
	if c.earlier, err = earlierPictures(ctx, tx); err != nil {
		return nil, err
	}
	report := &Report{}
	err = files.List(ctx, func(f blobverify.File) error {
		if f.Stored.After(limit) {
			report.Recent.add(f)
			return nil
		}
		c.page = append(c.page, f)
		if len(c.page) < reportPage {
			return nil
		}
		return c.flush(ctx)
	})
	if err != nil {
		return nil, err
	}
	if err := c.flush(ctx); err != nil {
		return nil, err
	}

	for line, total := range c.lines {
		line.Total = *total
		report.Lines = append(report.Lines, line)
	}
	order := []State{Used, Unused, Unknown}
	slices.SortFunc(report.Lines, func(a, b Line) int {
		return cmp.Or(
			cmp.Compare(slices.Index(order, a.State), slices.Index(order, b.State)),
			cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.Month, b.Month))
	})
	return report, nil
}

// counter sorts files into states, one page at a time.
type counter struct {
	tx      *sql.Tx
	each    func(Found) error
	page    []blobverify.File
	pushing map[string]bool
	earlier map[string]bool
	lines   map[Line]*Total
}

func (c *counter) flush(ctx context.Context) error {
	kinds, err := c.kinds(ctx)
	if err != nil {
		return err
	}
	for _, f := range c.page {
		found := Found{File: f}
		found.State, found.Kind = c.state(f.Key, kinds)
		line := Line{State: found.State, Kind: found.Kind, Month: f.Stored.UTC().Format("2006-01")}
		if c.lines[line] == nil {
			c.lines[line] = &Total{}
		}
		c.lines[line].add(f)
		if err := c.each(found); err != nil {
			return err
		}
	}
	c.page = c.page[:0]
	return nil
}

func (c *counter) state(key string, kinds map[string]string) (State, string) {
	if key == "" {
		return Unknown, ""
	}
	// Which parts a push has is in its manifest, and the report reads no file. So all
	// parts of the workspace count as used while one of its pushes runs.
	if owner, _, ok := staging.Parse(key); ok {
		if c.pushing[owner] {
			return Used, kindPart
		}
		return Unused, kindPart
	}
	if kind := kinds[key]; kind != "" {
		return Used, kind
	}
	if c.earlier[key] {
		return Unused, kindEarlier
	}
	return Unused, kindOther
}

// kinds returns the kind of each file of the page that a row uses. The kind of a file
// with several uses is the first one in uses.
func (c *counter) kinds(ctx context.Context) (map[string]string, error) {
	keys := make([]string, 0, len(c.page))
	for _, f := range c.page {
		if blobverify.IsContentKey(f.Key) {
			keys = append(keys, f.Key)
		}
	}
	found := map[string]string{}
	if len(keys) == 0 {
		return found, nil
	}
	rows, err := c.tx.QueryContext(ctx, rowsWith(uses), keys)
	if err != nil {
		return nil, fmt.Errorf("look for the rows that use files: %w", err)
	}
	defer rows.Close()
	first := func(kind string) int {
		return slices.IndexFunc(uses, func(u use) bool { return u.kind == kind })
	}
	for rows.Next() {
		var kind, key string
		if err := rows.Scan(&kind, &key); err != nil {
			return nil, fmt.Errorf("look for the rows that use files: %w", err)
		}
		if other, ok := found[key]; !ok || first(kind) < first(other) {
			found[key] = kind
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("look for the rows that use files: %w", err)
	}
	return found, nil
}

// pushing is the owners of the parts of all pushes that run (staging.Owner). A project
// that was claimed since its push began has another owner than before.
func pushing(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	owners := map[string]bool{}
	err := pairs(ctx, tx, func(workspace, project string) {
		owners[staging.Owner(workspace, project)] = true
		owners[staging.Owner("", project)] = true
	}, `SELECT DISTINCT COALESCE(p.workspace_id, j.workspace_id), j.project_id
		FROM translation_jobs j LEFT JOIN projects p ON p.id = j.project_id
		WHERE j.item_name = '`+store.SyncPushItemName+`' AND j.status NOT IN ('completed', 'failed')`)
	if err != nil {
		return nil, fmt.Errorf("list the pushes that run: %w", err)
	}
	return owners, nil
}

// earlierPictures is the keys that the history of a project has for its pictures. When a
// picture is replaced or removed, its row changes and its earlier file stays.
func earlierPictures(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	keys := map[string]bool{}
	err := pairs(ctx, tx, func(key, _ string) { keys[key] = true }, `SELECT DISTINCT c.content_hash, '' FROM (
			SELECT project_id, change_type, content_hash FROM change_log
			UNION ALL
			SELECT project_id, change_type, content_hash FROM change_log_archive) c
		JOIN projects p ON p.id = c.project_id
		WHERE (c.change_type LIKE 'asset%' OR c.change_type LIKE 'variant%') AND c.content_hash <> ''`)
	if err != nil {
		return nil, fmt.Errorf("list the earlier pictures: %w", err)
	}
	return keys, nil
}

func pairs(ctx context.Context, tx *sql.Tx, each func(a, b string), query string) error {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			return err
		}
		each(a, b)
	}
	return rows.Err()
}
