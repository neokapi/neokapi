package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/neokapi/neokapi/host/screens/screentypes"
	"github.com/neokapi/neokapi/terms"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
)

// decideParityDir is the fixture host's TestDecideParity holds the desktop's
// Decide to: one project, one ledger state, and the view they give.
var decideParityDir = filepath.Join("..", "..", "host", "screens", "testdata", "decide-parity")

// decideCaller is who the Decide routes are signed in as; a test changes it
// between requests.
type decideCaller struct {
	userID string
	perms  platauth.Permission
	reach  platauth.CoordinateReach
	// languages are the languages the caller may review; nil is all.
	languages []string
}

// decideSQLiteServer serves the Decide and context object routes over a
// SQLite content store, signed in as whoever caller names.
func decideSQLiteServer(t *testing.T, caller *decideCaller) (*echo.Echo, *sqlitestore.SQLiteStore) {
	t.Helper()
	cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "content.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	e, _ := decideServer(caller, cs)
	return e, cs
}

// decideServer serves the Decide and context object routes over cs.
func decideServer(caller *decideCaller, cs platstore.ContentStore) (*echo.Echo, *Server) {
	srv := &Server{ContentStore: cs, wsStores: newWorkspaceStores()}
	srv.wsStores.termsFactory = func() terms.Store { return &testTermStore{terms.NewInMemoryStore()} }
	e := echo.New()
	g := e.Group("/api/v1/:ws", func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set("user_id", caller.userID)
			c.Set("workspace_id", "ws")
			setCallerPermissions(c, caller.perms)
			setCallerReach(c, caller.reach)
			return next(c)
		}
	})
	srv.registerContextObjectRoutes(g)
	srv.registerRulesDecideRoutes(g)
	return e, srv
}

// decideParityPushed is pushed.json: what a push of the parity project
// carries.
type decideParityPushed struct {
	Collections []struct {
		Name        string            `json:"name"`
		Coordinates map[string]string `json:"coordinates"`
	} `json:"collections"`
	Items []struct {
		Name       string   `json:"name"`
		Collection string   `json:"collection"`
		Blocks     []string `json:"blocks"`
		Names      []string `json:"names"`
	} `json:"items"`
}

// seedDecideParity stores the parity project as a push leaves it: its
// collections at their points, each file's blocks, and its ledger.
func seedDecideParity(t *testing.T, e *echo.Echo, cs platstore.ContentStore) string {
	t.Helper()
	return seedDecideParityIn(t, cs, "ws", func(pid string) workspace.Remote {
		return &routeRemote{h: e, base: "/api/v1/ws/" + pid + "/context/objects"}
	})
}

// seedDecideParityIn is seedDecideParity for a project in workspace wsID,
// whose ledger is pushed through the remote remoteOf returns.
func seedDecideParityIn(t *testing.T, cs platstore.ContentStore, wsID string, remoteOf func(pid string) workspace.Remote) string {
	t.Helper()
	ctx := t.Context()
	p := &platstore.Project{
		Name: "decide-parity", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
		WorkspaceID: wsID, Properties: map[string]string{},
	}
	require.NoError(t, cs.CreateProject(ctx, p))

	data, err := os.ReadFile(filepath.Join(decideParityDir, "pushed.json"))
	require.NoError(t, err)
	var pushed decideParityPushed
	require.NoError(t, json.Unmarshal(data, &pushed))
	collectionIDs := map[string]string{}
	for _, c := range pushed.Collections {
		col := &platstore.Collection{
			ProjectID: p.ID, Name: c.Name, Kind: platstore.CollectionUploaded, ItemLabel: "file",
			Stream: "main", Context: c.Coordinates, Owner: "recipe",
		}
		require.NoError(t, cs.CreateCollection(ctx, col))
		collectionIDs[c.Name] = col.ID
	}
	for _, it := range pushed.Items {
		require.NoError(t, cs.StoreItem(ctx, p.ID, "main", &platstore.Item{
			Name: it.Name, Format: "markdown", ItemType: "file", CollectionID: collectionIDs[it.Collection],
		}))
		var blocks []*model.Block
		for i, text := range it.Blocks {
			b := model.NewBlock(fmt.Sprintf("%s#%d", it.Name, i), text)
			b.Name = it.Names[i]
			blocks = append(blocks, b)
		}
		require.NoError(t, cs.StoreBlocksForItem(ctx, p.ID, "main", it.Name, blocks))
		// A push records the order the document is read in.
		require.NoError(t, cs.SetBlockOrder(ctx, p.ID, "main", it.Name, platstore.DocumentOrderKeys(blocks)))
	}

	segment, err := os.ReadFile(filepath.Join(decideParityDir, "log.jsonl"))
	require.NoError(t, err)
	ops, err := workspace.DecodeSegment(segment, "prj_decideparityaaaaaaaa")
	require.NoError(t, err)
	require.NoError(t, remoteOf(p.ID).Put(ctx, workspace.Object{Name: workspace.SegmentName("desktop", ops[0].ID), Data: segment}))
	// The checkout's rules are in force: a second member approved them.
	approveWaiting(t, &Server{ContentStore: cs}, p.ID)
	return p.ID
}

// A person is named after the segment's pusher, whatever name the client
// recorded, and keeps the rest of its actor. An actor with no kind but a
// name counts as a person. An assistant, a tool, a payload with no actor, a
// null actor and an actor with neither kind nor name are read as they were
// pushed.
func TestPersonAsPusher(t *testing.T) {
	name := func() string { return "member-a" }
	for _, tc := range []struct {
		name, payload, want string
	}{
		{"person with no name", `{"actor":{"kind":"person"},"target":"x"}`, `{"actor":{"kind":"person","name":"member-a"},"target":"x"}`},
		{"named person", `{"actor":{"kind":"person","name":"ada"}}`, `{"actor":{"kind":"person","name":"member-a"}}`},
		{"person in an agent's shell", `{"actor":{"kind":"person","name":"ada","agent_host":"claude-code"}}`, `{"actor":{"kind":"person","name":"member-a","agent_host":"claude-code"}}`},
		{"name with no kind", `{"actor":{"name":"ada"}}`, `{"actor":{"kind":"person","name":"member-a"}}`},
		{"assistant", `{"actor":{"kind":"agent","name":"claude"}}`, `{"actor":{"kind":"agent","name":"claude"}}`},
		{"tool", `{"actor":{"kind":"tool"}}`, `{"actor":{"kind":"tool"}}`},
		{"no actor", `{"target":"x"}`, `{"target":"x"}`},
		{"null actor", `{"actor":null}`, `{"actor":null}`},
		{"actor with neither kind nor name", `{"actor":{}}`, `{"actor":{}}`},
		{"not an object", `[1]`, `[1]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.JSONEq(t, tc.want, string(personAsPusher([]byte(tc.payload), name)))
		})
	}
}

// One question holds one assignment: with each side of a disagreement
// assigned to someone else, the view and the queue read the same one.
func TestRulesDecide_ADisagreementHoldsOneAssignment_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs := decideSQLiteServer(t, caller)
	pid := seedDecideParity(t, e, cs)
	side := decisionOf(t, readDecideView(t, e, pid), "disagreement")
	require.Len(t, side.Options, 2)

	as, ok := platstore.ContextAssignments(cs)
	require.True(t, ok)
	at := time.Now().UTC()
	require.NoError(t, as.AssignContextSuggestion(t.Context(), platstore.ContextAssignment{
		ProjectID: pid, SuggestionID: side.Options[0].ID, Assignee: "member-b", AssignedBy: "member-b", AssignedAt: at,
	}))
	require.NoError(t, as.AssignContextSuggestion(t.Context(), platstore.ContextAssignment{
		ProjectID: pid, SuggestionID: side.Options[1].ID, Assignee: "member-a", AssignedBy: "member-a", AssignedAt: at,
	}))

	mine := decisionOf(t, readDecideView(t, e, pid), "disagreement").AssigneeID == "member-a"
	var queue contextQueue
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, "", "context/queue", nil, &queue))
	assert.Equal(t, mine, queue.Projects[0].Assigned == 1, "the queue counts the question as the view reads it")

	// An assignment through either side lands on the one the view reads.
	var assigned ruleAssignment
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/assign",
		ruleAssignRequest{ID: side.Options[1].ID, UserID: new("member-b")}, &assigned))
	assert.Equal(t, "member-b", decisionOf(t, readDecideView(t, e, pid), "disagreement").AssigneeID)
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, "", "context/queue", nil, &queue))
	assert.Equal(t, 0, queue.Projects[0].Assigned)
}

// An assignment held under a side other than the question's key, as one made
// before the question gained an older side is, is shown and counted, and the
// next assignment moves it to the key.
func TestRulesDecide_AnAssignmentUnderAnotherSideIsRead_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs := decideSQLiteServer(t, caller)
	pid := seedDecideParity(t, e, cs)
	side := decisionOf(t, readDecideView(t, e, pid), "disagreement")
	require.Len(t, side.Options, 2)
	key := min(side.Options[0].ID, side.Options[1].ID)
	other := max(side.Options[0].ID, side.Options[1].ID)

	as, ok := platstore.ContextAssignments(cs)
	require.True(t, ok)
	require.NoError(t, as.AssignContextSuggestion(t.Context(), platstore.ContextAssignment{
		ProjectID: pid, SuggestionID: other, Assignee: "member-a", AssignedBy: "member-a", AssignedAt: time.Now().UTC(),
	}))

	assert.Equal(t, "member-a", decisionOf(t, readDecideView(t, e, pid), "disagreement").AssigneeID)
	var queue contextQueue
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, "", "context/queue", nil, &queue))
	assert.Equal(t, 1, queue.Projects[0].Assigned)

	var assigned ruleAssignment
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/assign",
		ruleAssignRequest{ID: other, UserID: new("member-b")}, &assigned))
	rows, err := as.ListContextAssignments(t.Context(), pid)
	require.NoError(t, err)
	require.Len(t, rows, 1, "one question holds one assignment")
	assert.Equal(t, key, rows[0].SuggestionID)
	assert.Equal(t, "member-b", rows[0].Assignee)
}

// The members who decide are read only by a member who decides.
func TestRulesDecide_AssigneesNeedAGoverningPermission_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs := decideSQLiteServer(t, caller)
	pid := seedDecideParity(t, e, cs)
	var members []ruleAssignee
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, pid, "/rules/main/assignees", nil, &members))

	caller.perms = platauth.PermViewContent
	var refusal ErrorResponse
	require.Equal(t, http.StatusForbidden, decideRoute(t, e, http.MethodGet, pid, "/rules/main/assignees", nil, &refusal))
	assert.NotEmpty(t, refusal.Error)
}

// pushUnnamedKeep pushes, as the caller, a segment holding a keep of target
// by a person with no name: what `kapi context sync` pushes for a keep the
// command line recorded.
func pushUnnamedKeep(t *testing.T, e *echo.Echo, pid, target string) workspace.Object {
	t.Helper()
	at := time.Date(2026, 10, 31, 21, 0, 0, 0, time.UTC)
	op := workspace.Op{
		ID:      workspace.NewOpID(at, ""),
		Project: "prj_decideparityaaaaaaaa",
		Kind:    "context.keep",
		At:      at,
		Payload: json.RawMessage(`{"actor":{"kind":"person"},"scope":{"level":"project","coordinates":{"brand":"acme","surface":"help"}},"target":"` + target + `"}`),
	}
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	obj := workspace.Object{Name: workspace.SegmentName("laptop", op.ID), Data: data}
	r := &routeRemote{h: e, base: "/api/v1/ws/" + pid + "/context/objects"}
	require.NoError(t, r.Put(t.Context(), obj))
	return obj
}

// A keep the command line recorded with no name and a sync pushed reads as
// the pushing member's, to every member who reads it, and the log still
// holds it as it was pushed.
func TestRulesDecide_ASyncedKeepIsThePushersKeep_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs := decideSQLiteServer(t, caller)
	pid := seedDecideParity(t, e, cs)
	const note = "0recs8gy9ymvarh1x960prt8"
	obj := pushUnnamedKeep(t, e, pid, note)

	caller.userID = "member-b"
	var kept []screentypes.KeptRuleDTO
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, pid, "/rules/main/kept", nil, &kept))
	var found *screentypes.KeptRuleDTO
	for i := range kept {
		if kept[i].Rule == "Help pages address a reader who is stuck." {
			found = &kept[i]
		}
	}
	require.NotNil(t, found, "the synced keep puts the note in force")
	assert.Equal(t, screentypes.ContextActorDTO{Kind: "person", Name: "member-a"}, found.KeptBy)
	for _, d := range readDecideView(t, e, pid).Decisions {
		assert.NotEqual(t, note, d.ID, "a kept note waits for no decision")
	}

	// The same segment pushed again matches what the log holds.
	caller.userID = "member-a"
	r := &routeRemote{h: e, base: "/api/v1/ws/" + pid + "/context/objects"}
	require.NoError(t, r.Put(t.Context(), obj))
}

// decideRoute requests one Decide route of the project and decodes the JSON
// it answers with into out, returning the status.
func decideRoute(t *testing.T, e *echo.Echo, method, pid, route string, body, out any) int {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		require.NoError(t, err)
	}
	r := &routeRemote{h: e}
	rec := r.do(t.Context(), method, "/api/v1/ws/"+pid+route, raw)
	if out != nil && rec.Code < 300 {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), out), rec.Body.String())
	}
	if out != nil && rec.Code >= 300 {
		_ = json.Unmarshal(rec.Body.Bytes(), out)
	}
	return rec.Code
}

// readDecideView reads the project's Decide view.
func readDecideView(t *testing.T, e *echo.Echo, pid string) screentypes.RulesDecideViewDTO {
	t.Helper()
	var view screentypes.RulesDecideViewDTO
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, pid, "/rules/main/decide", nil, &view))
	return view
}

// decisionOf returns the question of the kind given.
func decisionOf(t *testing.T, view screentypes.RulesDecideViewDTO, kind string) screentypes.RuleDecisionDTO {
	t.Helper()
	for _, d := range view.Decisions {
		if d.Kind == kind {
			return d
		}
	}
	require.Failf(t, "no question", "the view asks no %s question", kind)
	return screentypes.RuleDecisionDTO{}
}

const decideAll = platauth.PermViewContent | platauth.PermManageTerms | platauth.PermManageVoice | platauth.PermManageMemory

// The server's Decide view of the parity ledger is the JSON the desktop's
// Decide reads for it (host TestDecideParity), apart from the assignee, which
// only the server holds, and the key of a block, which the server assigns.
// Each address is read in the store and compared by the name of its block.
func TestRulesDecide_TheDesktopsViewOfOneLedger_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs := decideSQLiteServer(t, caller)
	pid := seedDecideParity(t, e, cs)

	view := readDecideView(t, e, pid)
	for i := range view.Decisions {
		view.Decisions[i].Assignee = nil
		view.Decisions[i].AssigneeID = ""
	}
	nameBlocks(t, cs, pid, view)
	got, err := json.MarshalIndent(view, "", "  ")
	require.NoError(t, err)
	want, err := os.ReadFile(filepath.Join(decideParityDir, "decide-view.json"))
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got)+"\n")
}

// sourceTextStore records each read of the stream's texts, and holds it back
// while hold is open.
type sourceTextStore struct {
	*sqlitestore.SQLiteStore
	mu    sync.Mutex
	reads []platstore.SourceTextQuery
	hold  chan struct{}
}

func (s *sourceTextStore) EachSourceText(ctx context.Context, q platstore.SourceTextQuery, fn func(platstore.SourceText) error) (platstore.SourceMark, error) {
	s.mu.Lock()
	s.reads = append(s.reads, q)
	s.mu.Unlock()
	if s.hold != nil {
		select {
		case <-s.hold:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return s.SQLiteStore.EachSourceText(ctx, q, fn)
}

// A page can ask for the questions without the counts, which read every text of
// the stream: each question is there with the place it was seen in, for which
// only the files they were seen in are read, and is marked where a count is to
// come.
func TestRulesDecide_TheQuestionsBeforeTheirCounts_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	_, inner := decideSQLiteServer(t, caller)
	cs := &sourceTextStore{SQLiteStore: inner}
	e, _ := decideServer(caller, cs)
	pid := seedDecideParity(t, e, cs)

	counted := readDecideView(t, e, pid)
	require.Len(t, cs.reads, 1)
	assert.Nil(t, cs.reads[0].Items, "a count reads every item")
	var view screentypes.RulesDecideViewDTO
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, pid, "/rules/main/decide?counts=false", nil, &view))
	require.Len(t, cs.reads, 2)
	items, err := inner.ListItems(t.Context(), pid, "main")
	require.NoError(t, err)
	assert.NotEmpty(t, cs.reads[1].Items)
	assert.Less(t, len(cs.reads[1].Items), len(items))

	require.Len(t, view.Decisions, len(counted.Decisions))
	waiting := 0
	for i, d := range view.Decisions {
		whole := counted.Decisions[i]
		assert.False(t, whole.Uncounted)
		if !d.Uncounted {
			assert.Equal(t, whole, d, "a question with nothing to count is whole")
			continue
		}
		waiting++
		assert.Equal(t, whole.SeenAt, d.SeenAt)
		assert.Equal(t, whole.SeenLost, d.SeenLost)
		assert.Equal(t, whole.Applies, d.Applies)
		assert.Empty(t, d.Consequence)
		assert.Zero(t, d.Reported.Blocks)
		require.Len(t, d.Options, len(whole.Options))
		for j, o := range d.Options {
			assert.Zero(t, o.Blocks)
			assert.Empty(t, o.Consequence)
			assert.Equal(t, whole.Options[j].ID, o.ID, "a page finds an option's count by its position")
			assert.Equal(t, whole.Options[j].Form, o.Form, "a page finds an option's count by its position")
		}
	}
	assert.Positive(t, waiting)
	assert.Less(t, waiting, len(view.Decisions))
}

// Before the counts are there, the files of the first questions are read, and
// no more: a question seen in another says nothing about its place yet.
func TestRulesDecide_PlacesOfTheFirstFiles_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	_, inner := decideSQLiteServer(t, caller)
	cs := &sourceTextStore{SQLiteStore: inner}
	e, _ := decideServer(caller, cs)
	pid := seedDecideParity(t, e, cs)
	var log strings.Builder
	for i := range maxSeenFiles + 10 {
		fmt.Fprintf(&log, `{"id":"0recs8gz%016d","project":"prj_decideparityaaaaaaaa","kind":"context.observe","at":"2026-11-01T20:%02d:%02d.666415Z","payload":{"actor":{"kind":"agent","name":"codex@build-01","session":"s-many"},"subject":{"kind":"term","term":{"term":"seat %d","replacement":"place %d"}},"evidence":[{"path":"gone/%03d.md","quote":"A seat."}],"scope":{"level":"project"}}}`+"\n",
			i, i/60, i%60, i, i, i)
	}
	remote := &routeRemote{h: e, base: "/api/v1/ws/" + pid + "/context/objects"}
	require.NoError(t, remote.Put(t.Context(), workspace.Object{Name: workspace.SegmentName("desktop", "0recs8gz0000000000000000"), Data: []byte(log.String())}))

	lost := func(path string) (read, unread int) {
		var view screentypes.RulesDecideViewDTO
		require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, pid, path, nil, &view))
		for _, d := range view.Decisions {
			if d.Seen == nil {
				continue
			}
			if d.SeenLost != "" || d.SeenAt != nil {
				read++
			} else {
				unread++
			}
		}
		return read, unread
	}
	all, never := lost("/rules/main/decide")
	read, unread := lost("/rules/main/decide?counts=false")
	assert.GreaterOrEqual(t, read, maxSeenFiles)
	assert.GreaterOrEqual(t, unread, never+10)
	assert.Equal(t, all+never, read+unread)
}

// Members who ask for the counts at the same moment share one read, and somebody
// who may not see the project gets nothing from it.
func TestRulesDecide_OneReadForThoseWhoAskTogether_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	another, inner := decideSQLiteServer(t, caller)
	cs := &sourceTextStore{SQLiteStore: inner}
	e, srv := decideServer(caller, cs)
	pid := seedDecideParity(t, e, cs)
	want := readDecideView(t, another, pid)

	cs.reads, cs.hold = nil, make(chan struct{})
	views := make([]screentypes.RulesDecideViewDTO, 2)
	var all sync.WaitGroup
	// ask is a request of whoever caller names, which is read before it waits.
	ask := func(i int) {
		all.Go(func() {
			assert.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, pid, "/rules/main/decide", nil, &views[i]))
		})
		require.Eventually(t, func() bool {
			srv.sourceReads.mu.Lock()
			defer srv.sourceReads.mu.Unlock()
			for _, one := range srv.sourceReads.open {
				return one.waiting == i+1
			}
			return false
		}, 10*time.Second, time.Millisecond)
	}
	ask(0)
	*caller = decideCaller{userID: "stranger"}
	assert.Equal(t, http.StatusForbidden, decideRoute(t, e, http.MethodGet, pid, "/rules/main/decide", nil, nil))
	*caller = decideCaller{userID: "member-b", perms: platauth.PermViewContent}
	ask(1)
	close(cs.hold)
	all.Wait()
	assert.Len(t, cs.reads, 1)
	assert.Equal(t, want, views[0])
	require.Len(t, views[1].Decisions, len(want.Decisions))
	assert.Equal(t, want.Decisions[0].Consequence, views[1].Decisions[0].Consequence)
}

// A reader who goes on before the count is there ends it, and the server reports
// no failure.
func TestRulesDecide_AReaderWhoLeavesEndsTheCount_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	_, inner := decideSQLiteServer(t, caller)
	cs := &sourceTextStore{SQLiteStore: inner}
	e, srv := decideServer(caller, cs)
	pid := seedDecideParity(t, e, cs)
	cs.hold = make(chan struct{})
	open := func() int {
		srv.sourceReads.mu.Lock()
		defer srv.sourceReads.mu.Unlock()
		return len(srv.sourceReads.open)
	}

	ctx, leave := context.WithCancel(t.Context())
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/ws/"+pid+"/rules/main/decide", nil)
	rec := httptest.NewRecorder()
	var all sync.WaitGroup
	all.Go(func() { e.ServeHTTP(rec, req) })
	require.Eventually(t, func() bool { return open() == 1 }, 10*time.Second, time.Millisecond)
	leave()
	all.Wait()
	assert.Equal(t, statusClientClosed, rec.Code)
	assert.Zero(t, open())
}

// nameBlocks replaces the block of each place in view by the name its format
// gives it, read from the store by the address.
func nameBlocks(t *testing.T, cs platstore.ContentStore, pid string, view screentypes.RulesDecideViewDTO) {
	t.Helper()
	named := 0
	name := func(at *screentypes.PlaceDTO) {
		rows, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: pid, Stream: "main", ItemName: at.Doc})
		require.NoError(t, err)
		rows = slices.DeleteFunc(rows, func(b *venue.StoredBlock) bool { return b.SourceID != at.Block && b.Block.ID != at.Block })
		require.Len(t, rows, 1, "%s holds one block %s", at.Doc, at.Block)
		at.Block = rows[0].Block.Name
		named++
	}
	for i := range view.Decisions {
		d := &view.Decisions[i]
		if d.SeenAt != nil {
			name(d.SeenAt)
		}
		for j := range d.Reported.Places {
			name(&d.Reported.Places[j])
		}
		for _, o := range d.Options {
			for j := range o.Reported.Places {
				name(&o.Reported.Places[j])
			}
		}
	}
	require.Positive(t, named)
}

// One answer at a time: later records nothing, a keep of a name writes the
// form picked, a keep of one side drops the other, and a drop sets a
// suggestion aside. Who kept what is the member.
func TestRulesDecide_RecordsOneAnswerAtATime_SQLite(t *testing.T) {
	// asgeir pushes the ledger the fixture records as his, and member-a
	// decides what it suggests.
	caller := &decideCaller{userID: "asgeir", perms: decideAll}
	e, cs := decideSQLiteServer(t, caller)
	pid := seedDecideParity(t, e, cs)
	caller.userID = "member-a"
	view := readDecideView(t, e, pid)
	name := decisionOf(t, view, "name")
	note := decisionOf(t, view, "note")
	side := decisionOf(t, view, "disagreement")

	var res screentypes.RuleDecideResultDTO
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide",
		ruleDecideRequest{ID: note.ID, Answer: "later"}, &res))
	assert.Equal(t, screentypes.RuleDecideResultDTO{Answer: "later", Later: 1}, res)
	assert.Len(t, readDecideView(t, e, pid).Decisions, len(view.Decisions), "later records nothing")

	var consequence screentypes.RuleConsequenceDTO
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide/consequence",
		ruleConsequenceRequest{ID: name.ID, Form: "Sign-in"}, &consequence))
	for _, o := range name.Options {
		if o.Form == "Sign-in" {
			assert.Equal(t, o.Consequence, consequence.Consequence, "the consequence of a form is the one its option states")
			assert.Equal(t, o.Reported, consequence.Reported)
		}
	}

	res = screentypes.RuleDecideResultDTO{}
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide",
		ruleDecideRequest{ID: name.ID, Answer: "keep", Form: "Sign In"}, &res))
	assert.Equal(t, screentypes.RuleDecideResultDTO{Answer: "keep", Kept: 1}, res)

	employ := side.Options[len(side.Options)-1]
	res = screentypes.RuleDecideResultDTO{}
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide",
		ruleDecideRequest{ID: employ.ID, Answer: "keep"}, &res))
	assert.Equal(t, screentypes.RuleDecideResultDTO{Answer: "keep", Kept: 1, Dropped: 1}, res, "choosing a side drops the other")

	res = screentypes.RuleDecideResultDTO{}
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide",
		ruleDecideRequest{ID: note.ID, Answer: "drop"}, &res))
	assert.Equal(t, screentypes.RuleDecideResultDTO{Answer: "drop", Dropped: 1}, res)

	after := readDecideView(t, e, pid)
	assert.Empty(t, after.Decisions, "every question is answered")
	assert.Equal(t, 3, after.Rules)

	var refusal ErrorResponse
	assert.Equal(t, http.StatusNotFound, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide",
		ruleDecideRequest{ID: name.ID, Answer: "keep"}, &refusal), "a decided suggestion is not answered twice")

	var kept []screentypes.KeptRuleDTO
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, pid, "/rules/main/kept", nil, &kept))
	require.Len(t, kept, 3)
	byRule := map[string]screentypes.KeptRuleDTO{}
	for _, k := range kept {
		byRule[k.Rule] = k
	}
	signIn, ok := byRule["Write Sign In, not Sign in, Sign-in, Signin or SignIn."]
	require.True(t, ok, "the form picked is the one the rule writes: %v", kept)
	assert.Equal(t, "name", signIn.Kind)
	assert.Empty(t, signIn.From, "the server holds the rule in the ledger alone")
	assert.Equal(t, "docs", signIn.Applies)
	assert.Equal(t, screentypes.ContextActorDTO{Kind: "person"}, signIn.KeptBy, "what the reader kept reads as theirs")
	widget, ok := byRule["Write widget, not gadget."]
	require.True(t, ok)
	assert.Equal(t, screentypes.ContextActorDTO{Kind: "person", Name: "asgeir"}, widget.KeptBy, "another person's keep carries their name")
	assert.Equal(t, "word", widget.Kind)
	chosen, ok := byRule[employ.Sentence]
	require.True(t, ok, "%v", kept)
	assert.Equal(t, "docs", chosen.Applies, "the side chosen keeps the point it was suggested at")
}

// A decision needs the permission its subject takes over the point the
// suggestion holds at: a note needs PermManageVoice, a word rule
// PermManageTerms, and a member bounded to help decides nothing in docs. An
// answer its member may not give stands as a suggestion.
func TestRulesDecide_PermissionAndReach_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs := decideSQLiteServer(t, caller)
	pid := seedDecideParity(t, e, cs)
	view := readDecideView(t, e, pid)
	note := decisionOf(t, view, "note")
	name := decisionOf(t, view, "name")

	suggestions := func() int { return len(suggestedOps(t, cs, pid)) }
	caller.perms = platauth.PermViewContent | platauth.PermManageTerms
	var refusal ErrorResponse
	var answered screentypes.RuleDecideResultDTO
	before := suggestions()
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide",
		ruleDecideRequest{ID: note.ID, Answer: "keep"}, &answered))
	assert.Equal(t, before+1, suggestions(), "keeping a note needs the manage_voice permission")

	caller.perms = platauth.PermViewContent | platauth.PermManageVoice
	before = suggestions()
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide",
		ruleDecideRequest{ID: name.ID, Answer: "drop"}, &answered))
	assert.Equal(t, before+1, suggestions(), "a name rule needs PermManageTerms")
	var res screentypes.RuleDecideResultDTO
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide",
		ruleDecideRequest{ID: note.ID, Answer: "keep"}, &res), "a note needs PermManageVoice alone")
	assert.Equal(t, 1, res.Kept)

	caller.perms = decideAll
	caller.reach = platauth.CoordinateReach{}.Add(platauth.CoordinateFilter{"surface": "help"})
	refusal = ErrorResponse{}
	before = suggestions()
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide",
		ruleDecideRequest{ID: name.ID, Answer: "keep"}, &answered))
	assert.Equal(t, before+1, suggestions(), "a keep outside the coordinates held is a suggestion")
	require.Equal(t, http.StatusForbidden, decideRoute(t, e, http.MethodPost, pid, "/rules/main/assign",
		ruleAssignRequest{ID: name.ID, UserID: new("member-b")}, &refusal), "assigning needs what deciding needs")
	assert.Len(t, readDecideView(t, e, pid).Decisions, len(view.Decisions)-1, "an answer that stands as a suggestion decides nothing")
}

// An assignment shows on the question it names and in the assignee's queue,
// and assigning to no one removes it.
func TestRulesDecide_AssignAndQueue_SQLite(t *testing.T) {
	// asgeir pushes the ledger the fixture records as his, and member-a
	// decides what it suggests.
	caller := &decideCaller{userID: "asgeir", perms: decideAll}
	e, cs := decideSQLiteServer(t, caller)
	pid := seedDecideParity(t, e, cs)
	caller.userID = "member-a"
	view := readDecideView(t, e, pid)
	name := decisionOf(t, view, "name")
	side := decisionOf(t, view, "disagreement")

	var assigned ruleAssignment
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/assign",
		ruleAssignRequest{ID: name.ID, UserID: new("member-b")}, &assigned))
	assert.Equal(t, ruleAssignment{ID: name.ID, Assignee: &screentypes.ContextActorDTO{Kind: "person"}, AssigneeID: "member-b"}, assigned)
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/assign",
		ruleAssignRequest{ID: side.Options[0].ID, UserID: new("member-a")}, &assigned))

	view = readDecideView(t, e, pid)
	assert.Equal(t, &screentypes.ContextActorDTO{Kind: "person"}, decisionOf(t, view, "name").Assignee,
		"no account is known here, and the id is not a name")
	assert.Equal(t, &screentypes.ContextActorDTO{Kind: "person"}, decisionOf(t, view, "disagreement").Assignee)
	assert.Nil(t, decisionOf(t, view, "note").Assignee)
	// The member's id comes with the name, for a picker that shows who holds
	// the question; the reader's own is among them.
	assert.Equal(t, "member-b", decisionOf(t, view, "name").AssigneeID)
	assert.Equal(t, "member-a", decisionOf(t, view, "disagreement").AssigneeID)
	assert.Empty(t, decisionOf(t, view, "note").AssigneeID)

	var queue contextQueue
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, "", "context/queue", nil, &queue))
	assert.Equal(t, contextQueue{Projects: []contextQueueProject{
		{ProjectID: pid, ProjectName: "decide-parity", Waiting: 3, Assigned: 1},
	}}, queue)

	caller.userID = "member-b"
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, "", "context/queue", nil, &queue))
	assert.Equal(t, 1, queue.Projects[0].Assigned)

	caller.userID = "member-a"
	assigned = ruleAssignment{}
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/assign",
		ruleAssignRequest{ID: name.ID}, &assigned))
	assert.Nil(t, assigned.Assignee)
	assert.Empty(t, assigned.AssigneeID)
	assert.Nil(t, decisionOf(t, readDecideView(t, e, pid), "name").Assignee, "assigning to no one removes it")

	caller.perms = 0
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, "", "context/queue", nil, &queue))
	assert.Empty(t, queue.Projects, "a project the caller cannot view is left out")
}

// A project whose context no push has bound asks nothing, an answer to it is
// refused, and a project the store does not hold is not found.
func TestRulesDecide_NoContextKey_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs := decideSQLiteServer(t, caller)
	pid := seedContextObjectProject(t, cs)
	view := readDecideView(t, e, pid)
	assert.Empty(t, view.Decisions)
	assert.Empty(t, view.Project)
	var refusal ErrorResponse
	assert.Equal(t, http.StatusConflict, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide",
		ruleDecideRequest{ID: "x", Answer: "keep"}, &refusal))
	assert.Equal(t, ErrNoContextKey.Error(), refusal.Error)
	assert.Equal(t, http.StatusNotFound, decideRoute(t, e, http.MethodGet, "nope", "/rules/main/decide", nil, &refusal))
	assert.True(t, strings.Contains(refusal.Error, "not found"))
}

// pushSuggestions records, on a desktop sharing the parity project, two
// rules about one word that disagree: one across the brand, one in docs.
func pushSuggestions(t *testing.T, e *echo.Echo, pid string) {
	t.Helper()
	d := newDesktop(t, "prj_decideparityaaaaaaaa")
	d.observeAt(t, "use", "leverage", map[string]string{"brand": "acme"})
	d.observeAt(t, "apply", "leverage", map[string]string{"brand": "acme", "surface": "docs"})
	r := &routeRemote{h: e, base: "/api/v1/ws/" + pid + "/context/objects"}
	require.NoError(t, r.Put(t.Context(), d.push(t)...))
}

// sideOf returns the option of a disagreement whose sentence is sentence.
func sideOf(t *testing.T, d screentypes.RuleDecisionDTO, sentence string) screentypes.RuleOptionDTO {
	t.Helper()
	for _, o := range d.Options {
		if o.Sentence == sentence {
			return o
		}
	}
	require.Failf(t, "no side", "the disagreement has no side %q", sentence)
	return screentypes.RuleOptionDTO{}
}

// leverageQuestion is the disagreement pushSuggestions records.
func leverageQuestion(t *testing.T, view screentypes.RulesDecideViewDTO) screentypes.RuleDecisionDTO {
	t.Helper()
	for _, d := range view.Decisions {
		if d.Kind == "disagreement" && d.Label == "leverage" {
			return d
		}
	}
	require.Fail(t, "the view asks nothing about leverage")
	return screentypes.RuleDecisionDTO{}
}

// A collection the workspace owns declares no point: it does not stop a rule
// across the brand from applying to the whole project.
func TestRulesDecide_WorkspaceCollectionsAreNoPlace_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs := decideSQLiteServer(t, caller)
	pid := seedDecideParity(t, e, cs)
	require.NoError(t, cs.CreateCollection(t.Context(), &platstore.Collection{
		ProjectID: pid, Name: "default", Kind: platstore.CollectionUploaded, ItemLabel: "file",
		Stream: "main", IsDefault: true, Owner: "workspace",
	}))
	pushSuggestions(t, e, pid)
	d := leverageQuestion(t, readDecideView(t, e, pid))
	wide := sideOf(t, d, "Write use, not leverage.")
	assert.Contains(t, wide.Consequence, "Applies to the whole project.")
	narrow := sideOf(t, d, "Write apply, not leverage.")
	assert.Contains(t, narrow.Consequence, "Applies to docs.")
}

// One answer is written whole, in one append: keeping the brand-wide side
// drops the docs side and keeps the other. A member bounded to docs records
// the keep as a suggestion. Assigning the question needs every side in
// reach.
func TestRulesDecide_AnAnswerIsWrittenWhole_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs := decideSQLiteServer(t, caller)
	pid := seedDecideParity(t, e, cs)
	pushSuggestions(t, e, pid)
	d := leverageQuestion(t, readDecideView(t, e, pid))
	wide := sideOf(t, d, "Write use, not leverage.")
	narrow := sideOf(t, d, "Write apply, not leverage.")

	caller.reach = platauth.CoordinateReach{}.Add(platauth.CoordinateFilter{"surface": "docs"})
	var refusal ErrorResponse
	require.Equal(t, http.StatusForbidden, decideRoute(t, e, http.MethodPost, pid, "/rules/main/assign",
		ruleAssignRequest{ID: narrow.ID, UserID: new("member-b")}, &refusal),
		"the side asked by is in reach, the other side is not")
	before := loggedOps(t, cs, pid)
	var bounded screentypes.RuleDecideResultDTO
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide",
		ruleDecideRequest{ID: wide.ID, Answer: "keep"}, &bounded))
	var written []string
	for id := range loggedOps(t, cs, pid) {
		if !before[id] {
			written = append(written, id)
		}
	}
	suggested := suggestedOps(t, cs, pid)
	keptAsSuggestion := 0
	for _, id := range written {
		if suggested[id] {
			keptAsSuggestion++
		}
	}
	assert.Positive(t, keptAsSuggestion, "the keep of the brand-wide side, outside docs, is a suggestion")

	caller.reach = nil
	var res screentypes.RuleDecideResultDTO
	status := decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide", ruleDecideRequest{ID: wide.ID, Answer: "keep"}, &res)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "keep", res.Answer)
	for _, q := range readDecideView(t, e, pid).Decisions {
		assert.NotEqual(t, "leverage", q.Label, "both sides are decided")
	}
}
