// Package notified reads who was told what, from the notifications a store
// holds.
package notified

import (
	"database/sql"
	"slices"
	"testing"

	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// Reader reads the notifications of every person in one database.
type Reader struct {
	t     testing.TB
	db    *sql.DB
	store *bstore.NotificationStore
}

// In returns a reader of the notifications in db.
func In(t testing.TB, db *sql.DB) *Reader {
	return &Reader{t: t, db: db, store: bstore.NewNotificationStore(db)}
}

// All returns the notifications, person by person and oldest first.
func (r *Reader) All() (all []bstore.Notification) {
	r.t.Helper()
	for _, userID := range r.people() {
		held, err := r.store.List(r.t.Context(), userID, 1000, false)
		r.check(err)
		slices.Reverse(held)
		all = append(all, held...)
	}
	return all
}

func (r *Reader) people() (ids []string) {
	r.t.Helper()
	rows, err := r.db.QueryContext(r.t.Context(), `SELECT DISTINCT user_id FROM notifications ORDER BY user_id`)
	if err != nil {
		r.check(err)
		return nil
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		r.check(rows.Scan(&id))
		ids = append(ids, id)
	}
	r.check(rows.Err())
	return ids
}

// Count returns how many notifications there are.
func (r *Reader) Count() int {
	r.t.Helper()
	return len(r.All())
}

// Recipients returns who each notification is for.
func (r *Reader) Recipients() (ids []string) {
	r.t.Helper()
	for _, n := range r.All() {
		ids = append(ids, n.UserID)
	}
	return ids
}

// Title returns the title of the first notification for userID, or "".
func (r *Reader) Title(userID string) string {
	r.t.Helper()
	for _, n := range r.All() {
		if n.UserID == userID {
			return n.Title
		}
	}
	return ""
}

// Clear deletes every notification, for a test that asks what comes next.
func (r *Reader) Clear() {
	r.t.Helper()
	_, err := r.db.ExecContext(r.t.Context(), `DELETE FROM notifications`)
	r.check(err)
}

// check reports an error without ending the test, because a condition that
// assert.Eventually polls runs outside the test's goroutine. assert.Never
// returns at its deadline with the last poll still running, so a read can
// outlive the test. The end of the test cancels it, which is no failure to
// read.
func (r *Reader) check(err error) {
	r.t.Helper()
	if err != nil && r.t.Context().Err() == nil {
		r.t.Errorf("read the notifications: %v", err)
	}
}
