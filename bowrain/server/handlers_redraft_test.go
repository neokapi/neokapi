package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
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
	bstore "github.com/neokapi/neokapi/bowrain/store"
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

	t.Run("by the block's id, which a page that shows it has", func(t *testing.T) {
		code, body := post(ownerToken, `{"block":"`+blockID+`","document":"en.json","locale":"fr"}`)
		require.Equal(t, http.StatusAccepted, code, body)
		var out RedraftResponse
		require.NoError(t, json.Unmarshal([]byte(body), &out))
		job, err := s.JobStore.GetJob(ctx, out.JobID)
		require.NoError(t, err)
		assert.Equal(t, blockID, job.RedraftBlock)
		assert.Equal(t, "en.json", job.ItemName)
	})

	t.Run("each request is audited", func(t *testing.T) {
		require.Eventually(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(audited) == 3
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

// Where the worker would make no draft, none is queued and the answer says so:
// on a stream whose drafting is off, and for a source that is not ready to be
// translated.
func TestRedraft_RefusesWhereNoDraftWouldBeMade(t *testing.T) {
	s, ownerToken := newTestServer(t)
	ctx := t.Context()
	require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: "redraft-off", Name: "Redraft off", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "test-ws",
		Properties: map[string]string{platstore.TranslateAfterProperty: string(model.TranslateAfterEstablished)},
	}))
	written := model.NewBlock("b1", "Departing soon")
	written.SetEditionStatus(model.EditionKey{}, model.Status(model.SourceStatusWritten))
	id := storeItemBlock(t, s.ContentStore, "redraft-off", "en.json", written)
	streams, ok := s.ContentStore.(platstore.StreamBranchStore)
	require.True(t, ok)
	require.NoError(t, streams.CreateStream(ctx, &platstore.Stream{
		ProjectID: "redraft-off", Name: "pr/1", Kind: platstore.StreamKindOverlay, Parent: "main",
		Visibility: platstore.StreamPublic,
	}))

	post := func(stream string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/test/redraft-off/context/redraft?stream="+url.QueryEscape(stream),
			strings.NewReader(`{"block":"`+id+`","locale":"fr"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+ownerToken)
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, r)
		return rec.Code, rec.Body.String()
	}

	code, body := post("main")
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, "the original is not ready to be translated")
	code, body = post("pr/1")
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, "drafting is off for stream pr/1")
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

// A draft replaces the translation as an edit does, so the block's access
// state asks the same of whoever requests one: a restricted block takes its
// owner or a reviewer of the language, a published one a project manager. The
// state is the one of the stream the draft is for, and the job keeps it. A
// state that cannot be read queues nothing.
func TestRedraft_AsksWhatTheBlocksAccessAsks(t *testing.T) {
	s, _ := newTestServer(t)
	ctx := t.Context()
	const project = "redraft-access"
	require.NoError(t, s.ContentStore.CreateProject(ctx, &platstore.Project{
		ID: project, Name: "Redraft access", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr", "de"}, WorkspaceID: "test-ws",
	}))
	cs := &unreadStore{PostgresStore: s.ContentStore.(*bstore.PostgresStore)}
	s.ContentStore = cs
	require.NoError(t, cs.CreateStream(ctx, &platstore.Stream{
		ProjectID: project, Name: "release", Parent: "main", Visibility: platstore.StreamPublic,
	}))
	states := map[string]map[string]string{
		"main":    {"open": bstore.BlockAccessOpen, "held": bstore.BlockAccessRestricted, "out": bstore.BlockAccessPublished},
		"release": {"open": bstore.BlockAccessRestricted, "held": bstore.BlockAccessOpen, "out": bstore.BlockAccessOpen},
	}
	require.NoError(t, s.AuthStore.SeedDefaultRoleTemplates(ctx, "test-ws"))
	member := func(role string, languages ...string) (string, string) {
		id := addProjectMember(t, s, "test-ws", project, role, languages)
		tok, err := platauth.GenerateToken(&platauth.User{ID: id, Email: id + "@test.com"}, "test-secret", time.Hour)
		require.NoError(t, err)
		return id, tok
	}
	ownerID, blockOwner := member("translator", "de", "fr")
	_, translator := member("translator", "fr")
	_, french := member("reviewer", "fr")
	_, german := member("reviewer", "de")
	_, manager := member("project-admin")
	for stream, units := range states {
		var blocks []*model.Block
		for unit := range units {
			b := model.NewBlock(unit, "Departing "+unit)
			b.SetTargetText("fr", "Départ "+unit)
			blocks = append(blocks, b)
		}
		require.NoError(t, cs.StoreBlocksForItem(ctx, project, stream, "en.json", blocks))
		rows, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: project, Stream: stream, ItemName: "en.json"})
		require.NoError(t, err)
		require.Len(t, rows, len(units))
		for _, sb := range rows {
			require.NoError(t, cs.SetBlockAccess(ctx, project, stream, sb.Block.ID, units[sb.SourceID], ownerID))
		}
	}
	post := func(token, stream, unit string) (int, string) {
		t.Helper()
		body := `{"decision":"` + contextnav.DecisionRefID("en.json", unit, "fr") + `"}`
		r := httptest.NewRequest(http.MethodPost, "/api/v1/test/"+project+"/context/redraft?stream="+stream, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.GetEcho().ServeHTTP(rec, r)
		return rec.Code, rec.Body.String()
	}
	queued := func() int {
		t.Helper()
		list, err := s.JobStore.ListJobs(ctx, "test-ws", nil, 100)
		require.NoError(t, err)
		return len(list)
	}

	people := map[string]string{"translator": translator, "owner of the text": blockOwner, "reviewer": french, "manager": manager}
	may := map[string][]string{
		"open": {"translator", "owner of the text", "reviewer", "manager"},
		"held": {"owner of the text", "reviewer", "manager"},
		"out":  {"manager"},
	}
	for unit, allowed := range may {
		for who, token := range people {
			before := queued()
			code, body := post(token, "main", unit)
			if !slices.Contains(allowed, who) {
				assert.Equal(t, http.StatusForbidden, code, "%s, %s: %s", unit, who, body)
				assert.Equal(t, before, queued(), "and no job")
				continue
			}
			require.Equal(t, http.StatusAccepted, code, "%s, %s: %s", unit, who, body)
			var out RedraftResponse
			require.NoError(t, json.Unmarshal([]byte(body), &out))
			job, err := s.JobStore.GetJob(ctx, out.JobID)
			require.NoError(t, err)
			assert.Equal(t, states["main"][unit], job.RedraftAccess, "the job keeps the state it was judged at")
		}
	}
	code, body := post(german, "main", "held")
	assert.Equal(t, http.StatusForbidden, code, body)

	code, body = post(translator, "release", "open")
	assert.Equal(t, http.StatusForbidden, code, "restricted on this stream: %s", body)
	assert.Contains(t, body, "drafting a restricted text again takes the review permission for fr")
	code, body = post(translator, "release", "out")
	assert.Equal(t, http.StatusAccepted, code, "published on main alone: %s", body)

	before := queued()
	cs.access = errors.New("the database does not answer")
	for who, token := range people {
		code, body = post(token, "main", "open")
		assert.Equal(t, http.StatusServiceUnavailable, code, "%s: %s", who, body)
	}
	assert.Equal(t, before, queued(), "nothing is queued on a state nobody read")
}
