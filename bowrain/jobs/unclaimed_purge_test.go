package jobs

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedUnclaimed inserts an unclaimed auth record plus its content-store project.
func seedUnclaimed(t *testing.T, authStore *auth.PostgresAuthStore, cs store.ContentStore, projectID, tokenHash, workspaceID string, expiresAt time.Time) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, authStore.CreateUnclaimedProject(ctx, projectID, tokenHash, "Proj "+projectID, "en", "fr", expiresAt))
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID:                    projectID,
		Name:                  "Proj " + projectID,
		DefaultSourceLanguage: model.LocaleID("en"),
		TargetLanguages:       []model.LocaleID{"fr"},
		WorkspaceID:           workspaceID,
	}))
}

func TestUnclaimedProjectPurger_PurgeOnce(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := context.Background()

	authStore, err := auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)

	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)

	now := time.Now()

	// expired + unclaimed → auth record purged AND content project deleted.
	seedUnclaimed(t, authStore, cs, "proj-expired", "hash-expired", "", now.Add(-time.Hour))

	// live (unexpired) → survives entirely.
	seedUnclaimed(t, authStore, cs, "proj-live", "hash-live", "", now.Add(24*time.Hour))

	// expired but WorkspaceID set (a claim raced ahead) → auth record purged,
	// but the CLAIMED content project must be guarded from deletion.
	seedUnclaimed(t, authStore, cs, "proj-claimed", "hash-claimed", "ws-1", now.Add(-time.Hour))

	// a non-anonymous WorkspaceID-less project (e.g. gRPC-created) with NO
	// unclaimed record → never in the expired-ID set, so it must survive.
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID:                    "proj-grpc",
		Name:                  "grpc",
		DefaultSourceLanguage: model.LocaleID("en"),
		TargetLanguages:       []model.LocaleID{"de"},
	}))

	purger := NewUnclaimedProjectPurger(UnclaimedPurgeConfig{
		Lister:   NewPgUnclaimedLister(db),
		Records:  authStore,
		Projects: cs,
		Interval: time.Hour, // irrelevant; we drive purgeOnce directly
	})
	t.Cleanup(purger.Close)

	purgedAuth, deleted, err := purger.purgeOnce(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, purgedAuth, "both expired unclaimed auth records purged")
	assert.Equal(t, 1, deleted, "only the expired unclaimed content project deleted")

	// Orphan is gone.
	_, err = cs.GetProject(ctx, "proj-expired")
	require.Error(t, err, "expired unclaimed content project must be deleted")

	// Live project survives (both auth record and content project).
	live, err := cs.GetProject(ctx, "proj-live")
	require.NoError(t, err)
	assert.Equal(t, "proj-live", live.ID)
	_, err = authStore.GetUnclaimedByToken(ctx, "hash-live")
	require.NoError(t, err, "unexpired unclaimed auth record survives")

	// Claimed project is guarded despite its auth record having expired.
	claimed, err := cs.GetProject(ctx, "proj-claimed")
	require.NoError(t, err, "claimed project must never be deleted")
	assert.Equal(t, "ws-1", claimed.WorkspaceID)

	// Unrelated non-anonymous project survives.
	_, err = cs.GetProject(ctx, "proj-grpc")
	require.NoError(t, err)

	// Expired claim records are gone.
	_, err = authStore.GetUnclaimedByToken(ctx, "hash-expired")
	require.Error(t, err)
	_, err = authStore.GetUnclaimedByToken(ctx, "hash-claimed")
	assert.Error(t, err)
}

// failOnce refuses the first deletion of each project.
type failOnce struct {
	UnclaimedProjects
	refused map[string]bool
}

func (f *failOnce) DeleteUnclaimedProject(ctx context.Context, id string) (bool, error) {
	if !f.refused[id] {
		f.refused[id] = true
		return false, errors.New("the database is busy")
	}
	return f.UnclaimedProjects.DeleteUnclaimedProject(ctx, id)
}

// A project that could not be deleted keeps its claim record, so the next cycle
// finds it again.
func TestUnclaimedProjectPurger_TriesAgain(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	authStore, err := auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	expired := time.Now().Add(-time.Hour)
	seedUnclaimed(t, authStore, cs, "proj-expired", "hash-expired", "", expired)
	// A record whose project is gone already goes on its own.
	require.NoError(t, authStore.CreateUnclaimedProject(ctx, "proj-gone", "hash-gone", "Gone", "en", "fr", expired))

	failing := &failOnce{UnclaimedProjects: cs, refused: map[string]bool{"proj-gone": true}}
	purger := NewUnclaimedProjectPurger(UnclaimedPurgeConfig{
		Lister: NewPgUnclaimedLister(db), Records: authStore, Projects: failing,
	})
	t.Cleanup(purger.Close)

	records, projects, err := purger.purgeOnce(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, records, "the record without a project")
	assert.Zero(t, projects)
	_, err = authStore.GetUnclaimedByToken(ctx, "hash-expired")
	require.NoError(t, err, "the record that names the project stays")
	_, err = authStore.GetUnclaimedByToken(ctx, "hash-gone")
	require.ErrorIs(t, err, sql.ErrNoRows)

	records, projects, err = purger.purgeOnce(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, records)
	assert.Equal(t, 1, projects)
	_, err = cs.GetProject(ctx, "proj-expired")
	require.ErrorIs(t, err, sql.ErrNoRows)
	ids, err := NewPgUnclaimedLister(db).ListExpiredUnclaimedProjectIDs(ctx)
	require.NoError(t, err)
	assert.Empty(t, ids)
}

// listThen calls then after the list, as when another server purges and somebody
// creates the project again in between.
type listThen struct {
	ExpiredUnclaimedLister
	then func()
}

func (l *listThen) ListExpiredUnclaimedProjectIDs(ctx context.Context) ([]string, error) {
	ids, err := l.ExpiredUnclaimedLister.ListExpiredUnclaimedProjectIDs(ctx)
	l.then()
	return ids, err
}

// A project that is made again with the ID of an expired one stays, with its
// claim record.
func TestUnclaimedProjectPurger_KeepsAProjectMadeAgain(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	authStore, err := auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	purger := func(lister ExpiredUnclaimedLister) *UnclaimedProjectPurger {
		p := NewUnclaimedProjectPurger(UnclaimedPurgeConfig{Lister: lister, Records: authStore, Projects: cs})
		t.Cleanup(p.Close)
		return p
	}
	first, second := NewPgUnclaimedLister(db), &listThen{ExpiredUnclaimedLister: NewPgUnclaimedLister(db)}
	made := &store.Project{ID: "proj", Name: "Again", DefaultSourceLanguage: "en"}

	for name, again := range map[string]func(){
		"with its record": func() {
			seedUnclaimed(t, authStore, cs, "proj", "hash-new", "", time.Now().Add(time.Hour))
		},
		// The server writes the record a moment after the project.
		"before its record": func() { require.NoError(t, cs.CreateProject(ctx, made)) },
	} {
		t.Run(name, func(t *testing.T) {
			seedUnclaimed(t, authStore, cs, "proj", "hash-old", "", time.Now().Add(-time.Hour))
			second.then = func() {
				records, projects, err := purger(first).purgeOnce(ctx)
				require.NoError(t, err)
				require.Equal(t, []int{1, 1}, []int{records, projects})
				again()
			}

			_, projects, err := purger(second).purgeOnce(ctx)

			require.NoError(t, err)
			assert.Zero(t, projects)
			_, err = cs.GetProject(ctx, "proj")
			require.NoError(t, err, "the new project")
			if name == "with its record" {
				_, err = authStore.GetUnclaimedByToken(ctx, "hash-new")
				require.NoError(t, err, "the claim of the new project")
			}
			require.NoError(t, cs.DeleteProject(ctx, "proj"))
			require.NoError(t, authStore.DeleteUnclaimed(ctx, "proj"))
		})
	}
}

func TestPgUnclaimedLister_ListsOnlyExpired(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := context.Background()

	authStore, err := auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)

	now := time.Now()
	require.NoError(t, authStore.CreateUnclaimedProject(ctx, "a", "h-a", "A", "en", "fr", now.Add(-time.Hour)))
	require.NoError(t, authStore.CreateUnclaimedProject(ctx, "b", "h-b", "B", "en", "fr", now.Add(-2*time.Hour)))
	require.NoError(t, authStore.CreateUnclaimedProject(ctx, "c", "h-c", "C", "en", "fr", now.Add(time.Hour)))

	ids, err := NewPgUnclaimedLister(db).ListExpiredUnclaimedProjectIDs(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"a", "b"}, ids)
}

// Compile-time checks that the production stores satisfy the purge interfaces.
var (
	_ UnclaimedRecords  = (*auth.PostgresAuthStore)(nil)
	_ UnclaimedProjects = (store.ContentStore)(nil)
)
