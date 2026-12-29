package store

import (
	"context"
	"database/sql"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

var _ platstore.StreamTreeStore = (*PostgresStore)(nil)

// ReadStreamTree implements platstore.StreamTreeStore.
func (s *PostgresStore) ReadStreamTree(ctx context.Context, read func(platstore.StreamTreeReads) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return fmt.Errorf("begin the read of a tree: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	return read(streamTreeReads{tx})
}

// streamTreeReads are the reads of a tree in one transaction. Each is the read
// the store has under the same name.
type streamTreeReads struct{ tx Runner }

func (r streamTreeReads) GetStream(ctx context.Context, projectID, name string) (*platstore.Stream, error) {
	return getStream(ctx, r.tx, projectID, name)
}

func (r streamTreeReads) ListItems(ctx context.Context, projectID, stream string) ([]*platstore.Item, error) {
	return listItems(ctx, r.tx, projectID, storeutil.DefaultStream(stream))
}

func (r streamTreeReads) ListBlockHashes(ctx context.Context, projectID, stream string) ([]platstore.BlockHashRow, error) {
	return listBlockHashes(ctx, r.tx, projectID, storeutil.DefaultStream(stream))
}

func (r streamTreeReads) ListVerdicts(ctx context.Context, projectID, stream string) ([]platstore.UnitVerdict, error) {
	return listVerdicts(ctx, r.tx, projectID, storeutil.DefaultStream(stream), "")
}

func (r streamTreeReads) ListUntranslated(ctx context.Context, projectID, stream string, languages []string) ([]platstore.UntranslatedUnit, error) {
	return listUntranslated(ctx, r.tx, projectID, storeutil.DefaultStream(stream), languages)
}

// streamTreeRows are the rows of stream $2 of project $1 its tree is made from.
// The last ones are read only when a push asks which translations are missing. The
// content of a retired item is no longer under the stream, and its row and its
// decisions are left out here as every read leaves them out.
var streamTreeRows = []storage.MarkedRows{
	{Table: "blocks", Where: "project_id = $1 AND stream = $2"},
	{Table: "pushed_blocks", Where: "project_id = $1 AND stream = $2"},
	{Table: "items", Where: "project_id = $1 AND stream = $2 AND " + itemIsLive},
	{Table: "unit_decisions", Where: "project_id = $1 AND stream = $2 AND " + decisionOnLiveItem},
	{Table: "translations", Where: "project_id = $1 AND stream = $2"},
}

// StreamTreeState implements platstore.StreamTreeReads. The stream's own row has
// no written_xid, and its version is the transaction that wrote it (xmin). A
// stream without a row has a state of its own.
func (r streamTreeReads) StreamTreeState(ctx context.Context, projectID, stream string, translations bool) (string, error) {
	stream = storeutil.DefaultStream(stream)
	rows := streamTreeRows
	if !translations {
		rows = rows[:len(rows)-1]
	}
	state, err := storage.RowsState(ctx, r.tx, rows, projectID, stream)
	if err != nil {
		return "", err
	}
	var version string
	if err := r.tx.QueryRowContext(ctx,
		`SELECT COALESCE((SELECT s.xmin::text FROM streams s WHERE s.project_id = $1 AND s.name = $2), 'none')`,
		projectID, stream).Scan(&version); err != nil {
		return "", fmt.Errorf("read the version of stream %q: %w", stream, err)
	}
	return state + " stream " + version, nil
}
