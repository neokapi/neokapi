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

// member adds a member of test-ws holding the named role template on proj-a,
// scoped to languages, and returns their token.
func (f *reviewQueueScopeFixture) member(t *testing.T, userID, role string, languages ...string) string {
	t.Helper()
	ctx := t.Context()
	s := f.s
	u := &platauth.User{ID: userID, Email: userID + "@example.com", Name: userID}
	require.NoError(t, s.AuthStore.CreateUser(ctx, u))
	require.NoError(t, s.AuthStore.AddMember(ctx, "test-ws", u.ID, platauth.RoleMember))
	templates, err := s.AuthStore.ListRoleTemplates(ctx, "test-ws")
	require.NoError(t, err)
	if len(templates) == 0 {
		require.NoError(t, s.AuthStore.SeedDefaultRoleTemplates(ctx, "test-ws"))
		templates, err = s.AuthStore.ListRoleTemplates(ctx, "test-ws")
		require.NoError(t, err)
	}
	var roleID string
	for _, rt := range templates {
		if rt.Name == role {
			roleID = rt.ID
		}
	}
	require.NotEmpty(t, roleID, "role template %s", role)
	require.NoError(t, s.AuthStore.AddProjectMember(ctx, &platauth.ProjectMembership{
		ProjectID: "proj-a", UserID: u.ID, RoleID: roleID, WorkspaceID: "test-ws", Languages: languages,
	}))
	token, err := platauth.GenerateToken(u, "test-secret", time.Hour)
	require.NoError(t, err)
	return token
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
	token := f.member(t, "fr-reviewer", "reviewer", "fr")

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

// TestReviewQueue_DecidingNeedsReviewPermission: an item with no locale skips
// the language check and still needs review permission on the project, for a
// single decision and for a batch.
func TestReviewQueue_DecidingNeedsReviewPermission(t *testing.T) {
	f := newReviewQueueScopeFixture(t)
	s := f.s
	viewer := f.member(t, "viewer", "observer")
	it := f.item(t, "proj-a", "Acme", "")
	base := "/api/v1/test/proj-a/review-queue/main/"

	assert.Equal(t, http.StatusForbidden,
		do(t, s, http.MethodPost, base+it.ID+"/decide", viewer, `{"decision":"approve"}`))
	assert.Equal(t, http.StatusForbidden,
		do(t, s, http.MethodPost, base+"batch-decide", viewer, `{"item_ids":["`+it.ID+`"],"decision":"approve"}`))
	assert.Equal(t, http.StatusForbidden,
		do(t, s, http.MethodPost, base+"sync", viewer, `{"decisions":[{"item_id":"`+it.ID+`","decision":"approve"}]}`))
	assert.Equal(t, http.StatusForbidden,
		do(t, s, http.MethodPost, base+it.ID+"/split", viewer, `{"occurrence_ids":["b1"]}`))
	assert.Equal(t, bstore.ReviewItemPending, f.status(t, "proj-a", it.ID))
	assert.Empty(t, f.dntTexts(t, "proj-a"))
}

// TestReviewQueue_AssignChecksBothSides: the caller needs review or member
// management in the item's language, and the assignee must be a member who
// may review the project in that language.
func TestReviewQueue_AssignChecksBothSides(t *testing.T) {
	f := newReviewQueueScopeFixture(t)
	s := f.s
	viewer := f.member(t, "viewer", "observer")
	frReviewer := f.member(t, "fr-reviewer", "reviewer", "fr")
	f.member(t, "translator", "translator")
	fr := f.item(t, "proj-a", "Acme", "fr")
	de := f.item(t, "proj-a", "Globex", "de")
	base := "/api/v1/test/proj-a/review-queue/main/"
	assign := func(token, itemID, assignee string) int {
		return do(t, s, http.MethodPost, base+itemID+"/assign", token, `{"user_id":"`+assignee+`"}`)
	}

	assert.Equal(t, http.StatusForbidden, assign(viewer, fr.ID, "fr-reviewer"), "a viewer may not assign")
	assert.Equal(t, http.StatusForbidden, assign(frReviewer, de.ID, "test-user"), "outside the caller's languages")

	assert.Equal(t, http.StatusUnprocessableEntity, assign(f.ownerToken, fr.ID, "other-user"), "not a member of the workspace")
	assert.Equal(t, http.StatusUnprocessableEntity, assign(f.ownerToken, fr.ID, "nobody"), "no such user")
	assert.Equal(t, http.StatusUnprocessableEntity, assign(f.ownerToken, fr.ID, "translator"), "no review permission")
	assert.Equal(t, http.StatusUnprocessableEntity, assign(f.ownerToken, de.ID, "fr-reviewer"), "outside the assignee's languages")
	assert.Equal(t, http.StatusUnprocessableEntity, assign(f.ownerToken, fr.ID, ""), "no assignee")
	for _, id := range []string{fr.ID, de.ID} {
		got, err := f.rq.GetItem(t.Context(), "proj-a", id)
		require.NoError(t, err)
		assert.Empty(t, got.AssignedTo)
	}

	assert.Equal(t, http.StatusOK, assign(f.ownerToken, fr.ID, "fr-reviewer"))
	assert.Equal(t, http.StatusOK, assign(frReviewer, fr.ID, "fr-reviewer"), "a reviewer may assign in their language")
	got, err := f.rq.GetItem(t.Context(), "proj-a", fr.ID)
	require.NoError(t, err)
	assert.Equal(t, "fr-reviewer", got.AssignedTo)
	assert.Equal(t, bstore.ReviewItemAssigned, got.Status)
}
