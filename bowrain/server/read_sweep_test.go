package server

import (
	"cmp"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/contextnav"
)

// storeFault makes one statement of a request fail. It travels in the request's
// context, so only the statements of that request count.
type storeFault struct {
	// at is the statement that fails, counted from 1. 0 fails none.
	at atomic.Int64
	// sent counts the statements.
	sent atomic.Int64
}

// storeFaultText is what the failing statement says. No answer may hold it.
const storeFaultText = `ERROR: relation "ledger_secret" is locked`

type storeFaultKey struct{}

func faultHere(ctx context.Context) error {
	f, ok := ctx.Value(storeFaultKey{}).(*storeFault)
	if ok && f.sent.Add(1) == f.at.Load() {
		return errors.New(storeFaultText)
	}
	return nil
}

// faultyConnector hands out connections whose statements a storeFault can fail.
type faultyConnector struct{ driver.Connector }

func (c faultyConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &faultyConn{Conn: conn.(*stdlib.Conn)}, nil
}

type faultyConn struct{ *stdlib.Conn }

func (c *faultyConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if err := faultHere(ctx); err != nil {
		return nil, err
	}
	return c.Conn.QueryContext(ctx, q, args)
}

func (c *faultyConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if err := faultHere(ctx); err != nil {
		return nil, err
	}
	return c.Conn.ExecContext(ctx, q, args)
}

// newFaultyDB is a test database whose statements a storeFault can fail.
func newFaultyDB(t *testing.T) *storage.PgDB {
	t.Helper()
	db := pgtest.NewTestDB(t)
	faulty := storage.WrapPgDB(sql.OpenDB(faultyConnector{stdlib.GetPoolConnector(db.Pool())}), db.ConnStr(), db.Pool())
	storage.ConfigureSQLOverPool(faulty.DB, 5)
	t.Cleanup(func() { _ = faulty.DB.Close() })
	return faulty
}

// TestReads_AStoreThatFailsIsNotAnAnswer asks every read route of the API with
// each statement it sends failing in turn. A person or a program that reads
// "not found", "not permitted" or "conflict" gives up or starts again, so a
// failed read is never answered with a 4xx, and what the store said stays in
// the log.
func TestReads_AStoreThatFailsIsNotAnAnswer(t *testing.T) {
	db := newFaultyDB(t)
	w := newReviewQueueWorkspaceOn(t, db)
	ctx := t.Context()
	srv := w.srv
	srv.ActivityStore = bstore.NewActivityStore(db.DB)
	srv.AuditLogger = event.NewAuditLogger(db.DB, srv.EventBus)
	srv.AutomationRuleStore = event.NewRuleStore(db.DB)
	srv.AutomationRunStore = bstore.NewAutomationRunStore(db.DB)
	srv.ConnectorConfigStore = bstore.NewConnectorConfigStore(db.DB, nil)
	srv.ConvergenceRunStore = bstore.NewConvergenceRunStore(db.DB)
	srv.DeliveryBars = bstore.NewDeliveryBarStore(db.DB)
	srv.DigestStore = bstore.NewDigestStore(db.DB)
	srv.FlowDefStore = bstore.NewFlowDefStore(db.DB)
	srv.NotificationStore = bstore.NewNotificationStore(db.DB)
	srv.PreferenceStore = bstore.NewPreferenceStore(db.DB)
	srv.ReviewQueueStore = bstore.NewReviewQueueStore(db.DB)
	srv.TaskStore = bstore.NewTaskStore(db.DB)

	blocks, err := srv.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: w.alpha, Stream: "main", ItemName: "zz-review.md"})
	require.NoError(t, err)
	require.NotEmpty(t, blocks)
	require.NoError(t, srv.ContentStore.CreateStreamTag(ctx, &platstore.StreamTag{ProjectID: w.alpha, Stream: "main", Name: "v1"}))
	coll := &platstore.Collection{ProjectID: w.alpha, Stream: "main", Name: "Guides"}
	require.NoError(t, srv.ContentStore.CreateCollection(ctx, coll))
	voices, err := srv.voiceIn(w.wsID).ListProfiles(ctx, w.wsID)
	require.NoError(t, err)
	require.NotEmpty(t, voices)

	// What :id names on a route that is not a project's.
	other := map[string]string{
		"/api/v1/:ws/changesets/":     w.changes["pushed from beta"].ID,
		"/api/v1/:ws/voice-profiles/": voices[0].ID,
	}
	// What a route needs beside, or instead of, the names every route is sent.
	const names = "locale=fr&target_locale=fr&item=zz-review.md&document=zz-review.md&ids=c-kept&stream=main&q=work"
	asks := map[string]string{
		"/api/v1/:ws/review/queue":           "locale=fr",
		"/api/v1/:ws/:id/context/objects":    "dir=log/",
		"/api/v1/:ws/:id/context/neighbours": "node=" + url.QueryEscape("document:zz-review.md"),
		"/api/v1/:ws/:id/context/lens":       "lens=terms",
		"/api/v1/:ws/:id/context/impact":     "kind=term_rule&term=work&replacement=job&locale=fr",
		"/api/v1/:ws/:id/context/explain":    "path=zz-review.md",
	}
	fill := func(route string) string {
		id := w.alpha
		for prefix, named := range other {
			if strings.HasPrefix(route, prefix) {
				id = named
			}
		}
		return strings.NewReplacer(
			":ws", w.slug, ":id", id, ":ref", "main", ":stream", "main", ":bid", blocks[0].Block.ID,
			":cid", map[bool]string{true: "c-kept", false: coll.ID}[strings.Contains(route, "concepts/")],
			":tag", "v1", ":project", w.beta, ":uid", w.ownerID, ":locale", "fr",
		).Replace(route) + "?" + cmp.Or(asks[route], names)
	}
	ask := func(route string, at int64) (*httptest.ResponseRecorder, int64) {
		f := &storeFault{}
		f.at.Store(at)
		req := httptest.NewRequest(http.MethodGet, fill(route), nil)
		req = req.WithContext(context.WithValue(req.Context(), storeFaultKey{}, f))
		req.Header.Set("Authorization", "Bearer "+w.owner())
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		return rec, f.sent.Load()
	}

	// A block of the context graph is named by the key its document lists it under.
	rec, _ := ask("/api/v1/:ws/:id/context/neighbours", 0)
	var document contextnav.NeighboursAnswer
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &document), rec.Body.String())
	for _, shelf := range document.Shelves {
		for _, it := range shelf.Items {
			if it.Ref.Kind == contextnav.KindBlock {
				asks["/api/v1/:ws/:id/context/similar"] = "mode=wording&block=" + url.QueryEscape(it.Ref.ID)
			}
		}
	}

	var answered []string
	for _, r := range srv.GetEcho().Router().Routes() {
		// An event stream answers before it reads, and stays open.
		if r.Method != http.MethodGet || !strings.HasPrefix(r.Path, "/api/v1/:ws/") || strings.HasSuffix(r.Path, "/events") && r.Path != "/api/v1/:ws/:id/automations/events" {
			continue
		}
		normal, statements := ask(r.Path, 0)
		if normal.Code < http.StatusMultipleChoices {
			answered = append(answered, r.Path)
		} else if testing.Verbose() {
			t.Logf("answers %d here: %s %.120s", normal.Code, r.Path, normal.Body.String())
		}
		for at := int64(1); at <= statements; at++ {
			rec, _ := ask(r.Path, at)
			assert.NotContains(t, rec.Body.String(), "ledger_secret", "%s, statement %d", r.Path, at)
			assert.NotContains(t, rec.Header().Get("Location"), "ledger_secret", "%s, statement %d", r.Path, at)
			if normal.Code < http.StatusMultipleChoices {
				assert.False(t, rec.Code >= 400 && rec.Code < 500, "%s answers %d when statement %d of %d fails: %s",
					r.Path, rec.Code, at, statements, rec.Body.String())
			}
		}
	}
	// The sweep is worth something only while the routes answer in this fixture.
	for _, route := range []string{
		"/api/v1/:ws/members", "/api/v1/:ws/changesets/:id", "/api/v1/:ws/concepts/:cid", "/api/v1/:ws/:id",
		"/api/v1/:ws/:id/blocks/:ref/:bid", "/api/v1/:ws/:id/collections/:ref/:cid", "/api/v1/:ws/:id/streams/:stream",
		"/api/v1/:ws/:id/tags/:tag", "/api/v1/:ws/review/queue", "/api/v1/:ws/:id/context/lens",
		"/api/v1/:ws/:id/context/impact", "/api/v1/:ws/:id/context/objects",
		"/api/v1/:ws/:id/context/neighbours", "/api/v1/:ws/:id/context/similar",
	} {
		assert.Contains(t, answered, route)
	}
}
