package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/mailer"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/terms"
)

// These tests pin the summons: submitting a change-set must reach the people
// who can approve it. Without one, a `kapi push` that proposes governed
// concepts flips a status and leaves the reviewer with nothing to find.

// summonsHarness wires a server with a SQLite task store, the email choices on
// PostgreSQL, a fake knowledge store, a scripted auth store and a recording mail
// sender: everything the submit path touches, with no network.
type summonsHarness struct {
	srv   *Server
	fake  *fakeKnowledgeStore
	sends *recordingSender
	auth  *summonsAuthStore
}

const (
	summonsWSID   = "ws-summons"
	summonsWSSlug = "acme"
)

func newSummonsHarness(t *testing.T) *summonsHarness {
	t.Helper()
	cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "summons.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	srv := shutdownOnCleanup(t, NewServer(DefaultConfig()))
	srv.Config.AppPublicURL = "https://app.example.test"
	srv.wsStores.termsFactory = func() terms.Store {
		return &testTermStore{terms.NewInMemoryStore()}
	}
	fake := newFakeKnowledgeStore()
	srv.KnowledgeStore = fake
	srv.TaskStore = bstore.NewTaskStore(cs.DB())
	db := pgtest.NewTestDB(t)
	storekeytest.Workspace(t, db, summonsWSID, summonsWSSlug)
	srv.PreferenceStore = bstore.NewPreferenceStore(db.DB)

	as := &summonsAuthStore{
		workspace: &platauth.Workspace{ID: summonsWSID, Slug: summonsWSSlug, Name: "Acme"},
		members: []*platauth.Membership{
			{UserID: "author", WorkspaceID: summonsWSID, Role: platauth.RoleOwner},
			{UserID: "owner", WorkspaceID: summonsWSID, Role: platauth.RoleOwner},
			{UserID: "translator", WorkspaceID: summonsWSID, Role: platauth.RoleMember},
		},
		users: map[string]*platauth.User{
			"author":     {ID: "author", Email: "author@acme.test", Name: "Ada"},
			"owner":      {ID: "owner", Email: "owner@acme.test", Name: "Otto"},
			"translator": {ID: "translator", Email: "t@acme.test", Name: "Tan"},
		},
	}
	srv.AuthStore = as

	sends := &recordingSender{}
	m, err := mailer.New(sends)
	require.NoError(t, err)
	srv.Mailer = m

	return &summonsHarness{srv: srv, fake: fake, sends: sends, auth: as}
}

// ctx builds an echo context on the workspace route with full permissions.
func (h *summonsHarness) ctx(method, target, body, actor string, params ...string) (*echo.Context, *httptest.ResponseRecorder) {
	var r *strings.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	var req *http.Request
	if r != nil {
		req = httptest.NewRequest(method, target, r)
		req.Header.Set("Content-Type", echo.MIMEApplicationJSON)
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	rec := httptest.NewRecorder()
	c := h.srv.GetEcho().NewContext(req, rec)
	setCallerPermissions(c, platauth.PermAll)
	c.Set("workspace_id", summonsWSID)
	c.Set("user_id", actor)

	names, values := []string{"ws"}, []string{summonsWSSlug}
	for i := 0; i+1 < len(params); i += 2 {
		names = append(names, params[i])
		values = append(values, params[i+1])
	}
	c.SetPathValues(pathValuesOf(names, values))
	return c, rec
}

// draftWithGovernedOps creates a draft change-set authored by "author" carrying
// n governed concept deletions, and returns its id.
func (h *summonsHarness) draftWithGovernedOps(t *testing.T, name string, n int) string {
	t.Helper()
	ctx := context.Background()
	cs := &knowledge.ChangeSet{
		WorkspaceID: summonsWSID,
		Name:        name,
		Status:      knowledge.ChangeSetDraft,
		CreatedBy:   "author",
	}
	require.NoError(t, h.fake.CreateChangeSet(ctx, cs))
	for i := range n {
		payload, err := json.Marshal(knowledge.ConceptDeletePayload{ConceptID: "c" + string(rune('a'+i))})
		require.NoError(t, err)
		require.NoError(t, h.fake.AppendOp(ctx, &knowledge.ChangeSetOp{
			WorkspaceID: summonsWSID,
			ChangesetID: cs.ID,
			Op:          knowledge.OpConceptDelete,
			Payload:     payload,
			CreatedBy:   "author",
		}))
	}
	return cs.ID
}

func (h *summonsHarness) openTasks(t *testing.T) []bstore.Task {
	t.Helper()
	res, err := h.srv.TaskStore.List(context.Background(), bstore.TaskQuery{
		WorkspaceID: summonsWSID,
		Statuses:    []string{string(bstore.TaskStatusOpen), string(bstore.TaskStatusInProgress)},
	})
	require.NoError(t, err)
	return res.Tasks
}

// TestSubmitChangeSetOpensReviewTaskAndMails pins what a governed change-set
// arriving by push must leave behind: a task in the queue and a mail in every
// eligible reviewer's inbox — and never in the author's, who cannot approve it.
func TestSubmitChangeSetOpensReviewTaskAndMails(t *testing.T) {
	h := newSummonsHarness(t)
	id := h.draftWithGovernedOps(t, "kapi push — governed concepts", 57)

	c, rec := h.ctx(http.MethodPost, "/api/v1/acme/changesets/"+id+"/submit", "", "author", "id", id)
	require.NoError(t, h.srv.HandleSubmitChangeSet(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	tasks := h.openTasks(t)
	require.Len(t, tasks, 1, "a submitted change-set opens exactly one review task")
	task := tasks[0]
	assert.Equal(t, bstore.TaskReviewTerms, task.Type)
	assert.Equal(t, bstore.TaskPriorityHigh, task.Priority, "a governed change-set is high priority")
	assert.Equal(t, "owner", task.AssigneeID, "assigned to an eligible reviewer, never the author")
	assert.Equal(t, id, task.Data["changeset_id"])
	assert.Equal(t, "57", task.Data["op_count"])
	assert.Contains(t, task.Title, "57 changes")

	require.Len(t, h.sends.messages(), 1, "one reviewer, one mail")
	msg := h.sends.messages()[0]
	assert.Equal(t, "owner@acme.test", msg.to)
	assert.Contains(t, msg.subject, "Waiting for your review")
	assert.Contains(t, msg.subject, "kapi push — governed concepts")
	assert.Contains(t, msg.body, "/acme/review?item=change%3A"+id, "the mail opens the change in Review")
	assert.Contains(t, msg.body, "57 changes")
	assert.Contains(t, msg.body, "Ada", "the mail names who proposed it")
}

// TestSubmitChangeSetSkipsAuthorAndNonReviewers pins the reach: only members who
// hold the permission the approve gate checks are summoned.
func TestSubmitChangeSetSkipsAuthorAndNonReviewers(t *testing.T) {
	h := newSummonsHarness(t)
	id := h.draftWithGovernedOps(t, "ban a term", 1)

	c, rec := h.ctx(http.MethodPost, "/api/v1/acme/changesets/"+id+"/submit", "", "author", "id", id)
	require.NoError(t, h.srv.HandleSubmitChangeSet(c))
	require.Equal(t, http.StatusOK, rec.Code)

	var recipients []string
	for _, m := range h.sends.messages() {
		recipients = append(recipients, m.to)
	}
	assert.Equal(t, []string{"owner@acme.test"}, recipients,
		"the author cannot approve their own change-set, and a member has no manage_voice")
	assert.Contains(t, h.openTasks(t)[0].Title, "1 change", "one change reads as singular")
}

// TestSubmitChangeSetWithNoEligibleReviewer keeps the work visible even when
// nobody else can approve it: the task still lands, unassigned. The author is an
// admin, because an owner in that place decides alone
// (TestAlone_AChangeIsInForceWhenItIsSent).
func TestSubmitChangeSetWithNoEligibleReviewer(t *testing.T) {
	h := newSummonsHarness(t)
	h.auth.members = []*platauth.Membership{
		{UserID: "author", WorkspaceID: summonsWSID, Role: platauth.RoleAdmin},
	}
	id := h.draftWithGovernedOps(t, "solo", 2)

	c, rec := h.ctx(http.MethodPost, "/api/v1/acme/changesets/"+id+"/submit", "", "author", "id", id)
	require.NoError(t, h.srv.HandleSubmitChangeSet(c))
	require.Equal(t, http.StatusOK, rec.Code)

	tasks := h.openTasks(t)
	require.Len(t, tasks, 1)
	assert.Empty(t, tasks[0].AssigneeID, "unassigned, but in the queue where it can be seen")
	assert.Empty(t, h.sends.messages(), "nobody to mail")
}

// TestChangeSetDecisionClosesReviewTask covers the other end of the loop: a
// decided change-set must clear its reviewer's queue.
func TestChangeSetDecisionClosesReviewTask(t *testing.T) {
	for _, tc := range []struct {
		name   string
		decide func(h *summonsHarness, id string) error
	}{
		{"approve", func(h *summonsHarness, id string) error {
			c, _ := h.ctx(http.MethodPost, "/api/v1/acme/changesets/"+id+"/approve", `{"comment":"ok"}`, "owner", "id", id)
			return h.srv.HandleApproveChangeSet(c)
		}},
		{"reject", func(h *summonsHarness, id string) error {
			c, _ := h.ctx(http.MethodPost, "/api/v1/acme/changesets/"+id+"/reject", `{"comment":"no"}`, "owner", "id", id)
			return h.srv.HandleRejectChangeSet(c)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSummonsHarness(t)
			id := h.draftWithGovernedOps(t, "decide me", 3)

			c, _ := h.ctx(http.MethodPost, "/api/v1/acme/changesets/"+id+"/submit", "", "author", "id", id)
			require.NoError(t, h.srv.HandleSubmitChangeSet(c))
			require.Len(t, h.openTasks(t), 1)

			require.NoError(t, tc.decide(h, id))
			assert.Empty(t, h.openTasks(t), "the decision closes the review task")
		})
	}
}

// TestReviewRequestMailRespectsPreference: a reviewer who has turned the emails
// of tasks off is mailed no request, and has the task in the app all the same.
func TestReviewRequestMailRespectsPreference(t *testing.T) {
	h := newSummonsHarness(t)
	submit := func(name string) {
		id := h.draftWithGovernedOps(t, name, 1)
		c, rec := h.ctx(http.MethodPost, "/", "", "author", "id", id)
		require.NoError(t, h.srv.HandleSubmitChangeSet(c))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}

	submit("first")
	require.Len(t, h.sends.messages(), 1, "on until the reviewer turns it off")
	assert.Contains(t, h.sends.messages()[0].body, `href="https://app.example.test/acme/user-settings?show=emails"`)

	require.NoError(t, h.srv.PreferenceStore.Upsert(t.Context(), &bstore.NotificationPreference{
		UserID: "owner", WorkspaceID: summonsWSID, Category: bstore.CategoryTask, Web: true,
	}))
	submit("second")
	assert.Len(t, h.sends.messages(), 1)
	assert.Len(t, h.openTasks(t), 2)
}

// ---------------------------------------------------------------------------
// Fakes
// ---------------------------------------------------------------------------

// recordingSender captures every message a Mailer dispatches.
type recordingSender struct {
	mu   sync.Mutex
	msgs []sentMessage
}

type sentMessage struct{ to, subject, body string }

func (r *recordingSender) Send(_ context.Context, to, subject, htmlBody string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, sentMessage{to: to, subject: subject, body: htmlBody})
	return nil
}

func (r *recordingSender) messages() []sentMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sentMessage(nil), r.msgs...)
}

// summonsAuthStore is the slice of auth.AuthStore the summons reads: workspace
// membership, per-role overrides, and user records. Everything else is nil and
// would panic if reached, which is the point — it pins the reach.
type summonsAuthStore struct {
	plainAuthStore
	workspace *platauth.Workspace
	members   []*platauth.Membership
	users     map[string]*platauth.User
	overrides map[platauth.Role]platauth.Permission
}

func (m *summonsAuthStore) ListMembers(context.Context, string) ([]*platauth.Membership, error) {
	return m.members, nil
}

func (m *summonsAuthStore) GetMembership(_ context.Context, _, userID string) (*platauth.Membership, error) {
	for _, member := range m.members {
		if member.UserID == userID {
			return member, nil
		}
	}
	return nil, sql.ErrNoRows
}

func (m *summonsAuthStore) GetWorkspaceRoleOverride(_ context.Context, _ string, role platauth.Role) (platauth.Permission, bool, error) {
	p, ok := m.overrides[role]
	return p, ok, nil
}

func (m *summonsAuthStore) GetUser(_ context.Context, id string) (*platauth.User, error) {
	if u, ok := m.users[id]; ok {
		return u, nil
	}
	return nil, assertNoUser
}

func (m *summonsAuthStore) GetWorkspace(context.Context, string) (*platauth.Workspace, error) {
	return m.workspace, nil
}

// GetWorkspaceBySlug is what the job-failure summons falls back to: the
// extraction queue's table has no workspace id, so its events carry the slug
// alone.
func (m *summonsAuthStore) GetWorkspaceBySlug(_ context.Context, slug string) (*platauth.Workspace, error) {
	if m.workspace != nil && m.workspace.Slug == slug {
		return m.workspace, nil
	}
	return nil, assertNoUser
}

// Close satisfies the store lifecycle the server's shutdown walks.
func (m *summonsAuthStore) Close() error { return nil }

// assertNoUser is the sentinel a missing user resolves to.
var assertNoUser = errNoSuchUser{}

type errNoSuchUser struct{}

func (errNoSuchUser) Error() string { return "no such user" }
