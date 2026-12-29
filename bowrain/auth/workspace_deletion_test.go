package auth

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// A deleted workspace is closed in one step: nobody is a member, no token opens it,
// and the deletion has what the rest of its rows are found with.
func TestDeleteWorkspace(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	seedUser(t, s, "ada", "ada@fernwell.test")
	seedWorkspace(t, s, "ws-1", "fernwell")
	seedWorkspace(t, s, "ws-2", "acme")
	for _, id := range []string{"ws-1", "ws-2"} {
		require.NoError(t, s.AddMember(ctx, id, "ada", platauth.RoleOwner))
		require.NoError(t, s.CreateAPIToken(ctx, &platauth.APIToken{ID: "t-" + id, UserID: "ada", WorkspaceID: id, Name: "ci"}, "hash-"+id))
	}
	until := time.Now().Add(time.Hour)
	opened := time.Now()
	for _, slug := range []string{"harbour", "quayside", "berth"} {
		require.NoError(t, s.ChangeAddress(ctx, "ws-1", slug, until))
	}
	_, err := s.db.ExecContext(ctx, `UPDATE workspaces SET stripe_customer_id = 'cus_1' WHERE id = 'ws-1'`)
	require.NoError(t, err)
	// Another workspace has one of the former addresses.
	_, err = s.db.ExecContext(ctx, `UPDATE workspace_slug_reservations SET reserved_until = NOW() - interval '1 minute' WHERE slug = 'harbour'`)
	require.NoError(t, err)
	seedWorkspace(t, s, "ws-3", "harbour")

	require.NoError(t, s.DeleteWorkspace(ctx, "ws-1", "ada"))

	_, err = s.GetWorkspace(ctx, "ws-1")
	require.ErrorIs(t, err, sql.ErrNoRows)
	mine, err := s.ListWorkspaces(ctx, "ada")
	require.NoError(t, err)
	require.Len(t, mine, 1)
	assert.Equal(t, "ws-2", mine[0].ID)
	var tokens int
	require.NoError(t, s.db.QueryRowContext(ctx, `SELECT count(*) FROM api_tokens`).Scan(&tokens))
	assert.Equal(t, 1, tokens, "the token of the other workspace stays")

	d, err := s.NextWorkspaceDeletion(ctx, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, d)
	assert.Equal(t, "ws-1", d.WorkspaceID)
	assert.Equal(t, "fernwell", d.StoreKey)
	var had []string
	for i, stay := range d.Addresses {
		had = append(had, stay.Slug)
		if i == 0 {
			assert.True(t, stay.Since.Before(opened), "from when the workspace was created")
		} else {
			assert.Equal(t, d.Addresses[i-1].Until, stay.Since, stay.Slug)
		}
	}
	assert.Equal(t, []string{"fernwell", "harbour", "quayside", "berth"}, had)
	assert.WithinDuration(t, d.RequestedAt, d.Addresses[3].Until, 0)
	assert.Equal(t, []string{"cus_1"}, d.CustomerIDs)
	assert.Nil(t, d.EmptiedAt)

	require.ErrorIs(t, s.DeleteWorkspace(ctx, "ws-1", "ada"), sql.ErrNoRows, "a second time")
	for id, want := range map[string]bool{"ws-1": true, "ws-2": false, "": false} {
		deleted, err := s.WorkspaceDeleted(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, want, deleted, id)
	}
}

// Only one worker has a deletion at a time, and a failed one waits.
func TestNextWorkspaceDeletion(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	next := func() string {
		t.Helper()
		d, err := s.NextWorkspaceDeletion(ctx, time.Minute)
		require.NoError(t, err)
		if d == nil {
			return ""
		}
		return d.WorkspaceID
	}
	assert.Empty(t, next())
	for _, id := range []string{"ws-1", "ws-2"} {
		seedWorkspace(t, s, id, "at-"+id)
		require.NoError(t, s.DeleteWorkspace(ctx, id, "ada"))
	}

	assert.ElementsMatch(t, []string{"ws-1", "ws-2"}, []string{next(), next()})
	assert.Empty(t, next(), "both are held")
	require.NoError(t, s.HoldWorkspaceDeletion(ctx, "ws-1", 0))
	assert.Equal(t, "ws-1", next())
	require.NoError(t, s.RetryWorkspaceDeletion(ctx, "ws-1", errors.New("no connection"), time.Hour))
	assert.Empty(t, next())
	require.NoError(t, s.RetryWorkspaceDeletion(ctx, "ws-1", errors.New("no connection"), 0))
	d, err := s.NextWorkspaceDeletion(ctx, time.Minute)
	require.NoError(t, err)
	assert.Equal(t, 2, d.Attempts)
	require.NoError(t, s.RepeatWorkspaceDeletion(ctx, "ws-1", 0))
	d, err = s.NextWorkspaceDeletion(ctx, time.Minute)
	require.NoError(t, err)
	assert.Zero(t, d.Attempts)
	assert.NotNil(t, d.EmptiedAt)
	require.NoError(t, s.FinishWorkspaceDeletion(ctx, "ws-1"))
	assert.Empty(t, next(), "a finished one is not due")
}

// A worker that comes too late changes nothing in a deletion that is finished.
func TestAFinishedDeletionStaysAsItIs(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	seedWorkspace(t, s, "ws-1", "fernwell")
	require.NoError(t, s.DeleteWorkspace(ctx, "ws-1", "ada"))
	lock := func(id string) error {
		tx, err := s.db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		return LockWorkspaceDeletion(ctx, tx, id)
	}
	require.NoError(t, lock("ws-1"))
	require.NoError(t, s.FinishWorkspaceDeletion(ctx, "ws-1"))
	row := func() (row string) {
		t.Helper()
		require.NoError(t, s.db.QueryRowContext(ctx, `SELECT to_jsonb(d)::text FROM workspace_deletions d`).Scan(&row))
		return row
	}
	before := row()

	for _, id := range []string{"ws-1", "ws-unknown", ""} {
		_, err := s.AddToDeletion(ctx, id, []string{"p1"}, nil)
		require.ErrorIs(t, err, ErrDeletionFinished, id)
		require.ErrorIs(t, s.HoldWorkspaceDeletion(ctx, id, time.Minute), ErrDeletionFinished, id)
		require.ErrorIs(t, s.RetryWorkspaceDeletion(ctx, id, errors.New("no connection"), 0), ErrDeletionFinished, id)
		require.ErrorIs(t, s.RepeatWorkspaceDeletion(ctx, id, 0), ErrDeletionFinished, id)
		require.ErrorIs(t, s.FinishWorkspaceDeletion(ctx, id), ErrDeletionFinished, id)
		require.ErrorIs(t, lock(id), ErrDeletionFinished, id)
	}

	assert.Equal(t, before, row())
}

func TestAddToDeletion(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	seedWorkspace(t, s, "ws-1", "fernwell")
	require.NoError(t, s.DeleteWorkspace(ctx, "ws-1", "ada"))

	_, err := s.AddToDeletion(ctx, "ws-1", []string{"p2", "p1"}, nil)
	require.NoError(t, err)
	d, err := s.AddToDeletion(ctx, "ws-1", []string{"p1", "p3"}, []string{"cus_1"})
	require.NoError(t, err)

	assert.Equal(t, []string{"p1", "p2", "p3"}, d.ProjectIDs)
	assert.Equal(t, []string{"cus_1"}, d.CustomerIDs)
}

// While a workspace is emptied, a new one at its address stores its rows under
// another key. Everything under the old key is deleted.
func TestANewWorkspaceDoesNotGetTheKeyOfADeletedOne(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	key := func(id string) string {
		t.Helper()
		var key string
		require.NoError(t, s.db.QueryRowContext(ctx,
			`SELECT COALESCE(NULLIF(store_key, ''), slug) FROM workspaces WHERE id = $1`, id).Scan(&key))
		return key
	}
	seedWorkspace(t, s, "ws-1", "fernwell")
	require.Equal(t, "fernwell", key("ws-1"))
	require.NoError(t, s.DeleteWorkspace(ctx, "ws-1", "ada"))

	seedWorkspace(t, s, "ws-2", "fernwell")
	assert.Equal(t, "ws-2", key("ws-2"))
	seedWorkspace(t, s, "ws-4", "ws-1")
	assert.Equal(t, "ws-4", key("ws-4"), "the id of a deleted workspace is no key either")

	require.NoError(t, s.DeleteWorkspace(ctx, "ws-2", "ada"))
	for _, id := range []string{"ws-1", "ws-2"} {
		require.NoError(t, s.FinishWorkspaceDeletion(ctx, id))
	}
	seedWorkspace(t, s, "ws-3", "fernwell")
	assert.Equal(t, "fernwell", key("ws-3"), "nothing deletes under the key any more")
}
