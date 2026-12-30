package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrDeletionFinished is returned for a change to a deletion that is finished or that
// does not exist.
var ErrDeletionFinished = errors.New("there is no open deletion")

// Deletions is a table with things that were deleted and that still have rows, files or
// a subscription. Package removal deletes those, as often as it takes. Every such table
// has the same columns for when the next attempt is and how the last one went.
type Deletions struct {
	Table string
	// Key is the column with the id of what was deleted, and Noun is its name in an
	// error.
	Key, Noun string
	// Erase empties the columns that a finished deletion does not need.
	Erase string
}

// Next holds a deletion that is due for a time and returns its columns: nobody else gets
// it until then. The scan of the row returns sql.ErrNoRows when none is due.
func (d Deletions) Next(ctx context.Context, db Runner, hold time.Duration, columns string) *sql.Row {
	now := time.Now().UTC()
	return db.QueryRowContext(ctx,
		`UPDATE `+d.Table+` SET next_attempt_at = $2
		 WHERE `+d.Key+` = (
		   SELECT `+d.Key+` FROM `+d.Table+`
		    WHERE finished_at IS NULL AND next_attempt_at <= $1
		    ORDER BY next_attempt_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		 RETURNING `+columns, now, now.Add(hold))
}

// Hold holds a deletion for a further time.
func (d Deletions) Hold(ctx context.Context, db Runner, id string, hold time.Duration) error {
	return d.change(ctx, db, "hold", id, `next_attempt_at = $2`, time.Now().UTC().Add(hold))
}

// Retry records a failed attempt and when the next one is.
func (d Deletions) Retry(ctx context.Context, db Runner, id string, cause error, wait time.Duration) error {
	return d.change(ctx, db, "retry", id,
		`attempts = attempts + 1, last_error = $2, next_attempt_at = $3`, cause.Error(), time.Now().UTC().Add(wait))
}

// Repeat records an attempt that left nothing behind, and when to look again.
func (d Deletions) Repeat(ctx context.Context, db Runner, id string, wait time.Duration) error {
	now := time.Now().UTC()
	return d.change(ctx, db, "repeat", id,
		`attempts = 0, last_error = '', emptied_at = COALESCE(emptied_at, $2), next_attempt_at = $3`, now, now.Add(wait))
}

// Finish records that nothing is left. The ids and the dates stay.
func (d Deletions) Finish(ctx context.Context, db Runner, id string) error {
	return d.change(ctx, db, "finish", id,
		`finished_at = $2, emptied_at = COALESCE(emptied_at, $2), attempts = 0, last_error = '', `+d.Erase, time.Now().UTC())
}

// change changes an open deletion. id is $1 in set.
func (d Deletions) change(ctx context.Context, db Runner, what, id, set string, args ...any) error {
	res, err := db.ExecContext(ctx,
		`UPDATE `+d.Table+` SET `+set+` WHERE `+d.Key+` = $1 AND finished_at IS NULL`, append([]any{id}, args...)...)
	if err == nil {
		var n int64
		if n, err = res.RowsAffected(); err == nil && n == 0 {
			err = ErrDeletionFinished
		}
	}
	if err != nil {
		return fmt.Errorf("%s the deletion of %s %s: %w", what, d.Noun, id, err)
	}
	return nil
}
