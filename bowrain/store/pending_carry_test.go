package store_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
)

// A pending carry is held once per decision record: a second hold of the
// same record replaces the first. Records are listed per project, deleted
// by key, expired by the database's clock, and go with their project.
func TestPendingCarries_HoldListDeleteExpire(t *testing.T) {
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	ctx := t.Context()
	for _, id := range []string{"p1", "p2"} {
		require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
			ID: id, Name: id, DefaultSourceLanguage: model.LocaleID("en"),
		}))
	}
	reviewed := time.Now().UTC().Truncate(time.Second)
	carry := func(project, unit, note string) platstore.PendingCarry {
		return platstore.PendingCarry{
			ProjectID: project, Overlay: "pr/7", ItemName: "locales/new.json", Unit: unit, Variant: "fr",
			Revision: "r-" + unit, SourceRevision: "s-" + unit, ReviewState: "approved", Status: "established",
			Note: note, ReviewedBy: "u-reviewer", ReviewedAt: reviewed,
		}
	}
	require.NoError(t, cs.HoldPendingCarries(ctx, []platstore.PendingCarry{
		carry("p1", "u-a", "first"), carry("p1", "u-b", ""), carry("p2", "u-a", ""),
	}))
	require.NoError(t, cs.HoldPendingCarries(ctx, []platstore.PendingCarry{carry("p1", "u-a", "second")}))

	got, err := cs.PendingCarries(ctx, "p1", 10)
	require.NoError(t, err)
	require.Len(t, got, 2, "a second hold of a record replaces it")
	byUnit := map[string]platstore.PendingCarry{}
	for _, c := range got {
		byUnit[c.Unit] = c
	}
	a := byUnit["u-a"]
	assert.Equal(t, "second", a.Note)
	assert.Equal(t, "s-u-a", a.SourceRevision)
	assert.Equal(t, "u-reviewer", a.ReviewedBy)
	assert.True(t, reviewed.Equal(a.ReviewedAt))
	assert.False(t, a.HeldAt.IsZero())

	limited, err := cs.PendingCarries(ctx, "p1", 1)
	require.NoError(t, err)
	assert.Len(t, limited, 1, "a read is bounded")

	projects, err := cs.PendingCarryProjects(ctx, 10)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"p1", "p2"}, projects)

	claimed, err := cs.ClaimPendingCarries(ctx, "p1", 10, time.Minute)
	require.NoError(t, err)
	require.Len(t, claimed, 2)
	again, err := cs.ClaimPendingCarries(ctx, "p1", 10, time.Minute)
	require.NoError(t, err)
	assert.Empty(t, again, "a claimed record is not claimed twice")
	var claimedA, claimedB platstore.PendingCarry
	for _, c := range claimed {
		if c.Unit == "u-a" {
			claimedA = c
		} else {
			claimedB = c
		}
	}
	require.NoError(t, cs.SettlePendingCarries(ctx, []platstore.PendingCarry{claimedA}))
	require.NoError(t, cs.ReleasePendingCarries(ctx, []platstore.PendingCarry{claimedB}))
	got, err = cs.PendingCarries(ctx, "p1", 10)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "u-b", got[0].Unit)
	released, err := cs.ClaimPendingCarries(ctx, "p1", 10, time.Minute)
	require.NoError(t, err)
	require.Len(t, released, 1, "a released record is claimed again")
	require.NoError(t, cs.ReleasePendingCarries(ctx, released))

	expired, err := cs.ExpirePendingCarries(ctx, time.Hour, 10)
	require.NoError(t, err)
	assert.Empty(t, expired, "nothing is an hour old")
	_, err = db.ExecContext(ctx, `UPDATE overlay_pending_carries SET held_at = now() - interval '2 hours' WHERE project_id = 'p2'`)
	require.NoError(t, err)
	expired, err = cs.ExpirePendingCarries(ctx, time.Hour, 10)
	require.NoError(t, err)
	require.Len(t, expired, 1)
	assert.Equal(t, "p2", expired[0].ProjectID)

	require.NoError(t, cs.DeleteProject(ctx, "p1"))
	projects, err = cs.PendingCarryProjects(ctx, 10)
	require.NoError(t, err)
	assert.Empty(t, projects, "a project's records go with it")
}

// Expiry removes at most the limit it is given, oldest first, so a sweep
// over a large backlog reads it in batches.
func TestPendingCarries_ExpiryIsBounded(t *testing.T) {
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	ctx := t.Context()
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: "p1", Name: "p1", DefaultSourceLanguage: model.LocaleID("en"),
	}))
	var held []platstore.PendingCarry
	for i := range 3 {
		held = append(held, platstore.PendingCarry{
			ProjectID: "p1", ItemName: "locales/new.json", Unit: fmt.Sprintf("u-%d", i), Variant: "fr",
			ReviewedBy: "u-reviewer", ReviewedAt: time.Now().UTC(),
		})
	}
	require.NoError(t, cs.HoldPendingCarries(ctx, held))
	// u-0 is the oldest, u-2 the newest, all past the hour.
	_, err = db.ExecContext(ctx, `UPDATE overlay_pending_carries
		SET held_at = now() - interval '1 hour' * (10 - CAST(substr(unit, 3) AS int))`)
	require.NoError(t, err)

	first, err := cs.ExpirePendingCarries(ctx, time.Hour, 2)
	require.NoError(t, err)
	require.Len(t, first, 2)
	assert.ElementsMatch(t, []string{"u-0", "u-1"}, []string{first[0].Unit, first[1].Unit}, "the oldest go first")
	rest, err := cs.ExpirePendingCarries(ctx, time.Hour, 2)
	require.NoError(t, err)
	require.Len(t, rest, 1)
	assert.Equal(t, "u-2", rest[0].Unit)
}

// A record held again while a pass judges the earlier one is a new row:
// settling or releasing the row the pass claimed leaves it in place, so a
// newer decision is never lost to an older pass.
func TestPendingCarries_ANewerHoldSurvivesTheEarlierPass(t *testing.T) {
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	ctx := t.Context()
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: "p1", Name: "p1", DefaultSourceLanguage: model.LocaleID("en"),
	}))
	carry := func(note string) platstore.PendingCarry {
		return platstore.PendingCarry{
			ProjectID: "p1", Overlay: "pr/7", ItemName: "locales/new.json", Unit: "u-a", Variant: "fr",
			Revision: "r-" + note, ReviewState: "approved", Note: note,
			ReviewedBy: "u-reviewer", ReviewedAt: time.Now().UTC(),
		}
	}
	for _, finish := range []string{"settle", "release"} {
		t.Run(finish, func(t *testing.T) {
			require.NoError(t, cs.HoldPendingCarries(ctx, []platstore.PendingCarry{carry("older")}))
			claimed, err := cs.ClaimPendingCarries(ctx, "p1", 10, time.Minute)
			require.NoError(t, err)
			require.Len(t, claimed, 1)

			// A newer decision on the same unit is held while the pass judges.
			require.NoError(t, cs.HoldPendingCarries(ctx, []platstore.PendingCarry{carry("newer")}))

			if finish == "settle" {
				require.NoError(t, cs.SettlePendingCarries(ctx, claimed))
			} else {
				require.NoError(t, cs.ReleasePendingCarries(ctx, claimed))
			}
			got, err := cs.PendingCarries(ctx, "p1", 10)
			require.NoError(t, err)
			require.Len(t, got, 1, "the newer record survives the earlier pass")
			assert.Equal(t, "newer", got[0].Note)
			next, err := cs.ClaimPendingCarries(ctx, "p1", 10, time.Minute)
			require.NoError(t, err)
			require.Len(t, next, 1, "and the next pass claims it")
			require.NoError(t, cs.SettlePendingCarries(ctx, next))
		})
	}
}

// Concurrent claims split a project's records between them: each record is
// claimed once.
func TestPendingCarries_ConcurrentClaimsAreDisjoint(t *testing.T) {
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	ctx := t.Context()
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: "p1", Name: "p1", DefaultSourceLanguage: model.LocaleID("en"),
	}))
	var held []platstore.PendingCarry
	for i := range 40 {
		held = append(held, platstore.PendingCarry{
			ProjectID: "p1", ItemName: "locales/new.json", Unit: fmt.Sprintf("u-%02d", i), Variant: "fr",
			ReviewedBy: "u-reviewer", ReviewedAt: time.Now().UTC(),
		})
	}
	require.NoError(t, cs.HoldPendingCarries(ctx, held))

	const passes = 4
	results := make([][]platstore.PendingCarry, passes)
	var wg sync.WaitGroup
	for i := range passes {
		wg.Go(func() {
			got, err := cs.ClaimPendingCarries(ctx, "p1", 15, time.Minute)
			assert.NoError(t, err)
			results[i] = got
		})
	}
	wg.Wait()
	seen := map[string]int{}
	for _, r := range results {
		for _, c := range r {
			seen[c.Unit]++
		}
	}
	assert.Len(t, seen, 40, "every record is claimed")
	for unit, n := range seen {
		assert.Equal(t, 1, n, "record %s is claimed once", unit)
	}
}
