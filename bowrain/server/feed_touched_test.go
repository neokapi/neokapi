package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bevent "github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
)

// feedTouchedOf calls the touched route for one feed entry.
func feedTouchedOf(t *testing.T, srv *Server, pid, entry, query string) (int, FeedTouchedResponse) {
	t.Helper()
	e := echo.New()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/acme/"+pid+"/feed/"+entry+"/touched?"+query, nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: pid}, {Name: "entry", Value: entry}})
	setCallerPermissions(c, fullCaller.perms)
	c.Set("user_id", fullCaller.user)
	require.NoError(t, srv.HandleFeedTouched(c))
	var out FeedTouchedResponse
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	}
	return rec.Code, out
}

// feedEntry waits for the activity recorder to file one entry of a kind.
func feedEntry(t *testing.T, srv *Server, pid string, kind bstore.FeedKind) string {
	t.Helper()
	var id string
	require.Eventually(t, func() bool {
		res, err := srv.ActivityStore.List(t.Context(), bstore.ActivityQuery{ProjectID: pid, Kinds: []bstore.FeedKind{kind}, Limit: 10})
		if err != nil || len(res.Activities) != 1 {
			return false
		}
		id = res.Activities[0].ID
		return true
	}, 5*time.Second, 20*time.Millisecond, "the %s entry is filed", kind)
	return id
}

// A push, a review roll-up and a context change each list the nodes they
// affected: the blocks the push wrote, the blocks the decisions were made on,
// and the blocks whose source holds a term rule's term. Each list is paged,
// and reading it writes nothing.
func TestFeedTouched_ListsWhatAnEntryAffected(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	bus := bevent.NewChannelEventBus()
	t.Cleanup(func() { bus.Close() })
	srv.EventBus = bus
	db := cs.SQLDB()
	srv.AuditLogger = bevent.NewAuditLogger(db, bus)
	t.Cleanup(srv.AuditLogger.Close)
	srv.ActivityStore = bstore.NewActivityStore(db)
	recorder := bevent.NewActivityRecorder(srv.ActivityStore, bus)
	t.Cleanup(recorder.Close)
	ctx := t.Context()

	b1 := &model.Block{ID: "b1", Translatable: true}
	b1.SetSourceText("Hello berth")
	b1.SetTargetText("fr", "Bonjour")
	b2 := &model.Block{ID: "b2", Translatable: true}
	b2.SetSourceText("Goodbye")
	b2.SetTargetText("fr", "Salut")
	pid, ids := seedReviewProject(t, cs, []*model.Block{b1, b2})

	// A push writes a third file under its correlation id.
	pushCtx := bstore.WithChangeContext(ctx, bstore.ChangeContext{CorrelationID: "push-corr-1"})
	require.NoError(t, cs.StoreItem(ctx, pid, "main", &platstore.Item{Name: "more.txt", Format: "txt", ItemType: "file"}))
	var pushed []*model.Block
	for _, text := range []string{"One", "Two", "Three"} {
		b := &model.Block{ID: text, Translatable: true}
		b.SetSourceText(text)
		pushed = append(pushed, b)
	}
	require.NoError(t, cs.StoreBlocksForItem(pushCtx, pid, "main", "more.txt", pushed))
	bus.Publish(platev.Event{Type: platev.EventPushCompleted, ProjectID: pid, Actor: fullCaller.user, Data: map[string]string{
		"push_id": "push-1", "stream": "main", "correlation_id": "push-corr-1", "workspace_slug": "acme",
		"files_count": "1", "blocks_count": "3",
	}})
	pushEntry := feedEntry(t, srv, pid, bstore.FeedKindPush)

	// A reviewer decides on both greetings.
	for _, bid := range []string{ids["Hello berth"], ids["Goodbye"]} {
		op := decide(at("greetings.txt", bid, "fr"), readTargetRevision(t, srv, pid, bid, "fr"), change.OutcomeEstablish)
		rec, _ := sendChanges(t, srv, pid, fullCaller, change.Set{Ops: []change.Op{op}})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	reviewEntry := feedEntry(t, srv, pid, bstore.FeedKindReviewSummary)

	// A term rule is kept in the project's context.
	tc := platev.ContextChange{WorkspaceSlug: "acme", Source: "decide", ItemKind: platev.ContextItemTermRule, ItemID: "berth", Counts: platev.ContextCounts{}}
	tc.Counts.Add(platev.ContextItemTermRule, platev.ContextOpKeep, 1)
	tc.AddSample(platev.ContextSample{Kind: platev.ContextItemTermRule, Operation: platev.ContextOpKeep, Term: "berth", Replacement: "kai"})
	bus.Publish(platev.Event{Type: platev.EventContextRecorded, ProjectID: pid, Actor: fullCaller.user, Data: tc.Data()})
	contextEntry := feedEntry(t, srv, pid, bstore.FeedKindContextChange)

	before := ledgerOf(t, cs, pid)

	t.Run("a push lists the blocks it wrote, paged", func(t *testing.T) {
		start := time.Now()
		code, out := feedTouchedOf(t, srv, pid, pushEntry, "limit=2")
		t.Logf("push touched answered in %s", time.Since(start))
		require.Equal(t, http.StatusOK, code)
		assert.Equal(t, 3, out.Total)
		require.Len(t, out.Items, 2)
		for _, it := range out.Items {
			assert.Equal(t, contextnav.KindBlock, it.Ref.Kind)
			assert.NotEmpty(t, it.Ref.ID, "a block is named by its content key")
			assert.Equal(t, "more.txt", it.Document)
			assert.Contains(t, []string{"One", "Two", "Three"}, it.Text, "a block carries its source text")
		}
		assert.Equal(t, touchedTextRunes, out.TextCap)
		_, rest := feedTouchedOf(t, srv, pid, pushEntry, "limit=2&offset=2")
		require.Len(t, rest.Items, 1)
		assert.Equal(t, 2, rest.Offset)
	})

	t.Run("a push lists what it changed first, with what the text said before", func(t *testing.T) {
		three := *pushed[2]
		three.SetSourceText("Three more")
		require.NoError(t, cs.StoreBlocksForItem(bstore.WithChangeContext(ctx, bstore.ChangeContext{CorrelationID: "push-corr-2"}),
			pid, "main", "more.txt", []*model.Block{pushed[0], pushed[1], &three, model.NewBlock("Four", "Four")}))
		entry := &bstore.Activity{ID: "second-push", WorkspaceID: "acme", ProjectID: pid, Stream: "main", Type: bstore.ActivityItemPushed,
			Kind: bstore.FeedKindPush, Data: map[string]string{"correlation_id": "push-corr-2"}}
		require.NoError(t, srv.ActivityStore.Create(ctx, entry))
		_, out := feedTouchedOf(t, srv, pid, entry.ID, "")
		require.Len(t, out.Items, 2)
		require.NotNil(t, out.Items[0].Change)
		assert.Equal(t, "Three more", model.RunsText(out.Items[0].Change.Source))
		assert.Equal(t, "Three", model.RunsText(out.Items[0].Change.Was))
		assert.Equal(t, "Four", out.Items[1].Text)
		assert.Nil(t, out.Items[1].Change)
		before = ledgerOf(t, cs, pid)
	})

	t.Run("a review roll-up lists the blocks its decisions were made on", func(t *testing.T) {
		var out FeedTouchedResponse
		require.Eventually(t, func() bool {
			_, out = feedTouchedOf(t, srv, pid, reviewEntry, "")
			return out.Total == 2
		}, 5*time.Second, 20*time.Millisecond)
		labels := []string{}
		texts := map[string]string{}
		for _, it := range out.Items {
			labels = append(labels, it.Ref.Label)
			assert.Equal(t, "greetings.txt", it.Document)
			texts[it.Text] = it.Targets["fr"]
		}
		assert.ElementsMatch(t, []string{"b1", "b2"}, labels)
		assert.Equal(t, map[string]string{"Hello berth": "Bonjour", "Goodbye": "Salut"}, texts,
			"each block carries its source and its translation per language")
	})

	t.Run("a term rule lists the blocks whose source holds the term", func(t *testing.T) {
		start := time.Now()
		code, out := feedTouchedOf(t, srv, pid, contextEntry, "")
		t.Logf("context touched answered in %s", time.Since(start))
		require.Equal(t, http.StatusOK, code)
		var blocks []string
		for _, it := range out.Items {
			if it.Ref.Kind == contextnav.KindBlock {
				blocks = append(blocks, it.Ref.Label)
				assert.Equal(t, "Hello berth", it.Text)
				assert.Equal(t, "Bonjour", it.Targets["fr"])
			}
		}
		assert.Equal(t, []string{"b1"}, blocks, "only the greeting that says berth")
	})

	t.Run("an unknown entry or another project's is not found", func(t *testing.T) {
		code, _ := feedTouchedOf(t, srv, pid, "missing", "")
		assert.Equal(t, http.StatusNotFound, code)
	})

	assert.Equal(t, before, ledgerOf(t, cs, pid), "the touched route wrote nothing")
}

// ledgerOf counts what a read must leave alone: the project's blocks, its
// decisions and its change log.
func ledgerOf(t *testing.T, cs *bstore.PostgresStore, pid string) [3]int {
	t.Helper()
	blocks, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: pid, Stream: "main"})
	require.NoError(t, err)
	decisions, err := cs.ListUnitDecisions(t.Context(), pid, "main")
	require.NoError(t, err)
	var changes int
	require.NoError(t, cs.SQLDB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM change_log WHERE project_id = $1`, pid).Scan(&changes))
	return [3]int{len(blocks), len(decisions), changes}
}
