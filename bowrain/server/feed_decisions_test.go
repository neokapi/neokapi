package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bevent "github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// feedDecisionsOf calls the roll-up's decisions route as user.
func feedDecisionsOf(t *testing.T, srv *Server, pid, entry, user string) (int, feedDecisionsResponse) {
	t.Helper()
	e := echo.New()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/acme/"+pid+"/feed/"+entry+"/decisions", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: pid}, {Name: "entry", Value: entry}})
	c.Set("project_permissions", fullCaller.perms)
	c.Set("user_id", user)
	require.NoError(t, srv.HandleFeedDecisions(c))
	var out feedDecisionsResponse
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	}
	return rec.Code, out
}

// hourBus is a channel bus that stamps every event it publishes inside one
// UTC hour. The feed rolls review decisions up by the hour of their event, so
// a test whose decisions straddle an hour on the wall clock would file them
// in two roll-ups.
type hourBus struct {
	*bevent.ChannelEventBus
	base time.Time
	n    atomic.Int64
}

func newHourBus() *hourBus {
	return &hourBus{ChannelEventBus: bevent.NewChannelEventBus(), base: time.Now().UTC().Truncate(time.Hour)}
}

func (b *hourBus) Publish(ev platev.Event) {
	ev.Timestamp = b.base.Add(time.Duration(b.n.Add(1)) * time.Millisecond)
	b.ChannelEventBus.Publish(ev)
}

// feedConsumers are the audit logger and the activity recorder the feed's
// decisions route reads from. drain returns once both have handled every
// event published so far: the channel bus returns from Unsubscribe only
// then. The test reads after drain instead of polling against a deadline,
// so it sees each event handled however slowly the handlers ran.
type feedConsumers struct {
	srv      *Server
	bus      *hourBus
	recorder *bevent.ActivityRecorder
}

func (f *feedConsumers) start() {
	db := f.srv.ContentStore.(*bstore.PostgresStore).SQLDB()
	f.srv.AuditLogger = bevent.NewAuditLogger(db, f.bus)
	f.recorder = bevent.NewActivityRecorder(f.srv.ActivityStore, f.bus)
}

func (f *feedConsumers) drain() {
	f.recorder.Close()
	f.srv.AuditLogger.Close()
}

// A reviewer approves one translation and rejects another. The feed files
// both in one roll-up, and its decisions route lists them with the
// translations as they stand, each undoable by the reviewer and by nobody
// else. Once the approval is withdrawn on the revision the route served, it
// no longer holds and offers no undo.
func TestFeedDecisions_ListsARollUpsDecisionsWithUndo(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	bus := newHourBus()
	t.Cleanup(func() { bus.Close() })
	srv.EventBus = bus
	srv.ActivityStore = bstore.NewActivityStore(cs.SQLDB())
	feed := &feedConsumers{srv: srv, bus: bus}
	feed.start()

	b1 := &model.Block{ID: "b1", Translatable: true}
	b1.SetSourceText("Hello")
	b1.SetTargetText("fr", "Bonjour")
	b2 := &model.Block{ID: "b2", Translatable: true}
	b2.SetSourceText("Goodbye")
	b2.SetTargetText("fr", "Salut")
	pid, ids := seedReviewProject(t, cs, []*model.Block{b1, b2})
	hello, bye := ids["Hello"], ids["Goodbye"]

	for _, d := range []struct {
		bid     string
		outcome change.Outcome
	}{{hello, change.OutcomeEstablish}, {bye, change.OutcomeReject}} {
		op := decide(at("greetings.txt", d.bid, "fr"), readTargetRevision(t, srv, pid, d.bid, "fr"), d.outcome)
		set := change.Set{Ops: []change.Op{op}}
		if d.outcome == change.OutcomeReject {
			op.Body.(*change.Decide).Reasons = []string{"tone", "meaning"}
			set.Note = "Too casual for a farewell."
		}
		rec, _ := sendChanges(t, srv, pid, fullCaller, set)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	feed.drain()

	res, err := srv.ActivityStore.List(t.Context(), bstore.ActivityQuery{ProjectID: pid, Kinds: []bstore.FeedKind{bstore.FeedKindReviewSummary}, Limit: 10})
	require.NoError(t, err)
	require.Len(t, res.Activities, 1, "the decisions are rolled up into one feed entry")
	entry := res.Activities[0].ID
	assert.Equal(t, 1, res.Activities[0].Counts["approved"])
	assert.Equal(t, 1, res.Activities[0].Counts["rejected"])

	_, out := feedDecisionsOf(t, srv, pid, entry, fullCaller.user)
	require.Len(t, out.Decisions, 2, "both decisions are listed")
	assert.Equal(t, "fr", out.Locale)
	byBlock := map[string]feedDecision{}
	for _, d := range out.Decisions {
		byBlock[d.Card.BlockID] = d
	}
	assert.Equal(t, "approved", byBlock[hello].Decision)
	assert.Equal(t, "rejected", byBlock[bye].Decision)
	assert.Equal(t, []string{"meaning", "tone"}, byBlock[bye].Reasons, "the rejection's reasons, as the audit event keeps them")
	assert.Equal(t, "Too casual for a farewell.", byBlock[bye].Note)
	assert.Empty(t, byBlock[hello].Reasons)
	assert.Equal(t, "Bonjour", byBlock[hello].Card.TargetText)
	for _, d := range out.Decisions {
		assert.True(t, d.Current, d.Card.BlockID)
		assert.True(t, d.CanUndo, d.Card.BlockID)
	}

	_, other := feedDecisionsOf(t, srv, pid, entry, translateCaller.user)
	for _, d := range other.Decisions {
		assert.False(t, d.CanUndo, "only the reviewer undoes their decision")
	}

	feed.start()
	rec, applied := sendChanges(t, srv, pid, fullCaller, change.Set{Ops: []change.Op{
		decide(at("greetings.txt", hello, "fr"), byBlock[hello].Card.TargetRevision, change.OutcomeWithdraw)}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, change.SetApplied, applied.Status)
	feed.drain()

	_, out = feedDecisionsOf(t, srv, pid, entry, fullCaller.user)
	var withdrawn *feedDecision
	for i, d := range out.Decisions {
		if d.Card.BlockID == hello {
			withdrawn = &out.Decisions[i]
		}
	}
	require.NotNil(t, withdrawn, "the withdrawn approval is still listed")
	assert.False(t, withdrawn.CanUndo, "a withdrawn approval offers no undo")

	code, _ := feedDecisionsOf(t, srv, pid, "rvw_missing", fullCaller.user)
	assert.Equal(t, http.StatusNotFound, code)
}
