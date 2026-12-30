// Package fileuse has the list of the columns that keep the key of a file in the file
// store. It deletes a file when no row uses it, and reports the files that no row uses.
package fileuse

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

// Tx is the part of a transaction that DeleteUnused needs.
type Tx interface {
	storage.Execer
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// stillUsed reports whether a row that shares its files uses one of the keys $1.
var stillUsed = `SELECT EXISTS (` + rowsWith(shared()) + `)`

// DeleteUnused deletes the file with the key, unless a row uses it, and reports whether
// the file is gone. From the look until tx ends, nobody starts to use the file
// (storage.LockFile). A caller that ends a use of its own removes its row or its key in
// the same transaction first. A caller with several keys passes them in ascending order.
func DeleteUnused(ctx context.Context, tx Tx, files corestorage.BlobStore, key string) (gone bool, err error) {
	if err := storage.LockFile(ctx, tx, key); err != nil {
		return false, err
	}
	var used bool
	if err := tx.QueryRowContext(ctx, stillUsed, []string{key}).Scan(&used); err != nil {
		return false, fmt.Errorf("look whether a file is still used: %w", err)
	}
	if used {
		return false, nil
	}
	if err := Delete(ctx, files, key); err != nil {
		return false, err
	}
	return true, nil
}

// Delete deletes a file. One that is gone already is no error.
func Delete(ctx context.Context, files corestorage.BlobStore, key string) error {
	// There is no file with a key of another form.
	if _, ok := staging.Digest(key); !ok {
		return nil
	}
	err := files.Delete(ctx, key)
	if err == nil {
		return nil
	}
	if there, lookErr := files.Exists(ctx, key); lookErr == nil && !there {
		return nil
	}
	return fmt.Errorf("delete a file: %w", err)
}
