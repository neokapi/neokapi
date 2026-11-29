package event

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lostBus is a bus whose every publish is lost: the shape of a process that
// died between the commit and the publish, or a Redis that refused the event.
type lostBus struct{ lost atomic.Int64 }

func (b *lostBus) Publish(platev.Event) { b.lost.Add(1) }
func (b *lostBus) Subscribe(platev.EventType, platev.EventHandler) *platev.Subscription {
	return &platev.Subscription{}
}
func (b *lostBus) SubscribeAll(platev.EventHandler) *platev.Subscription {
	return &platev.Subscription{}
}
func (b *lostBus) SubscribeGroup(string, platev.GroupHandler) *platev.Subscription {
	return &platev.Subscription{}
}
func (b *lostBus) Unsubscribe(*platev.Subscription) {}
func (b *lostBus) Close()                           {}

// outboxHarness is a migrated database with the content store, the audit
// logger (on a bus nothing publishes to) and a relay with no grace period.
type outboxHarness struct {
	db    *sql.DB
	pdb   *bstore.PostgresStore
	al    *AuditLogger
	relay *AuditOutboxRelay
}

func newOutboxHarness(t *testing.T) *outboxHarness {
	t.Helper()
	pg := pgtest.NewTestDB(t)
	inner, err := bstore.NewPostgresStoreFromDB(pg)
	require.NoError(t, err)
	bus := NewChannelEventBus()
	t.Cleanup(bus.Close)
	al := NewAuditLogger(pg.DB, bus)
	t.Cleanup(al.Close)
	relay := NewAuditOutboxRelay(al, 0, 0)
	// Due at once, so a test relays without waiting out the production grace.
	relay.grace = time.Nanosecond
	return &outboxHarness{db: pg.DB, pdb: inner, al: al, relay: relay}
}

func (h *outboxHarness) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, h.db.QueryRowContext(context.Background(), query, args...).Scan(&n))
	return n
}

func (h *outboxHarness) intents(t *testing.T) int {
	return h.count(t, `SELECT COUNT(*) FROM audit_outbox`)
}

func (h *outboxHarness) project(t *testing.T) string {
	t.Helper()
	p := &store.Project{Name: "Outbox", DefaultSourceLanguage: model.LocaleEnglish}
	require.NoError(t, h.pdb.CreateProject(t.Context(), p))
	return p.ID
}

// A content write whose publish is lost still gets its audit row: the intent
// committed with the blocks, and the relay appends it.
func TestAuditOutbox_LostPublishIsRelayed(t *testing.T) {
	h := newOutboxHarness(t)
	ctx := t.Context()
	projectID := h.project(t)
	bus := &lostBus{}
	es := NewEventEmittingStore(h.pdb, bus)

	require.NoError(t, es.StoreBlocks(ctx, projectID, "main", []*model.Block{model.NewBlock("b1", "Hello")}))
	_, err := es.UpdateBlock(ctx, projectID, "main", "b1", func(sb *venue.StoredBlock) error {
		sb.Block.SetTargetText(model.LocaleID("fr"), "Bonjour")
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, es.DeleteBlock(ctx, projectID, "main", "b1"))

	assert.EqualValues(t, 3, bus.lost.Load(), "every event was published, and every one was lost")
	assert.Equal(t, 3, h.intents(t), "each write committed its audit intent")
	assert.Equal(t, 0, h.count(t, `SELECT COUNT(*) FROM audit_log`))

	n, err := h.relay.RelayOnce(ctx)
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	assert.Equal(t, 0, h.intents(t))
	assert.Equal(t, 2, h.count(t, `SELECT COUNT(*) FROM audit_log WHERE project_id = $1 AND event_type = $2`,
		projectID, string(platev.EventBlockUpdated)))
	assert.Equal(t, 1, h.count(t, `SELECT COUNT(*) FROM audit_log WHERE project_id = $1 AND event_type = $2`,
		projectID, string(platev.EventBlockDeleted)))

	v, err := h.al.VerifyChain(ctx, projectID)
	require.NoError(t, err)
	assert.True(t, v.Valid, "%+v", v)
	assert.Equal(t, 3, v.Rows)

	// A second pass finds nothing left to append.
	n, err = h.relay.RelayOnce(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
}

// A write that fails leaves no intent, and the intent it staged is not
// written by the next write on the same context.
func TestAuditOutbox_FailedWriteRecordsNothing(t *testing.T) {
	h := newOutboxHarness(t)
	ctx, _ := auditoutbox.Ensure(t.Context())
	projectID := h.project(t)
	es := NewEventEmittingStore(h.pdb, &lostBus{})
	require.NoError(t, es.StoreBlocks(ctx, projectID, "main", []*model.Block{model.NewBlock("b1", "Hello")}))
	require.Equal(t, 1, h.intents(t))

	_, err := es.UpdateBlock(ctx, projectID, "main", "missing", func(*venue.StoredBlock) error { return nil })
	require.Error(t, err)
	refused := errors.New("refused")
	_, err = es.UpdateBlock(ctx, projectID, "main", "b1", func(*venue.StoredBlock) error { return refused })
	require.ErrorIs(t, err, refused)
	assert.Equal(t, 1, h.intents(t), "a write that did not happen records nothing")

	_, err = es.UpdateBlock(ctx, projectID, "main", "b1", func(*venue.StoredBlock) error { return nil })
	require.NoError(t, err)
	assert.Equal(t, 2, h.intents(t))
	assert.Equal(t, 0, h.count(t, `SELECT COUNT(*) FROM audit_outbox WHERE payload LIKE '%missing%'`),
		"the failed write's event did not ride on the next write")
}

// An event the write's callback stages while it holds the row commits with
// the row: the way a review decision records the rungs it moved.
func TestAuditOutbox_EventStagedInsideTheWriteCommitsWithIt(t *testing.T) {
	h := newOutboxHarness(t)
	ctx, batch := auditoutbox.Ensure(t.Context())
	projectID := h.project(t)
	es := NewEventEmittingStore(h.pdb, &lostBus{})
	require.NoError(t, es.StoreBlocks(ctx, projectID, "main", []*model.Block{model.NewBlock("b1", "Hello")}))

	var decided *auditoutbox.Intent
	_, err := es.UpdateBlock(ctx, projectID, "main", "b1", func(*venue.StoredBlock) error {
		decided = batch.Stage(platev.Event{Type: platev.EventReviewDecided, ProjectID: projectID, ResourceType: "block", ResourceID: "b1"})
		return nil
	})
	require.NoError(t, err)
	decided.Settle()
	assert.True(t, decided.Written())
	assert.Equal(t, 1, h.count(t, `SELECT COUNT(*) FROM audit_outbox WHERE event_id = $1 AND event_type = $2`,
		decided.Event().ID, string(platev.EventReviewDecided)))
}

// The relay and the consumer delivering the same event write one row,
// whichever reaches it first and when they race.
func TestAuditOutbox_RelayAndConsumerAppendOnce(t *testing.T) {
	h := newOutboxHarness(t)
	ctx := t.Context()
	const ws = "ws-once"

	stage := func(i int) platev.Event {
		ev := auditoutbox.Stamp(auditEvent(ws, platev.EventMemberRoleChanged, fmt.Sprintf("u%d", i), time.Now()))
		require.NoError(t, auditoutbox.WriteEvents(ctx, h.db, ev))
		return ev
	}

	// Consumer first: it settles the intent, and the relay has nothing to do.
	ev := stage(0)
	require.NoError(t, h.al.handleEvent(ev))
	n, err := h.relay.RelayOnce(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)

	// Relay first: the consumer's insert conflicts on the event id.
	ev = stage(1)
	n, err = h.relay.RelayOnce(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	require.NoError(t, h.al.handleEvent(ev))
	assert.Equal(t, 2, countAuditRows(t, h.db, ws))

	// Both at once, over many events.
	const racing = 30
	evs := make([]platev.Event, racing)
	for i := range evs {
		evs[i] = stage(10 + i)
	}
	var wg sync.WaitGroup
	errs := make(chan error, racing+1)
	wg.Go(func() {
		if _, err := h.relay.RelayOnce(ctx); err != nil {
			errs <- err
		}
	})
	for _, ev := range evs {
		wg.Go(func() {
			if err := h.al.handleEvent(ev); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, 2+racing, countAuditRows(t, h.db, ws), "one row per event")
	assert.Equal(t, 0, h.intents(t))
	v, err := h.al.VerifyChain(ctx, ws)
	require.NoError(t, err)
	assert.True(t, v.Valid, "%+v", v)
}

// Concurrent writes, some delivered by the bus and some only by the relay,
// leave one chain that verifies and a report with nothing missing.
func TestAuditOutbox_ChainVerifiesAfterConcurrentWrites(t *testing.T) {
	pg := pgtest.NewTestDB(t)
	inner, err := bstore.NewPostgresStoreFromDB(pg)
	require.NoError(t, err)
	bus := NewChannelEventBus()
	t.Cleanup(bus.Close)
	al := NewAuditLogger(pg.DB, bus)
	t.Cleanup(al.Close)
	relay := NewAuditOutboxRelay(al, 0, 0)
	relay.grace = time.Nanosecond

	ctx := t.Context()
	p := &store.Project{Name: "Concurrent", DefaultSourceLanguage: model.LocaleEnglish}
	require.NoError(t, inner.CreateProject(ctx, p))
	delivered := NewEventEmittingStore(inner, bus)
	lost := NewEventEmittingStore(inner, &lostBus{})

	const writers, perWriter = 8, 5
	var wg sync.WaitGroup
	errs := make(chan error, writers*perWriter)
	for w := range writers {
		es := delivered
		if w%2 == 1 {
			es = lost
		}
		wg.Go(func() {
			for i := range perWriter {
				id := fmt.Sprintf("w%d-b%d", w, i)
				if err := es.StoreBlocks(ctx, p.ID, "main", []*model.Block{model.NewBlock(id, id)}); err != nil {
					errs <- err
				}
			}
		})
	}
	wg.Go(func() {
		for range 5 {
			if _, err := relay.RelayOnce(ctx); err != nil {
				errs <- err
			}
		}
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	_, err = relay.RelayOnce(ctx)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		var n int
		_ = pg.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log WHERE project_id = $1`, p.ID).Scan(&n)
		return n == writers*perWriter
	}, 10*time.Second, 20*time.Millisecond, "every write has its row")

	v, err := al.VerifyChain(ctx, p.ID)
	require.NoError(t, err)
	assert.True(t, v.Valid, "%+v", v)
	assert.Equal(t, writers*perWriter, v.Rows)

	rep, err := al.GapReport(ctx, AuditGapQuery{OlderThan: time.Nanosecond})
	require.NoError(t, err)
	assert.Empty(t, rep.UndeliveredIntents)
	assert.Empty(t, rep.BrokenChains)
}

// A membership write stages its event on the statement's transaction; a
// write that changed nothing records nothing.
func TestAuditOutbox_MembershipWritesCommitTheirIntent(t *testing.T) {
	pg := pgtest.NewTestDB(t)
	_, err := bstore.NewPostgresStoreFromDB(pg)
	require.NoError(t, err)
	as, err := auth.NewAuthStoreFromDB(pg)
	require.NoError(t, err)
	ctx := t.Context()

	owner := &platauth.User{ID: "u-owner", Email: "owner@example.com", Name: "Owner"}
	require.NoError(t, as.CreateUser(ctx, owner))
	member := &platauth.User{ID: "u-member", Email: "member@example.com", Name: "Member"}
	require.NoError(t, as.CreateUser(ctx, member))
	ws := &platauth.Workspace{Slug: "outbox-ws", Name: "Outbox"}
	require.NoError(t, as.CreateWorkspace(ctx, ws))

	count := func() int {
		var n int
		require.NoError(t, pg.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_outbox WHERE workspace_id = $1`, ws.ID).Scan(&n))
		return n
	}

	added, in := auditoutbox.Stage(ctx, platev.Event{Type: platev.EventMemberAdded, WorkspaceID: ws.ID, ResourceID: member.ID})
	require.NoError(t, as.AddMember(added, ws.ID, member.ID, platauth.RoleMember))
	in.Settle()
	assert.True(t, in.Written())
	assert.Equal(t, 1, count())

	missing, in := auditoutbox.Stage(ctx, platev.Event{Type: platev.EventMemberRoleChanged, WorkspaceID: ws.ID, ResourceID: "nobody"})
	require.Error(t, as.UpdateRole(missing, ws.ID, "nobody", platauth.RoleAdmin))
	in.Settle()
	assert.Equal(t, 1, count(), "a role change on no membership records nothing")

	removed, in := auditoutbox.Stage(ctx, platev.Event{Type: platev.EventMemberRemoved, WorkspaceID: ws.ID, ResourceID: member.ID})
	require.NoError(t, as.RemoveMember(removed, ws.ID, member.ID))
	in.Settle()
	assert.Equal(t, 2, count())
}

// A push's audit intents commit with the push or not at all.
func TestAuditOutbox_PushTransactionCarriesItsIntents(t *testing.T) {
	h := newOutboxHarness(t)
	ctx := t.Context()
	type writer interface {
		WriteAuditIntents(context.Context, []platev.Event) error
		CorrelationID() string
	}
	ev := auditoutbox.Stamp(platev.Event{Type: platev.EventSourceApprovalProposed, ProjectID: "p-push"})

	rolledBack := errors.New("the push failed after its proposals")
	err := h.pdb.ApplyPush(ctx, func(tx store.PushApplier) error {
		w, ok := tx.(writer)
		require.True(t, ok, "a push transaction records audit intents")
		assert.NotEmpty(t, w.CorrelationID())
		require.NoError(t, w.WriteAuditIntents(ctx, []platev.Event{ev}))
		return rolledBack
	})
	require.ErrorIs(t, err, rolledBack)
	assert.Equal(t, 0, h.intents(t))

	require.NoError(t, h.pdb.ApplyPush(ctx, func(tx store.PushApplier) error {
		return tx.(writer).WriteAuditIntents(ctx, []platev.Event{ev})
	}))
	assert.Equal(t, 1, h.intents(t))
}

// tableDigest fingerprints every row of a table, to show a reader left it as
// it found it.
func tableDigest(t *testing.T, db *sql.DB, table, order string) string {
	t.Helper()
	var d sql.NullString
	require.NoError(t, db.QueryRowContext(context.Background(),
		`SELECT md5(string_agg(t::text, '|' ORDER BY `+order+`)) FROM `+table+` t`).Scan(&d))
	return d.String
}

// The gap report finds an intent nothing appended, a change set no audit row
// names and a tampered row, and writes nothing while it looks.
func TestAuditGapReport_FindsGapsAndTamperAndWritesNothing(t *testing.T) {
	h := newOutboxHarness(t)
	ctx := t.Context()
	projectID := h.project(t)

	// A tampered chain.
	const ws = "ws-gaps"
	base := time.Now().UTC().Truncate(time.Microsecond)
	for i := range 3 {
		appendAudit(t, h.al, auditEvent(ws, platev.EventMemberRoleChanged, "mallory", base.Add(time.Duration(i)*time.Second)))
	}
	rows := fetchChain(t, h.db, ws)
	require.Len(t, rows, 3)
	bypassAppendOnly(t, h.db, func() {
		_, err := h.db.ExecContext(ctx, `UPDATE audit_log SET actor = 'someone-else' WHERE id = $1`, rows[1].id)
		require.NoError(t, err)
	})

	// An intent committed an hour ago that nothing appended, one committed
	// a moment ago (in flight), and an old one whose row the trail holds.
	gap := auditoutbox.Stamp(platev.Event{Type: platev.EventMemberAdded, WorkspaceID: ws, ResourceID: "u-gap"})
	fresh := auditoutbox.Stamp(platev.Event{Type: platev.EventMemberAdded, WorkspaceID: ws, ResourceID: "u-fresh"})
	held := auditoutbox.Stamp(auditEvent("ws-held", platev.EventMemberAdded, "u-held", time.Now()))
	require.NoError(t, auditoutbox.WriteEvents(ctx, h.db, gap, fresh, held))
	appendAudit(t, h.al, held)
	_, err := h.db.ExecContext(ctx,
		`UPDATE audit_outbox SET created_at = NOW() - INTERVAL '1 hour' WHERE event_id IN ($1, $2)`, gap.ID, held.ID)
	require.NoError(t, err)

	// A change set no audit row names, and one a row names by request id.
	for _, cid := range []string{"cid-unrecorded", "cid-recorded"} {
		_, err := h.db.ExecContext(ctx,
			`INSERT INTO change_log (project_id, block_id, change_type, stream, correlation_id, logged_at)
			 VALUES ($1, 'b1', 'source_updated', 'main', $2, NOW() - INTERVAL '1 hour')`, projectID, cid)
		require.NoError(t, err)
	}
	named := auditEvent("ws-named", platev.EventBlockUpdated, "alice", time.Now().Add(-time.Hour))
	named.ID = "evt-named"
	named.RequestID = "cid-recorded"
	appendAudit(t, h.al, named)

	digests := func() map[string]string {
		return map[string]string{
			"audit_log":    tableDigest(t, h.db, "audit_log", "id"),
			"audit_outbox": tableDigest(t, h.db, "audit_outbox", "event_id"),
			"change_log":   tableDigest(t, h.db, "change_log", "seq"),
		}
	}
	before := digests()

	rep, err := h.al.GapReport(ctx, AuditGapQuery{OlderThan: 5 * time.Minute})
	require.NoError(t, err)

	require.Len(t, rep.UndeliveredIntents, 1)
	assert.Equal(t, gap.ID, rep.UndeliveredIntents[0].EventID)
	assert.Equal(t, string(platev.EventMemberAdded), rep.UndeliveredIntents[0].EventType)

	require.Len(t, rep.UnrecordedChangeSets, 1)
	assert.Equal(t, "cid-unrecorded", rep.UnrecordedChangeSets[0].CorrelationID)
	assert.Equal(t, projectID, rep.UnrecordedChangeSets[0].ProjectID)
	assert.Equal(t, 1, rep.UnrecordedChangeSets[0].Changes)

	require.Len(t, rep.BrokenChains, 1)
	assert.Equal(t, ws, rep.BrokenChains[0].ChainKey)
	assert.Equal(t, rows[1].id, rep.BrokenChains[0].BrokenAt)
	assert.Equal(t, 3, rep.ChainsVerified, "ws-gaps, ws-held and ws-named")
	assert.False(t, rep.Complete)

	assert.Equal(t, before, digests(), "the report changed no row")

	// One chain on request.
	one, err := h.al.GapReport(ctx, AuditGapQuery{ChainKey: "ws-held"})
	require.NoError(t, err)
	assert.Equal(t, 1, one.ChainsVerified)
	assert.Empty(t, one.BrokenChains)

	// The limit truncates and says so.
	_, err = h.db.ExecContext(ctx,
		`UPDATE audit_outbox SET created_at = NOW() - INTERVAL '1 hour' WHERE event_id = $1`, fresh.ID)
	require.NoError(t, err)
	capped, err := h.al.GapReport(ctx, AuditGapQuery{Limit: 1})
	require.NoError(t, err)
	assert.Len(t, capped.UndeliveredIntents, 1)
	assert.True(t, capped.UndeliveredIntentsTruncated)
}
