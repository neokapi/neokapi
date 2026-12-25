package store

import (
	"context"
	"database/sql"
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

// takeFilesOfHiddenCollection moves the files of a stream into the collection it
// has just been given, from the ones of that name it saw until now.
func takeFilesOfHiddenCollection(ctx context.Context, r storage.Runner, c *platstore.Collection) error {
	if c.Stream == "" || c.Stream == mainStream {
		return nil
	}
	if _, err := r.ExecContext(ctx,
		`UPDATE items i SET collection_id = $3 FROM collections hidden
		 WHERE i.project_id = $1 AND i.stream = $2 AND hidden.project_id = $1 AND hidden.id = i.collection_id
		   AND hidden.name = $4 AND hidden.id <> $3`, c.ProjectID, c.Stream, c.ID, c.Name); err != nil {
		return fmt.Errorf("file the items of stream %q under its collection %q: %w", c.Stream, c.Name, err)
	}
	return nil
}

// bringCollections files what a merge brought to the parent under collections
// the parent sees. A collection it has none of by that name comes with the
// files. Where it has one, that one stays as main's kapi.yaml declares it.
func bringCollections(ctx context.Context, tx *sql.Tx, projectID, branch, parent string) error {
	streams, err := collectionStreams(ctx, tx, projectID, parent)
	if err != nil {
		return err
	}
	//nolint:gosec // onStreams is a fixed text
	if _, err := tx.ExecContext(ctx,
		`UPDATE items i SET collection_id = c.id FROM collections own, collections c
		 WHERE i.project_id = $1 AND i.stream = ($2::text[])[1] AND own.project_id = $1 AND own.id = i.collection_id AND own.stream = $3
		   AND c.name = own.name AND `+onStreams("c"), projectID, streams, branch); err != nil {
		return fmt.Errorf("file the items of %q under its own collections: %w", parent, err)
	}
	//nolint:gosec // onStreams is a fixed text
	if _, err := tx.ExecContext(ctx,
		`UPDATE collections own SET stream = ($2::text[])[1] WHERE own.project_id = $1 AND own.stream = $3
		 AND NOT EXISTS (SELECT 1 FROM collections c WHERE c.name = own.name AND `+onStreams("c")+`)`, projectID, streams, branch); err != nil {
		return fmt.Errorf("bring the collections of %q to %q: %w", branch, parent, err)
	}
	return nil
}
