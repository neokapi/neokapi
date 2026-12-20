package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
)

// A re-draft queues one translation job for one block and one language,
// through the job store and queue every translation job takes. It needs the
// permission a translation run needs, for that language, and each request is
// audited.
func TestRedraft_QueuesOneJobGatedAndAudited(t *testing.T) {
	s, ownerToken := newTestServer(t)
	require.NotNil(t, s.EventBus, "the server publishes its audit events on a bus")
	var mu sync.Mutex
	var audited []platev.Event
	s.EventBus.Subscribe(platev.EventBlockRedraftRequested, func(ev platev.Event) {
		mu.Lock()
		audited = append(audited, ev)
		mu.Unlock()
	})
	viewerToken := addWorkspaceMember(t, s, "viewer-user", "viewer@example.com", platauth.RoleViewer)
	ctx := t.Context()
	require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "redraft-proj", Name: "Redraft", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "test-ws",
	}))
	blk := model.NewBlock("b1", "Departing soon")
	blk.SetTargetText("fr", "Départ imminent")
	blockID := storeItemBlock(t, s.ContentStore, "redraft-proj", "en.json", blk)
	stored, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "redraft-proj", Stream: "main", IDs: []string{blockID}})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	contentKey := stored[0].ContentHash

	post := func(token, body string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/test/redraft-proj/context/redraft", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, r)
		return rec.Code, rec.Body.String()
	}

	t.Run("by decision", func(t *testing.T) {
		start := time.Now()
		code, body := post(ownerToken, `{"decision":"`+contextnav.DecisionRefID("en.json", "b1", "fr")+`"}`)
		t.Logf("redraft answered in %s", time.Since(start))
		require.Equal(t, http.StatusAccepted, code, body)
		var out RedraftResponse
		require.NoError(t, json.Unmarshal([]byte(body), &out))
		assert.Equal(t, "fr", out.Locale)
		job, err := s.JobStore.GetJob(ctx, out.JobID)
		require.NoError(t, err)
		assert.Equal(t, blockID, job.RedraftBlock, "the job drafts the one block")
		assert.Equal(t, "en.json", job.ItemName)
		assert.Equal(t, "fr", job.TargetLocale)
		assert.Equal(t, "test-user", job.CreatedBy)
	})

	t.Run("by content key", func(t *testing.T) {
		code, body := post(ownerToken, `{"block":"block:`+contentKey+`","locale":"fr"}`)
		require.Equal(t, http.StatusAccepted, code, body)
	})

	t.Run("each request is audited", func(t *testing.T) {
		require.Eventually(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(audited) == 2
		}, 5*time.Second, 20*time.Millisecond)
		mu.Lock()
		ev := audited[0]
		mu.Unlock()
		assert.Equal(t, "block", ev.ResourceType)
		assert.Equal(t, blockID, ev.ResourceID)
		assert.Equal(t, "test-user", ev.Actor)
		assert.Equal(t, "fr", ev.Data["locale"])
		assert.NotEmpty(t, ev.Data["job_id"])
	})

	t.Run("a viewer may not start one", func(t *testing.T) {
		code, _ := post(viewerToken, `{"decision":"`+contextnav.DecisionRefID("en.json", "b1", "fr")+`"}`)
		assert.Equal(t, http.StatusForbidden, code)
	})

	t.Run("a bad request is refused", func(t *testing.T) {
		code, _ := post(ownerToken, `{"block":"`+contentKey+`"}`)
		assert.Equal(t, http.StatusBadRequest, code, "no language")
		code, _ = post(ownerToken, `{"decision":"`+contextnav.DecisionRefID("en.json", "b1", "de")+`"}`)
		assert.Equal(t, http.StatusBadRequest, code, "not a target language")
		code, _ = post(ownerToken, `{"decision":"`+contextnav.DecisionRefID("en.json", "missing", "fr")+`"}`)
		assert.Equal(t, http.StatusNotFound, code)
		code, _ = post(ownerToken, `{"block":"`+url.QueryEscape("nope")+`","locale":"fr"}`)
		assert.Equal(t, http.StatusNotFound, code)
	})

	t.Run("an anonymous caller is refused", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/test/redraft-proj/context/redraft", strings.NewReader(`{}`))
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, r)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})
}

// Re-drafting an approved translation withdraws its approval, so it takes the
// review permission for the language, as a push withdrawing one does. A
// translator may still re-draft a translation nobody has approved.
func TestRedraft_AnApprovedTranslationTakesReviewPermission(t *testing.T) {
	s, _ := newTestServer(t)
	ctx := t.Context()
	require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "redraft-gate", Name: "Redraft gate", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "test-ws",
	}))
	approved := model.NewBlock("b1", "Departing soon")
	approved.SetTargetText("fr", "Départ imminent")
	approved.SetEditionStatus(model.EditionKey{Locale: "fr"}, model.Status(model.TargetStatusEstablished))
	drafted := model.NewBlock("b2", "Arriving soon")
	drafted.SetTargetText("fr", "Arrivée imminente")
	storeItemBlock(t, s.ContentStore, "redraft-gate", "en.json", approved)
	storeItemBlock(t, s.ContentStore, "redraft-gate", "other.json", drafted)

	token := func(userID string) string {
		tok, err := platauth.GenerateToken(&platauth.User{ID: userID, Email: userID + "@test.com"}, "test-secret", time.Hour)
		require.NoError(t, err)
		return tok
	}
	require.NoError(t, s.AuthStore.SeedDefaultRoleTemplates(ctx, "test-ws"))
	translator := token(addProjectMember(t, s, "test-ws", "redraft-gate", "translator", []string{"fr"}))
	reviewer := token(addProjectMember(t, s, "test-ws", "redraft-gate", "reviewer", []string{"fr"}))
	post := func(token, document, unit string) (int, string) {
		t.Helper()
		body := `{"decision":"` + contextnav.DecisionRefID(document, unit, "fr") + `"}`
		r := httptest.NewRequest(http.MethodPost, "/api/v1/test/redraft-gate/context/redraft", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, r)
		return rec.Code, rec.Body.String()
	}

	code, body := post(translator, "en.json", "b1")
	assert.Equal(t, http.StatusForbidden, code, body)
	assert.Contains(t, body, "review permission for fr")

	// The job records the edition and whether the requester may withdraw an
	// approval there: the worker reads it when the job runs.
	queued := func(body string) *jobs.TranslationJob {
		t.Helper()
		var out RedraftResponse
		require.NoError(t, json.Unmarshal([]byte(body), &out))
		job, err := s.JobStore.GetJob(ctx, out.JobID)
		require.NoError(t, err)
		return job
	}
	code, body = post(translator, "other.json", "b2")
	require.Equal(t, http.StatusAccepted, code, "a translation nobody approved: %s", body)
	job := queued(body)
	assert.Equal(t, "fr", job.RedraftEdition)
	assert.False(t, job.RedraftCleared, "a translator may not withdraw an approval")

	code, body = post(reviewer, "en.json", "b1")
	require.Equal(t, http.StatusAccepted, code, body)
	job = queued(body)
	assert.Equal(t, "fr", job.RedraftEdition)
	assert.True(t, job.RedraftCleared)
}
