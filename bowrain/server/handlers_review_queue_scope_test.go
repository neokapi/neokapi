package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// reviewQueueScopeFixture is two workspaces, each with one project, and a
// review queue on the server's own database.
type reviewQueueScopeFixture struct {
	s          *Server
	ownerToken string // owner of "test" (test-ws), which holds proj-a
	otherToken string // owner of "other" (other-ws), which holds proj-b
	rq         *bstore.ReviewQueueStore
}

func newReviewQueueScopeFixture(t *testing.T) *reviewQueueScopeFixture {
	t.Helper()
	s, ownerToken := newTestServer(t)
	otherToken := addWorkspaceWithOwner(t, s, "other-ws", "other", "other-user", "other@example.com")
	pg, ok := s.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok, "the test server's content store is PostgreSQL")
	rq := bstore.NewReviewQueueStore(pg.SQLDB())
	s.ReviewQueueStore = rq

	ctx := t.Context()
	for _, p := range []*platstore.Project{
		{ID: "proj-a", Name: "A", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr", "de"}, WorkspaceID: "test-ws"},
		{ID: "proj-b", Name: "B", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "other-ws"},
	} {
		require.NoError(t, s.ContentStore.CreateProject(ctx, p))
	}
	return &reviewQueueScopeFixture{s: s, ownerToken: ownerToken, otherToken: otherToken, rq: rq}
}

// item creates a pending entity review in a project, marked do-not-translate
// so an approval records a do-not-translate entry.
func (f *reviewQueueScopeFixture) item(t *testing.T, projectID, text, locale string, blocks ...string) *bstore.ReviewItem {
	t.Helper()
	data, err := json.Marshal(model.EntityAnnotation{Text: text, Type: model.EntityOrganization, DNT: true})
	require.NoError(t, err)
	it := &bstore.ReviewItem{ProjectID: projectID, Type: bstore.ReviewItemEntityReview, Data: data, Locale: locale, Confidence: 0.9}
	for _, b := range blocks {
		it.Occurrences = append(it.Occurrences, bstore.Occurrence{BlockID: b})
	}
	require.NoError(t, f.rq.CreateItem(t.Context(), it))
	return it
}

func (f *reviewQueueScopeFixture) status(t *testing.T, projectID, id string) bstore.ReviewItemStatus {
	t.Helper()
	got, err := f.rq.GetItem(t.Context(), projectID, id)
	require.NoError(t, err)
	return got.Status
}

func (f *reviewQueueScopeFixture) dntTexts(t *testing.T, projectID string) []string {
	t.Helper()
	entries, err := f.rq.ListDNTEntries(t.Context(), projectID)
	require.NoError(t, err)
	var texts []string
	for _, e := range entries {
		texts = append(texts, e.Text)
	}
	return texts
}

// TestReviewQueue_ItemsOutsideTheRouteProject: every item route answers only
// for an item of the project the path names, so an owner of another workspace
// addressing an item id through their own project gets a 404 and changes
// nothing.
func TestReviewQueue_ItemsOutsideTheRouteProject(t *testing.T) {
	f := newReviewQueueScopeFixture(t)
	s := f.s
	foreign := f.item(t, "proj-a", "Acme", "fr", "b1", "b2")
	base := "/api/v1/other/proj-b/review-queue/main/"

	t.Run("get", func(t *testing.T) {
		assert.Equal(t, http.StatusNotFound, do(t, s, http.MethodGet, base+foreign.ID, f.otherToken, ""))
	})
	t.Run("decide", func(t *testing.T) {
		assert.Equal(t, http.StatusNotFound,
			do(t, s, http.MethodPost, base+foreign.ID+"/decide", f.otherToken, `{"decision":"approve"}`))
	})
	t.Run("assign", func(t *testing.T) {
		assert.Equal(t, http.StatusNotFound,
			do(t, s, http.MethodPost, base+foreign.ID+"/assign", f.otherToken, `{"user_id":"other-user"}`))
	})
	t.Run("split", func(t *testing.T) {
		assert.Equal(t, http.StatusNotFound,
			do(t, s, http.MethodPost, base+foreign.ID+"/split", f.otherToken, `{"occurrence_ids":["b2"]}`))
	})
	t.Run("batch-decide", func(t *testing.T) {
		code, body := doWithBody(t, s, http.MethodPost, base+"batch-decide", f.otherToken,
			`{"item_ids":["`+foreign.ID+`"],"decision":"approve"}`)
		require.Equal(t, http.StatusOK, code, body)
		var resp struct {
			Decided int `json:"decided"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &resp))
		assert.Zero(t, resp.Decided)
	})
	t.Run("sync", func(t *testing.T) {
		code, body := doWithBody(t, s, http.MethodPost, base+"sync", f.otherToken,
			`{"decisions":[{"item_id":"`+foreign.ID+`","decision":"approve"}]}`)
		require.Equal(t, http.StatusOK, code, body)
		var resp struct {
			Synced    int      `json:"synced"`
			Conflicts []string `json:"conflicts"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &resp))
		assert.Zero(t, resp.Synced)
		assert.Equal(t, []string{foreign.ID}, resp.Conflicts)
	})

	// The item is as it was: undecided, unassigned, unsplit, and no
	// do-not-translate entry was recorded for either project.
	got, err := f.rq.GetItem(t.Context(), "proj-a", foreign.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ReviewItemPending, got.Status)
	assert.Empty(t, got.AssignedTo)
	assert.Len(t, got.Occurrences, 2)
	list, err := f.rq.ListItems(t.Context(), bstore.ReviewQueueQuery{ProjectID: "proj-a"})
	require.NoError(t, err)
	assert.Equal(t, 1, list.Total)
	assert.Empty(t, f.dntTexts(t, "proj-a"))
	assert.Empty(t, f.dntTexts(t, "proj-b"))
}

// TestReviewQueue_SameProjectStillWorks: the routes keep answering for an item
// of the project the path names, and an approval records its
// do-not-translate entry.
func TestReviewQueue_SameProjectStillWorks(t *testing.T) {
	f := newReviewQueueScopeFixture(t)
	s := f.s
	base := "/api/v1/test/proj-a/review-queue/main/"
	one := f.item(t, "proj-a", "Acme", "fr", "b1", "b2")
	two := f.item(t, "proj-a", "Globex", "fr")
	three := f.item(t, "proj-a", "Initech", "fr")

	code, body := doWithBody(t, s, http.MethodGet, base+one.ID, f.ownerToken, "")
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, one.ID)

	require.Equal(t, http.StatusOK,
		do(t, s, http.MethodPost, base+one.ID+"/assign", f.ownerToken, `{"user_id":"test-user"}`))
	code, body = doWithBody(t, s, http.MethodPost, base+one.ID+"/split", f.ownerToken, `{"occurrence_ids":["b2"]}`)
	require.Equal(t, http.StatusOK, code, body)

	require.Equal(t, http.StatusOK,
		do(t, s, http.MethodPost, base+one.ID+"/decide", f.ownerToken, `{"decision":"approve"}`))
	assert.Equal(t, bstore.ReviewItemApproved, f.status(t, "proj-a", one.ID))

	code, body = doWithBody(t, s, http.MethodPost, base+"batch-decide", f.ownerToken,
		`{"item_ids":["`+two.ID+`"],"decision":"approve"}`)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"decided":1`)

	code, body = doWithBody(t, s, http.MethodPost, base+"sync", f.ownerToken,
		`{"decisions":[{"item_id":"`+three.ID+`","decision":"approve"}]}`)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"synced":1`)

	// The side effects run after the response; wait for all three entries.
	assert.Eventually(t, func() bool { return len(f.dntTexts(t, "proj-a")) == 3 }, 5*time.Second, 20*time.Millisecond)
	assert.ElementsMatch(t, []string{"Acme", "Globex", "Initech"}, f.dntTexts(t, "proj-a"))
}

// TestReviewQueue_SyncKeepsToTheCallersLanguages: a decision synced from a
// device passes the same language check as a decision made online, so a
// reviewer scoped to French cannot decide a German item through /sync.
func TestReviewQueue_SyncKeepsToTheCallersLanguages(t *testing.T) {
	f := newReviewQueueScopeFixture(t)
	s := f.s
	ctx := t.Context()

	reviewer := &platauth.User{ID: "fr-reviewer", Email: "fr@example.com", Name: "fr"}
	require.NoError(t, s.AuthStore.CreateUser(ctx, reviewer))
	require.NoError(t, s.AuthStore.AddMember(ctx, "test-ws", reviewer.ID, platauth.RoleMember))
	require.NoError(t, s.AuthStore.SeedDefaultRoleTemplates(ctx, "test-ws"))
	templates, err := s.AuthStore.ListRoleTemplates(ctx, "test-ws")
	require.NoError(t, err)
	var reviewerRole string
	for _, rt := range templates {
		if rt.Name == "reviewer" {
			reviewerRole = rt.ID
		}
	}
	require.NotEmpty(t, reviewerRole)
	require.NoError(t, s.AuthStore.AddProjectMember(ctx, &platauth.ProjectMembership{
		ProjectID: "proj-a", UserID: reviewer.ID, RoleID: reviewerRole, WorkspaceID: "test-ws", Languages: []string{"fr"},
	}))
	token, err := platauth.GenerateToken(reviewer, "test-secret", time.Hour)
	require.NoError(t, err)

	fr := f.item(t, "proj-a", "Acme", "fr")
	de := f.item(t, "proj-a", "Globex", "de")
	base := "/api/v1/test/proj-a/review-queue/main/"

	assert.Equal(t, http.StatusForbidden,
		do(t, s, http.MethodPost, base+de.ID+"/decide", token, `{"decision":"approve"}`),
		"decide refuses a language outside the caller's scope")

	code, body := doWithBody(t, s, http.MethodPost, base+"sync", token,
		`{"decisions":[{"item_id":"`+fr.ID+`","decision":"approve"},{"item_id":"`+de.ID+`","decision":"approve"}]}`)
	require.Equal(t, http.StatusOK, code, body)
	var resp struct {
		Synced  int      `json:"synced"`
		Refused []string `json:"refused"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &resp))
	assert.Equal(t, 1, resp.Synced)
	assert.Equal(t, []string{de.ID}, resp.Refused)
	assert.Equal(t, bstore.ReviewItemApproved, f.status(t, "proj-a", fr.ID))
	assert.Equal(t, bstore.ReviewItemPending, f.status(t, "proj-a", de.ID))
}
