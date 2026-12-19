package sqlitestore

import (
	"bytes"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/workspace"
)

// segmentObject is one segment under writer, named after its first operation.
func segmentObject(writer string, n int) platstore.ContextObject {
	return platstore.ContextObject{
		Name: workspace.SegmentName(writer, fmt.Sprintf("%024d", n)),
		Data: fmt.Appendf(nil, "%s %d\n", writer, n),
	}
}

// The first account to write a segment under a writer id holds it. Another
// account's new segment under it is refused and not stored, the same bytes
// again change nothing, and the holder goes on writing.
func TestContextWriters_HeldByTheFirstAccount(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	a, b := platstore.Member("member-a"), platstore.Member("member-b")

	first := segmentObject("w1", 1)
	require.NoError(t, s.PutContextObjects(ctx, p.ID, a, []platstore.ContextObject{first}))

	second := segmentObject("w1", 2)
	require.NoError(t, s.CheckContextWriters(ctx, p.ID, a, []string{second.Name}))
	err := s.CheckContextWriters(ctx, p.ID, b, []string{second.Name})
	require.ErrorIs(t, err, platstore.ErrContextWriterHeld, "the check answers as the put does")
	err = s.PutContextObjects(ctx, p.ID, b, []platstore.ContextObject{second})
	var held *platstore.ContextWriterHeldError
	require.ErrorAs(t, err, &held)
	assert.Equal(t, "w1", held.Writer)
	_, err = s.GetContextObject(ctx, p.ID, second.Name)
	require.ErrorIs(t, err, platstore.ErrNoContextObject, "the refused segment is not stored")

	require.NoError(t, s.PutContextObjects(ctx, p.ID, b, []platstore.ContextObject{first}), "the same bytes again change nothing")
	require.NoError(t, s.PutContextObjects(ctx, p.ID, b, []platstore.ContextObject{segmentObject("w2", 3)}), "b holds a writer id of its own")
	require.NoError(t, s.PutContextObjects(ctx, p.ID, a, []platstore.ContextObject{second}), "the holder goes on writing")
}

// A writer id a claim token holds passes to the member who redeemed the
// claim, and to no other member.
func TestContextWriters_AClaimPassesOnlyToItsRedeemer(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	token := platstore.Pusher{Claim: p.ID}

	require.NoError(t, s.PutContextObjects(ctx, p.ID, token, []platstore.ContextObject{segmentObject("w1", 1)}))
	require.NoError(t, s.PutContextObjects(ctx, p.ID, token, []platstore.ContextObject{segmentObject("w1", 2)}), "the claim token goes on writing")

	other := platstore.Member("member-other")
	err := s.PutContextObjects(ctx, p.ID, other, []platstore.ContextObject{segmentObject("w1", 3)})
	require.ErrorIs(t, err, platstore.ErrContextWriterHeld, "before the claim is redeemed, no member takes it over")

	require.NoError(t, s.RecordClaimRedeemer(ctx, p.ID, "member-redeemer"))
	err = s.PutContextObjects(ctx, p.ID, other, []platstore.ContextObject{segmentObject("w1", 3)})
	require.ErrorIs(t, err, platstore.ErrContextWriterHeld, "a member who did not redeem the claim is refused")
	require.ErrorIs(t, s.CheckContextWriters(ctx, p.ID, other, []string{segmentObject("w1", 3).Name}), platstore.ErrContextWriterHeld)

	redeemer := platstore.Member("member-redeemer")
	require.NoError(t, s.CheckContextWriters(ctx, p.ID, redeemer, []string{segmentObject("w1", 3).Name}))
	require.NoError(t, s.PutContextObjects(ctx, p.ID, redeemer, []platstore.ContextObject{segmentObject("w1", 3)}))
	err = s.PutContextObjects(ctx, p.ID, token, []platstore.ContextObject{segmentObject("w1", 4)})
	require.ErrorIs(t, err, platstore.ErrContextWriterHeld, "after the takeover the member holds it")
}

// Two accounts that push the first segment under one writer id at once: one
// holds it, and the other is refused.
func TestContextWriters_ConcurrentFirstPushes(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	for round := range 10 {
		writer := fmt.Sprintf("race%d", round)
		var (
			wg    sync.WaitGroup
			start = make(chan struct{})
			errs  [2]error
		)
		for i, who := range []string{"member-a", "member-b"} {
			wg.Go(func() {
				<-start
				errs[i] = s.PutContextObjects(ctx, p.ID, platstore.Member(who), []platstore.ContextObject{segmentObject(writer, 2*round+i+1)})
			})
		}
		close(start)
		wg.Wait()
		won := 0
		for _, err := range errs {
			if err == nil {
				won++
				continue
			}
			require.ErrorIs(t, err, platstore.ErrContextWriterHeld, "round %d", round)
		}
		require.Equal(t, 1, won, "round %d: exactly one first push holds the writer id", round)
		names, err := s.ListContextObjects(ctx, p.ID, workspace.RemoteLogDir)
		require.NoError(t, err)
		stored := 0
		for _, name := range names {
			if workspace.SegmentWriter(name) == writer {
				stored++
			}
		}
		assert.Equal(t, 1, stored, "round %d: only the winner's segment is stored", round)
	}
}

// Version 70 opens a store from before it: each writer id already in a log is
// held by whoever pushed its newest stamped segment. The server's writer id
// and a writer id with no stamped segment are held by nobody.
func TestMigrations_WriterIDsAreHeldByTheirEarliestPusher(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "store.db")
	s, err := NewSQLiteStore(dbPath)
	require.NoError(t, err)
	ctx := t.Context()
	p := createTestProject(t, s)
	insert := func(obj platstore.ContextObject, by, claim string, server bool, pushedAt string) {
		t.Helper()
		_, err := s.db.ExecContext(ctx,
			`INSERT INTO context_objects (project_id, name, data, sha256, pushed_by, pushed_claim, pushed_server, pushed_at)
			 VALUES (?, ?, ?, '', ?, ?, ?, ?)`, p.ID, obj.Name, obj.Data, by, claim, server, pushedAt)
		require.NoError(t, err)
	}
	for _, stmt := range []string{
		`DROP TABLE context_writers`,
		`DROP TABLE context_claim_redeemers`,
		`DELETE FROM schema_migrations WHERE version >= 70`,
	} {
		_, err = s.db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	// w1: another account pushed later, under a name that sorts last.
	insert(segmentObject("w1", 1), "member-a", "", false, "2026-12-01T00:01:00Z")
	insert(segmentObject("w1", 9), "member-b", "", false, "2026-12-01T00:02:00Z")
	// w4: the earliest push carries the name that sorts last.
	insert(segmentObject("w4", 2), "member-c", "", false, "2026-12-01T00:05:00Z")
	insert(segmentObject("w4", 8), "member-d", "", false, "2026-12-01T00:03:00Z")
	insert(segmentObject("w2", 3), "", p.ID, false, "2026-12-01T00:01:00Z")
	insert(segmentObject("w3", 4), "", "", false, "2026-12-01T00:01:00Z")
	insert(segmentObject(platstore.ServerWriter, 5), "", "", true, "2026-12-01T00:01:00Z")
	require.NoError(t, s.Close())

	logged := captureLog(t)
	reopened, err := NewSQLiteStore(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = reopened.Close() })
	holders := map[string][2]string{}
	rows, err := reopened.db.QueryContext(ctx, `SELECT writer, holder_user, holder_claim FROM context_writers WHERE project_id = ?`, p.ID)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var w, user, claim string
		require.NoError(t, rows.Scan(&w, &user, &claim))
		holders[w] = [2]string{user, claim}
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[string][2]string{"w1": {"member-a", ""}, "w4": {"member-d", ""}, "w2": {"", p.ID}}, holders)
	require.ErrorIs(t, reopened.CheckContextWriters(ctx, p.ID, platstore.Member("member-b"), []string{segmentObject("w1", 10).Name}), platstore.ErrContextWriterHeld)
	assert.Contains(t, logged.String(), "writer=w1")
	assert.Contains(t, logged.String(), "writer=w4")
	assert.NotContains(t, logged.String(), "writer=w2", "one account pushed under it")
}

// The holder of each writer id and the member who redeemed a claim go with
// the project. A project created later under the same id starts with neither,
// so the earlier redeemer takes over nothing its claim token pushes.
func TestContextWriters_GoWithTheProject(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	require.NoError(t, s.PutContextObjects(ctx, p.ID, platstore.Pusher{Claim: p.ID}, []platstore.ContextObject{segmentObject("w1", 1)}))
	require.NoError(t, s.RecordClaimRedeemer(ctx, p.ID, "member-earlier"))
	require.NoError(t, s.PutContextObjects(ctx, p.ID, platstore.Member("member-earlier"), []platstore.ContextObject{segmentObject("w1", 2)}))

	require.NoError(t, s.DeleteProject(ctx, p.ID))
	again := &platstore.Project{ID: p.ID, Name: "Again", DefaultSourceLanguage: p.DefaultSourceLanguage}
	require.NoError(t, s.CreateProject(ctx, again))

	token := platstore.Pusher{Claim: p.ID}
	require.NoError(t, s.PutContextObjects(ctx, p.ID, token, []platstore.ContextObject{segmentObject("w1", 3)}),
		"the new project's claim token holds the writer id afresh")
	err := s.PutContextObjects(ctx, p.ID, platstore.Member("member-earlier"), []platstore.ContextObject{segmentObject("w1", 4)})
	require.ErrorIs(t, err, platstore.ErrContextWriterHeld, "the earlier redeemer takes over nothing")

	require.NoError(t, s.RecordClaimRedeemer(ctx, p.ID, "member-later"))
	require.ErrorIs(t, s.PutContextObjects(ctx, p.ID, platstore.Member("member-earlier"), []platstore.ContextObject{segmentObject("w1", 4)}),
		platstore.ErrContextWriterHeld)
	require.NoError(t, s.PutContextObjects(ctx, p.ID, platstore.Member("member-later"), []platstore.ContextObject{segmentObject("w1", 4)}),
		"the member who redeemed the new claim takes it over")
}

// captureLog sends the default logger to a buffer for the rest of the test.
func captureLog(t *testing.T) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

// syncBuffer is a bytes.Buffer safe for concurrent writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
