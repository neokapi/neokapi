package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// blockQueryCounter is a SQLite content store that counts the queries it
// answers over blocks. It embeds the store itself, so every other interface
// the store serves (context objects, sessions) reaches the server too.
type blockQueryCounter struct {
	*sqlitestore.SQLiteStore
	n atomic.Int32
}

func (c *blockQueryCounter) GetBlocks(ctx context.Context, q platstore.BlockQuery) ([]*venue.StoredBlock, error) {
	c.n.Add(1)
	return c.SQLiteStore.GetBlocks(ctx, q)
}

func (c *blockQueryCounter) CountBlocks(ctx context.Context, q platstore.BlockQuery) (platstore.BlockCounts, error) {
	c.n.Add(1)
	return c.SQLiteStore.CountBlocks(ctx, q)
}

func (c *blockQueryCounter) CountBlocksEach(ctx context.Context, q platstore.BlockQuery, words [][]string) ([]int, error) {
	c.n.Add(1)
	return c.SQLiteStore.CountBlocksEach(ctx, q, words)
}

// A session start counts the reach of every card that carries none in one
// block query, however many such cards wait: five or forty.
func TestContextSessions_StartCountsMissingReachInOneQuery(t *testing.T) {
	for _, cards := range []int{5, 40} {
		t.Run(strconv.Itoa(cards), func(t *testing.T) {
			sessionClock(t, time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC))
			sq, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "content.db"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = sq.Close() })
			cs := &blockQueryCounter{SQLiteStore: sq}
			caller := &decideCaller{userID: "member-a", perms: decideAll}
			e, _, tb, _ := deckServerOn(t, caller, cs)
			pid := seedDecideParity(t, e, cs)
			for i := range cards {
				require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{
					ID: fmt.Sprintf("c-pushed-%02d", i), Definition: "a pushed term",
					Terms: []termtypes.Term{{Text: fmt.Sprintf("Pushed%02d", i), Locale: "en", Status: model.TermPreferred}},
				}))
			}

			cs.n.Store(0)
			sess := startSession(t, e, pid)
			require.NotEmpty(t, sess.Cards)
			assert.LessOrEqual(t, cs.n.Load(), int32(1), "a session start runs at most one block query")
			for _, c := range sess.Cards {
				assert.NotNil(t, c.Reach, "card %s carries a reach", c.Item)
			}
		})
	}
}

// CountBlocksEach answers, for each word list, the total CountBlocks answers
// with TextAny set to that list, and zero for an empty list, on SQLite and on
// PostgreSQL.
func TestCountBlocksEachMatchesCountBlocks(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	t.Run("sqlite", func(t *testing.T) {
		e, cs, _, _ := deckSQLiteServerWithTerms(t, caller)
		assertCountBlocksEach(t, cs, seedDecideParity(t, e, cs))
	})
	t.Run("postgres", func(t *testing.T) {
		e, cs, _, _ := deckPostgresServer(t, caller)
		assertCountBlocksEach(t, cs, seedDecideParity(t, e, cs))
	})
}

func assertCountBlocksEach(t *testing.T, cs platstore.ContentStore, pid string) {
	t.Helper()
	q := platstore.BlockQuery{ProjectID: pid, Stream: reviewInboxStream}
	lists := [][]string{{"the"}, {"kapi", "content"}, nil, {"no-such-word-anywhere"}, {"THE", "the"}}
	got, err := cs.CountBlocksEach(t.Context(), q, lists)
	require.NoError(t, err)
	require.Len(t, got, len(lists))
	for i, words := range lists {
		if len(words) == 0 {
			assert.Zero(t, got[i])
			continue
		}
		wq := q
		wq.TextAny = words
		want, err := cs.CountBlocks(t.Context(), wq)
		require.NoError(t, err)
		assert.Equal(t, want.Total, got[i], "words %v", words)
	}
	assert.Positive(t, got[0], "the fixture uses the word")
}

// reachProject is a project whose deck holds the given number of cards with
// no reach of their own, served over a store that counts its block queries.
func reachProject(t *testing.T, cards int) (*blockQueryCounter, *Server, string, func() contextSessionResponse, *testTermStore) {
	t.Helper()
	sessionClock(t, time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC))
	sq, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "content.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sq.Close() })
	cs := &blockQueryCounter{SQLiteStore: sq}
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, _, tb, srv := deckServerOn(t, caller, cs)
	pid := seedDecideParity(t, e, cs)
	for i := range cards {
		require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{
			ID: fmt.Sprintf("c-pushed-%02d", i), Definition: "a pushed term",
			Terms: []termtypes.Term{{Text: fmt.Sprintf("Pushed%02d", i), Locale: "en", Status: model.TermPreferred}},
		}))
	}
	start := func() contextSessionResponse {
		t.Helper()
		caller.userID = fmt.Sprintf("member-%d", cs.n.Load())
		return startSession(t, e, pid)
	}
	return cs, srv, pid, start, tb
}

// After a push is recounted, a session start reads every card's reach from
// the store and runs no block query.
func TestContextSessions_AStartAfterARecountRunsNoBlockQuery(t *testing.T) {
	cs, srv, pid, start, _ := reachProject(t, 40)
	require.NoError(t, srv.recountContextReach(t.Context(), pid, "", "ws"))

	cs.n.Store(0)
	sess := start()
	require.NotEmpty(t, sess.Cards)
	assert.Zero(t, cs.n.Load(), "every card's reach was recorded at the push")
	for _, c := range sess.Cards {
		assert.NotNil(t, c.Reach, "card %s carries a reach", c.Item)
	}
}

// What a session start counts it records, so the next start counts nothing.
func TestContextSessions_AStartRecordsTheReachItCounts(t *testing.T) {
	cs, _, _, start, _ := reachProject(t, 5)
	cs.n.Store(0)
	start()
	require.Equal(t, int32(1), cs.n.Load(), "the first start counts in one query")
	cs.n.Store(0)
	start()
	assert.Zero(t, cs.n.Load(), "the second start reads what the first counted")
}

// A card whose words changed since its reach was counted is counted again.
func TestContextSessions_ACardWhoseWordsChangedIsCountedAgain(t *testing.T) {
	cs, srv, pid, start, tb := reachProject(t, 3)
	require.NoError(t, srv.recountContextReach(t.Context(), pid, "", "ws"))
	cp, rev, found, err := tb.GetConceptAt(t.Context(), "c-pushed-01")
	require.NoError(t, err)
	require.True(t, found)
	cp.Terms[0].Text = "the"
	_, err = tb.UpdateConcept(t.Context(), cp, "", rev)
	require.NoError(t, err)

	cs.n.Store(0)
	sess := start()
	assert.Equal(t, int32(1), cs.n.Load(), "the changed card is counted, in one query")
	for _, c := range sess.Cards {
		if c.Item.ID == "c-pushed-01" {
			require.NotNil(t, c.Reach)
			assert.Positive(t, c.Reach.Blocks, "the fixture uses the word")
		}
	}
}

// A push's recount moves a card's reach when the content it counts changed.
func TestRecountContextReach_FollowsTheContent(t *testing.T) {
	cs, srv, pid, _, tb := reachProject(t, 0)
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{
		ID: "c-berth", Definition: "where a vessel lies",
		Terms: []termtypes.Term{{Text: "berthing", Locale: "en", Status: model.TermPreferred}},
	}))
	reachOf := func() int {
		t.Helper()
		rows, err := cs.ContextReach(t.Context(), pid, reviewInboxStream)
		require.NoError(t, err)
		for _, r := range rows {
			if r.Item.ID == "c-berth" {
				return r.Blocks
			}
		}
		t.Fatal("c-berth has no recorded reach")
		return 0
	}
	require.NoError(t, srv.recountContextReach(t.Context(), pid, "", "ws"))
	assert.Zero(t, reachOf())

	require.NoError(t, cs.StoreBlocksForItem(t.Context(), pid, "main", "berths.md", []*model.Block{
		model.NewBlock("berths.md#0", "Berthing starts at dawn."),
		model.NewBlock("berths.md#1", "No berthing after dusk."),
	}))
	require.NoError(t, srv.recountContextReach(t.Context(), pid, "", "ws"))
	assert.Equal(t, 2, reachOf())

	// A push to another stream leaves the recorded reach alone.
	require.NoError(t, srv.recountContextReach(t.Context(), pid, "feature", "ws"))
	assert.Equal(t, 2, reachOf())
}

// A completed push, a context write and a term scan each recount the
// project's reach.
func TestSubscribeReachOnPush_RecountsAfterAWrite(t *testing.T) {
	for _, typ := range []platev.EventType{platev.EventPushCompleted, platev.EventContextRecorded, platev.EventContextScanCompleted} {
		t.Run(string(typ), func(t *testing.T) {
			cs, srv, pid, _, _ := reachProject(t, 3)
			bus := event.NewChannelEventBus()
			t.Cleanup(bus.Close)
			srv.EventBus = bus
			srv.subscribeReachOnPush()
			bus.Publish(platev.Event{Type: typ, ProjectID: pid, Data: map[string]string{"workspace_slug": "ws"}})
			require.Eventually(t, func() bool {
				rows, err := cs.ContextReach(t.Context(), pid, reviewInboxStream)
				return err == nil && len(rows) >= 3
			}, 10*time.Second, 20*time.Millisecond, "the recount records the cards' reach")
		})
	}
}

// The reach store keeps one row per item, replaced on each count, on SQLite
// and on PostgreSQL.
func TestContextReachStore_RoundTrip(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	check := func(t *testing.T, cs platstore.ContentStore, pid string) {
		t.Helper()
		rs, ok := platstore.ContextReaches(cs)
		require.True(t, ok)
		at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
		item := contextop.ItemRef{Kind: contextop.ItemConcept, ID: "c-1"}
		require.NoError(t, rs.PutContextReach(t.Context(), pid, "main", []platstore.ContextReach{{Item: item, WordsDigest: "d1", Blocks: 3, CountedAt: at}}))
		require.NoError(t, rs.PutContextReach(t.Context(), pid, "main", []platstore.ContextReach{{Item: item, WordsDigest: "d2", Blocks: 7, CountedAt: at.Add(time.Hour)}}))
		rows, err := rs.ContextReach(t.Context(), pid, "main")
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, item, rows[0].Item)
		assert.Equal(t, "d2", rows[0].WordsDigest)
		assert.Equal(t, 7, rows[0].Blocks)
		assert.True(t, at.Add(time.Hour).Equal(rows[0].CountedAt))
		other, err := rs.ContextReach(t.Context(), pid, "feature")
		require.NoError(t, err)
		assert.Empty(t, other)
	}
	t.Run("sqlite", func(t *testing.T) {
		e, cs, _, _ := deckSQLiteServerWithTerms(t, caller)
		check(t, cs, seedDecideParity(t, e, cs))
	})
	t.Run("postgres", func(t *testing.T) {
		e, cs, _, _ := deckPostgresServer(t, caller)
		check(t, cs, seedDecideParity(t, e, cs))
	})
}

func TestReachWordsDigestIgnoresOrderAndCase(t *testing.T) {
	assert.Equal(t, platstore.ReachWordsDigest([]string{"Berth", "quay"}), platstore.ReachWordsDigest([]string{"quay", "berth "}))
	assert.NotEqual(t, platstore.ReachWordsDigest([]string{"berth"}), platstore.ReachWordsDigest([]string{"berth", "quay"}))
}

// A terms import to the workspace recounts the reach of its projects, though
// no project event announces it.
func TestImportConcepts_RecountsTheWorkspacesReach(t *testing.T) {
	cs, srv, pid, _, _ := reachProject(t, 0)
	e := echo.New()
	g := e.Group("/api/v1/:ws", func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set("user_id", "member-a")
			c.Set("workspace_id", "ws")
			setCallerPermissions(c, decideAll)
			return next(c)
		}
	})
	srv.registerConceptRoutes(g)
	doc := `{"schemaVersion":"1.0","kind":"kapi-terms","concepts":[{"id":"c-imported","terms":[{"text":"the","locale":"en","status":"preferred"}]}]}`
	body, err := json.Marshal(ImportJSONRequest{JSONContent: doc, Source: "terms.json"})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ws/concepts/import/json", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.Eventually(t, func() bool {
		rows, err := cs.ContextReach(t.Context(), pid, reviewInboxStream)
		if err != nil {
			return false
		}
		for _, r := range rows {
			if strings.HasSuffix(r.Item.ID, ":c-imported") {
				return r.Blocks > 0
			}
		}
		return false
	}, 10*time.Second, 20*time.Millisecond, "the import's recount records the imported concept's reach")
}
