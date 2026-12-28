package memory

import (
	"context"
	"encoding/json"

	"github.com/neokapi/neokapi/bowrain/storage"
)

// markedEntries are the rows a mark of the workspace's memory covers. Every
// write that changes what a recycle pass finds writes an entry.
var markedEntries = []storage.MarkedRows{{Table: "tm_entries", Where: "workspace_id = $1"}}

// Mark returns a mark of what the workspace's content memory holds. A reader
// takes it before it reads, and later compares it with the memory (Holds).
func (tm *PostgresStore) Mark(ctx context.Context) (string, error) {
	m, err := storage.MarkRows(ctx, tm.db, markedEntries, tm.workspaceID)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(m)
	return string(b), err
}

// Holds reports whether a recycle pass finds what it found when mark was taken.
// It reads no entry. A mark it cannot read is one of another release, and does
// not hold.
func (tm *PostgresStore) Holds(ctx context.Context, mark string) (bool, error) {
	var m storage.RowsMark
	if json.Unmarshal([]byte(mark), &m) != nil {
		return false, nil
	}
	return m.Holds(ctx, tm.db, markedEntries, tm.workspaceID)
}
