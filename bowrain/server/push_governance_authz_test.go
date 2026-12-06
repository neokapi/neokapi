package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/project"
)

// commitWithGovernance commits a push carrying a governance document as a
// member holding perms, and lets the worker apply it.
func commitWithGovernance(t *testing.T, s *Server, projectID string, perms platauth.Permission, doc []byte) *httptest.ResponseRecorder {
	t.Helper()
	rec := commitGovernanceQueued(t, s, projectID, perms, doc)
	drainPushQueue(t, s)
	return rec
}

// commitGovernanceQueued commits the push and leaves it queued for the
// worker.
func commitGovernanceQueued(t *testing.T, s *Server, projectID string, perms platauth.Permission, doc []byte) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"governance": json.RawMessage(doc)})
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(payload))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := s.GetEcho().NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "test"}, {Name: "id", Value: projectID}, {Name: "ref", Value: "main"}})
	c.Set("workspace_id", "test-ws")
	c.Set("user_id", "test-user")
	c.Set("project_permissions", perms)
	if err := s.HandleSyncPushCommit(c); err != nil {
		require.ErrorIs(t, err, errAccessDenied)
	}
	return rec
}

// putGovernance stores a governance document for the stream directly, as a
// push that landed in between would have.
func putGovernance(t *testing.T, s *Server, projectID string, doc []byte) {
	t.Helper()
	applier, ok := s.ContentStore.(platstore.PushApplyStore)
	require.True(t, ok)
	require.NoError(t, applier.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
		return tx.(platstore.GovernanceWriter).PutProjectGovernance(t.Context(), &platstore.ProjectGovernance{
			ProjectID: projectID, Stream: "main", Digest: project.GovernanceDigest(doc), Document: doc,
		})
	}))
}

// governanceDoc encodes the governed recipe with the toolbar item's limit and
// the default voice set as given.
func governanceDoc(t *testing.T, toolbarLimit int, voice string) []byte {
	t.Helper()
	recipe := strings.Replace(governedPushRecipe, "constraints: {max_chars: 12}", "constraints: {max_chars: "+itoa(toolbarLimit)+"}", 1)
	recipe = strings.Replace(recipe, "voice: {profile: house}", "voice: {profile: "+voice+"}", 1)
	pc := recipeContext(t, recipe, nil)
	return pc.Governance
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// A push that replaces the governance document needs a permission that
// governs the project's context, one that loosens it needs manage_project,
// and each replacement is audited. A document the stream holds already needs
// nothing, and one over the size bound is refused.
func TestPushGovernance_Authorization(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)

	var mu sync.Mutex
	var audited []platev.Event
	srv.EventBus.Subscribe(platev.EventProjectSettingChanged, func(ev platev.Event) {
		if ev.ResourceType != "project_governance" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		audited = append(audited, ev)
	})
	auditedCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(audited)
	}
	held := func() string {
		t.Helper()
		g, err := srv.ContentStore.(platstore.GovernanceReader).GetProjectGovernance(t.Context(), pid, "main")
		require.NoError(t, err)
		if g == nil {
			return ""
		}
		return g.Digest
	}

	pusher := platauth.PermViewContent | platauth.PermManageFiles
	governor := pusher | platauth.PermManageTerms
	admin := platauth.DefaultPermissionsForRole(platauth.RoleAdmin).Permissions
	require.True(t, admin.Has(platauth.PermManageProject))

	first := governanceDoc(t, 12, "house")

	t.Run("a pusher who governs no context is refused", func(t *testing.T) {
		rec := commitWithGovernance(t, srv, pid, pusher, first)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Empty(t, held(), "nothing was stored")
		assert.Zero(t, auditedCount())
	})

	t.Run("a member who governs context puts it in force, and it is audited", func(t *testing.T) {
		rec := commitWithGovernance(t, srv, pid, governor, first)
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		assert.Equal(t, project.GovernanceDigest(first), held())
		require.Eventually(t, func() bool { return auditedCount() == 1 }, 5*time.Second, 10*time.Millisecond)
		mu.Lock()
		ev := audited[0]
		mu.Unlock()
		assert.Equal(t, "test-user", ev.Actor)
		assert.Equal(t, pid, ev.ProjectID)
		assert.Equal(t, "main", ev.ResourceID)
		assert.Equal(t, map[string]string{"governance_digest": ""}, ev.Before)
		assert.Equal(t, map[string]string{"governance_digest": project.GovernanceDigest(first)}, ev.After)
	})

	t.Run("the document the stream holds needs no permission and changes nothing", func(t *testing.T) {
		before := auditedCount()
		rec := commitWithGovernance(t, srv, pid, pusher, first)
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		assert.Equal(t, project.GovernanceDigest(first), held())
		assert.Equal(t, before, auditedCount(), "nothing was replaced, so nothing is audited")
	})

	t.Run("a member may tighten", func(t *testing.T) {
		tighter := governanceDoc(t, 10, "house")
		rec := commitWithGovernance(t, srv, pid, governor, tighter)
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		assert.Equal(t, project.GovernanceDigest(tighter), held())
	})

	t.Run("a member may not loosen a limit or a voice, and is told who can", func(t *testing.T) {
		current := held()
		for name, doc := range map[string][]byte{
			"a raised limit": governanceDoc(t, 40, "house"),
			"another voice":  governanceDoc(t, 10, "promo"),
		} {
			rec := commitWithGovernance(t, srv, pid, governor, doc)
			require.Equal(t, http.StatusForbidden, rec.Code, name)
			assert.Contains(t, rec.Body.String(), "manage_project", name)
			assert.Equal(t, current, held(), "%s: the server keeps what it holds", name)
		}
	})

	t.Run("an admin loosens", func(t *testing.T) {
		looser := governanceDoc(t, 40, "promo")
		rec := commitWithGovernance(t, srv, pid, admin, looser)
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		assert.Equal(t, project.GovernanceDigest(looser), held())
	})

	t.Run("a document over the size bound is refused", func(t *testing.T) {
		current := held()
		big := []byte(`{"version":1,"recipe":{"version":"v1","name":"` + strings.Repeat("x", platstore.MaxGovernanceDocument) + `"}}`)
		rec := commitWithGovernance(t, srv, pid, admin, big)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		assert.Equal(t, current, held())
	})

	t.Run("a replacement that lands after the check refuses the push", func(t *testing.T) {
		current := held()
		queued := governanceDoc(t, 8, "promo")
		rec := commitGovernanceQueued(t, srv, pid, admin, queued)
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		between := governanceDoc(t, 9, "promo")
		putGovernance(t, srv, pid, between)
		require.NotEqual(t, current, held())
		drainPushQueue(t, srv)
		assert.Equal(t, project.GovernanceDigest(between), held(),
			"the queued push was checked against another document, so it does not replace this one")
	})

	t.Run("a held document this server cannot read is replaced only by someone who may manage the project", func(t *testing.T) {
		putGovernance(t, srv, pid, []byte(`{"version":99,"recipe":{}}`))
		next := governanceDoc(t, 10, "house")
		rec := commitWithGovernance(t, srv, pid, governor, next)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "manage_project")
		rec = commitWithGovernance(t, srv, pid, admin, next)
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		assert.Equal(t, project.GovernanceDigest(next), held())
	})
}
