package storage

import (
	"context"
	"fmt"
	"slices"
)

// A file is stored once for everybody who has the same content, so the file of a deleted
// project can get a new use while the worker deletes it. Two locks on the key of the file
// keep a row from being left without its file:
//
//   - Whoever writes a row with the key calls UseFiles, looks whether the file is there,
//     and writes the row, all in one transaction. A scan of uploads looks when it runs.
//   - Whoever deletes the file calls LockFile, looks whether a row has the key, and
//     deletes the file before the transaction ends.
//
// If the deletion is first, the other one finds the file gone and rejects the row. If it
// is second, it finds the row and keeps the file. A transaction that locks several files
// locks them in ascending order of their keys, so two of them never wait for each other.

// lockID is the number of the lock on the file with the key.
const lockID = `hashtextextended('file:' || key, 0)`

// UseFiles keeps the files with the keys from being deleted until tx ends.
func UseFiles(ctx context.Context, tx Execer, keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock_shared(`+lockID+`) FROM unnest($1::text[]) AS key`,
		slices.Sorted(slices.Values(keys))); err != nil {
		return fmt.Errorf("lock files to use them: %w", err)
	}
	return nil
}

// LockFile keeps anybody from starting to use the file with the key until tx ends.
func LockFile(ctx context.Context, tx Execer, key string) error {
	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(`+lockID+`) FROM (SELECT $1::text) AS file(key)`, key); err != nil {
		return fmt.Errorf("lock a file to delete it: %w", err)
	}
	return nil
}
