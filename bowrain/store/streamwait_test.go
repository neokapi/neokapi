package store

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// holdStreamAsPush takes a stream the way an applying push does and returns
// what ends the push.
func holdStreamAsPush(t *testing.T, s *PostgresStore, projectID string) (end func()) {
	t.Helper()
	held, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	ctx := context.WithoutCancel(t.Context())
	go func() {
		done <- s.ApplyPush(ctx, func(tx platstore.PushApplier) error {
			if err := tx.SetBlockOrder(ctx, projectID, "main", "a.json", nil); err != nil {
				return err
			}
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	var once sync.Once
	end = func() {
		once.Do(func() {
			close(release)
			assert.NoError(t, <-done)
		})
	}
	t.Cleanup(end)
	return end
}

// seedStreamWaitBlock stores one translated block and returns it as stored.
func seedStreamWaitBlock(t *testing.T, s *PostgresStore, projectID string) *venue.StoredBlock {
	t.Helper()
	b := &model.Block{ID: "b1", Name: "hello", Translatable: true}
	b.SetSourceText("Hello")
	b.SetTargetText("fr", "Bonjour")
	require.NoError(t, s.StoreItem(t.Context(), projectID, "main", &platstore.Item{Name: "a.json", Format: "json"}))
	require.NoError(t, s.StoreBlocksForItem(t.Context(), projectID, "main", "a.json", []*model.Block{b}))
	stored, err := s.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	return stored[0]
}

// approveFr is a review that approves the French translation, with note.
func approveFr(note string) func(*venue.StoredBlock, *venue.UnitDecision) (platstore.BlockReview, error) {
	return func(sb *venue.StoredBlock, _ *venue.UnitDecision) (platstore.BlockReview, error) {
		target, _ := sb.Block.TargetEdition("fr")
		target.Status = model.Status(model.TargetStatusEstablished)
		sb.Block.SetTargetEdition(model.Variant("fr"), target)
		return platstore.BlockReview{Decisions: []venue.UnitDecision{{
			ItemName: sb.ItemName, Unit: sb.SourceID, Variant: "fr", Status: string(model.TargetStatusEstablished),
			ReviewState: venue.ReviewStateApproved, Revision: platstore.TargetRevision(sb, "fr"), Basis: sb.SourceRevision,
			DecidedBy: "ada", Note: note, Updated: time.Now().UTC().Format(time.RFC3339Nano),
		}}}, nil
	}
}

// frState is the status of the French translation and the decision on record.
func frState(t *testing.T, s *PostgresStore, projectID string, sb *venue.StoredBlock) (model.TargetStatus, *venue.UnitDecision) {
	t.Helper()
	now, err := s.GetBlock(t.Context(), projectID, "main", sb.Block.ID)
	require.NoError(t, err)
	target, _ := now.Block.TargetEdition("fr")
	d, err := s.GetUnitDecision(t.Context(), projectID, "main", sb.ItemName, sb.SourceID, "fr")
	require.NoError(t, err)
	return model.TargetStatus(target.Status), d
}

// Every write a request makes to a stream gives up after the bound while a push
// is being applied, and writes nothing.
func TestBoundedStreamWriteGivesUpDuringAPush(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	sb := seedStreamWaitBlock(t, s, p.ID)
	end := holdStreamAsPush(t, s, p.ID)

	const wait = 150 * time.Millisecond
	ctx := platstore.WithStreamWait(t.Context(), wait)
	ran := false
	writes := map[string]func() error{
		"review a block": func() error {
			_, err := s.ReviewBlock(ctx, p.ID, "main", sb.Block.ID, "fr", approveFr(""))
			return err
		},
		"update a block": func() error {
			_, err := s.UpdateBlock(ctx, p.ID, "main", sb.Block.ID, func(*venue.StoredBlock) error { ran = true; return nil })
			return err
		},
		"begin a block write": func() error {
			_, err := s.BeginBlockWrite(ctx, p.ID, "main")
			return err
		},
		"record a decision": func() error {
			_, err := s.UpsertUnitDecisions(ctx, p.ID, "main", []venue.UnitDecision{{ItemName: "a.json", Unit: "u", Variant: "fr", Status: "translated"}})
			return err
		},
		"store blocks": func() error { return s.StoreBlocksForItem(ctx, p.ID, "main", "a.json", []*model.Block{sb.Block}) },
		"replace an item": func() error {
			_, err := s.ReplaceItem(ctx, p.ID, "main", &platstore.Item{Name: "a.json", Format: "json"}, nil, nil)
			return err
		},
		"replace an item's blocks": func() error {
			_, err := s.ReplaceItemBlocks(ctx, p.ID, "main", "a.json", nil)
			return err
		},
		"delete an item": func() error { return s.DeleteItem(ctx, p.ID, "main", "a.json") },
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			require.ErrorIs(t, write(), platstore.ErrStreamBusy)
			assert.GreaterOrEqual(t, time.Since(start), wait)
		})
	}
	assert.False(t, ran)
	status, decision := frState(t, s, p.ID, sb)
	assert.NotEqual(t, model.TargetStatusEstablished, status)
	assert.Nil(t, decision)

	end()
	_, err := s.ReviewBlock(ctx, p.ID, "main", sb.Block.ID, "fr", approveFr(""))
	require.NoError(t, err, "the same review lands once the push has ended")
	status, decision = frState(t, s, p.ID, sb)
	assert.Equal(t, model.TargetStatusEstablished, status)
	require.NotNil(t, decision)
	assert.Equal(t, "ada", decision.DecidedBy)
}

// A bounded write lands when the push ends within the bound.
func TestBoundedStreamWriteLandsWhenThePushEnds(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	sb := seedStreamWaitBlock(t, s, p.ID)
	end := holdStreamAsPush(t, s, p.ID)

	done := make(chan error, 1)
	ctx := platstore.WithStreamWait(t.Context(), time.Minute)
	go func() {
		_, err := s.ReviewBlock(ctx, p.ID, "main", sb.Block.ID, "fr", approveFr(""))
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the review ended during the push: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	end()
	require.NoError(t, <-done)
}

// A write with no bound, as the worker makes, waits for the push and lands.
func TestUnboundedStreamWriteWaitsForThePush(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	seedStreamWaitBlock(t, s, p.ID)
	end := holdStreamAsPush(t, s, p.ID)

	done := make(chan error, 1)
	go func() {
		_, err := s.UpsertUnitDecisions(t.Context(), p.ID, "main", []venue.UnitDecision{{ItemName: "a.json", Unit: "u", Variant: "fr", Status: "translated"}})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the write ended during the push: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	end()
	require.NoError(t, <-done)
	d, err := s.GetUnitDecision(t.Context(), p.ID, "main", "a.json", "u", "fr")
	require.NoError(t, err)
	assert.NotNil(t, d)
}

// With many more waiting reviews than the pool has connections, a request
// that does not touch the stream is still answered.
func TestWaitingReviewsLeaveThePoolFree(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	sb := seedStreamWaitBlock(t, s, p.ID)
	const pool = 4
	// The SQL ceiling at or below the pgx pool, as the server sets it.
	storage.ConfigureSQLOverPool(s.db.DB, pool)
	holdStreamAsPush(t, s, p.ID)

	const wait = 3 * time.Second
	ctx := platstore.WithStreamWait(t.Context(), wait)
	var wg sync.WaitGroup
	errs := make(chan error, 10*pool)
	for range cap(errs) {
		wg.Go(func() {
			_, err := s.ReviewBlock(ctx, p.ID, "main", sb.Block.ID, "fr", approveFr(""))
			errs <- err
		})
	}
	time.Sleep(200 * time.Millisecond) // the reviews are waiting by now
	for range 10 {
		start := time.Now()
		_, err := s.GetProject(t.Context(), p.ID)
		require.NoError(t, err)
		assert.Less(t, time.Since(start), wait/3)
	}
	assert.Empty(t, errs, "the reviews were still waiting while the request was answered")
	wg.Wait()
	close(errs)
	for err := range errs {
		require.ErrorIs(t, err, platstore.ErrStreamBusy)
	}
}

// The status a review moves and its record land together: a record the ledger
// refuses leaves the status where it was.
func TestReviewBlockLandsWholeOrNotAtAll(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	sb := seedStreamWaitBlock(t, s, p.ID)

	_, err := s.ReviewBlock(t.Context(), p.ID, "main", sb.Block.ID, "fr", approveFr(strings.Repeat("x", 1<<20)))
	require.Error(t, err)
	status, decision := frState(t, s, p.ID, sb)
	assert.NotEqual(t, model.TargetStatusEstablished, status)
	assert.Nil(t, decision)

	_, err = s.ReviewBlock(t.Context(), p.ID, "main", "no-such-block", "fr", approveFr(""))
	require.ErrorIs(t, err, sql.ErrNoRows)
}
