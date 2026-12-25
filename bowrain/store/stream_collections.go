package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// A collection belongs to the whole project ('') or to one stream. A push files
// it under the stream it goes to, main in most cases. Every stream made from
// that one sees it too, because the files it took over name it. A stream that
// declares it otherwise holds one of its own by that name, which hides the
// other there and leaves it as it is everywhere else.

// collectionStreams are the streams whose collections a stream sees: its own,
// then those it took its content over from, main last.
func collectionStreams(ctx context.Context, r storage.Runner, projectID, stream string) ([]string, error) {
	from, err := takenOverFrom(ctx, r, projectID, stream)
	if err != nil {
		return nil, err
	}
	return append([]string{storeutil.DefaultStream(stream)}, from...), nil
}

// onStreams selects the collections (table alias c) of project $1 that the
// streams $2 see, nearest first: of the ones by one name, the nearest.
func onStreams(c string) string {
	far := func(alias string) string {
		return `array_position($2::text[], COALESCE(NULLIF(` + alias + `.stream, ''), '` + mainStream + `'))`
	}
	return c + `.project_id = $1 AND (` + c + `.stream = '' OR ` + c + `.stream = ANY($2))
		AND NOT EXISTS (SELECT 1 FROM collections nearer WHERE nearer.project_id = $1 AND nearer.name = ` + c + `.name
			AND nearer.stream = ANY($2) AND ` + far("nearer") + ` < ` + far(c) + `)`
}

// collectionByNameTx is GetCollectionByName against an arbitrary runner.
func (s *PostgresStore) collectionByNameTx(ctx context.Context, r storage.Runner, projectID, name, stream string) (*platstore.Collection, error) {
	streams, err := collectionStreams(ctx, r, projectID, stream)
	if err != nil {
		return nil, err
	}
	return s.scanCollectionPg(r.QueryRowContext(ctx,
		`SELECT id, project_id, name, kind, item_label, is_default, stream, connector_config, context, owner, context_hash, preview_kind, preview_url, created_at, updated_at
		 FROM collections c WHERE `+onStreams("c")+` AND c.name = $3`, projectID, streams, name))
}

// madeFrom are the streams made from a stream, and from those, after the stream
// itself.
func madeFrom(ctx context.Context, r storage.Runner, projectID, stream string) ([]string, error) {
	rows, err := r.QueryContext(ctx, `WITH RECURSIVE line AS (
			SELECT $2::text AS name
			UNION
			SELECT s.name FROM line JOIN streams s ON s.project_id = $1 AND s.parent = line.name
		) SELECT name FROM line`, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("read which streams were made from %q: %w", stream, err)
	}
	names, err := storage.ScanRows(rows, func(sc storage.Scanner) (string, error) {
		var name string
		err := sc.Scan(&name)
		return name, err
	})
	if err != nil {
		return nil, fmt.Errorf("read which streams were made from %q: %w", stream, err)
	}
	return names, nil
}

// fileUnderSeen files what the streams hold under collections they see. A file
// whose collection its stream does not see goes to the one it sees by that name.
// Without one it keeps the collection it has.
func fileUnderSeen(ctx context.Context, r storage.Runner, projectID string, streams ...string) error {
	for _, stream := range streams {
		sees, err := collectionStreams(ctx, r, projectID, stream)
		if err != nil {
			return err
		}
		if _, err := r.ExecContext(ctx,
			`UPDATE items i SET collection_id = c.id FROM collections has, collections c
			 WHERE i.project_id = $1 AND i.stream = ($2::text[])[1] AND has.project_id = $1 AND has.id = i.collection_id
			   AND NOT (`+onStreams("has")+`) AND c.name = has.name AND `+onStreams("c"), projectID, sees); err != nil {
			return fmt.Errorf("file the items of stream %q under the collections it sees: %w", stream, err)
		}
	}
	return nil
}

// bringCollections files what a merge brought to the parent under collections
// the parent sees. Where the parent has none by the name of one the branch
// declares, it gets a copy. Where it has one, that one stays as main's
// kapi.yaml declares it.
func (s *PostgresStore) bringCollections(ctx context.Context, tx *sql.Tx, projectID, branch, parent string) error {
	declared, err := s.listCollectionsTx(ctx, tx, projectID, branch)
	if err != nil {
		return err
	}
	for _, c := range declared {
		if c.Stream != branch {
			continue
		}
		if _, err := s.collectionByNameTx(ctx, tx, projectID, c.Name, parent); err == nil {
			continue
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("look for collection %q on %q: %w", c.Name, parent, err)
		}
		c.ID, c.Stream, c.IsDefault = "", parent, false
		if err := s.createCollectionTx(ctx, tx, c); err != nil {
			return fmt.Errorf("bring the collections of %q to %q: %w", branch, parent, err)
		}
	}
	return fileUnderSeen(ctx, tx, projectID, parent)
}
