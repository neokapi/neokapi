package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// A token whose scopes are bound to one project reaches that project only:
// another project answers as if it did not exist, the project list names only
// its project, and the workspace holds nothing for it.
func TestTokenProjectScope_ReachesItsProjectOnly(t *testing.T) {
	pw := newPolicyWorkspace(t)
	owner := pw.byRole[platauth.RoleOwner]
	ws := "/api/v1/" + pw.slug

	create := func() string {
		rec := pw.do(t, http.MethodPost, ws+"/projects", owner, policyProjectBody)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var p struct{ ID string }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p))
		return p.ID
	}
	own, other := create(), create()
	bound := pw.mintToken(t, "bound", `["project:`+own+`:contribute"]`)

	for _, path := range []string{"/" + own, "/" + own + "/members"} {
		rec := pw.do(t, http.MethodGet, ws+path, bound, "")
		assert.Equal(t, http.StatusOK, rec.Code, path+": "+rec.Body.String())
	}
	for _, path := range []string{"/" + other, "/" + other + "/members"} {
		rec := pw.do(t, http.MethodGet, ws+path, bound, "")
		assert.Equal(t, http.StatusNotFound, rec.Code, path+": "+rec.Body.String())
	}
	rec := pw.do(t, http.MethodGet, ws+"/members", bound, "")
	assert.Equal(t, http.StatusForbidden, rec.Code, "the workspace holds nothing for a project-bound token")

	listed := func(bearer string) []string {
		rec := pw.do(t, http.MethodGet, ws+"/projects", bearer, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var ps []struct{ ID string }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &ps))
		ids := make([]string, 0, len(ps))
		for _, p := range ps {
			ids = append(ids, p.ID)
		}
		return ids
	}
	assert.Equal(t, []string{own}, listed(bound))
	assert.ElementsMatch(t, []string{own, other}, listed(pw.mintToken(t, "unbound", `["read"]`)))

	// A wildcard bound to one project is full access there and nowhere else.
	wild := pw.mintToken(t, "wild", `["project:`+own+`:*"]`)
	assert.Equal(t, http.StatusNotFound, pw.do(t, http.MethodGet, ws+"/"+other, wild, "").Code)
	assert.Equal(t, http.StatusForbidden, pw.do(t, http.MethodGet, ws+"/roles", wild, "").Code)
}

// A token bound to one project reads the workspace terminology that applies
// to it, judged on that project, and never a concept limited to another.
func TestTokenProjectScope_ConceptsOfItsProjectOnly(t *testing.T) {
	s, _, _ := conceptVisibilityFixture(t)
	seed := sha256.Sum256([]byte("bound-concepts"))
	bound := "bwt_" + hex.EncodeToString(seed[:])
	hash := sha256.Sum256([]byte(bound))
	require.NoError(t, s.AuthStore.CreateAPIToken(t.Context(), &platauth.APIToken{
		UserID: "test-user", WorkspaceID: "test-ws", Name: "bound", TokenPrefix: bound[:8],
		Scopes: `["project:p-open:read"]`,
	}, hex.EncodeToString(hash[:])))

	rec := memoryReq(t, s, http.MethodGet, "/api/v1/test/concepts?project=p-open", bound, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "c-open")
	assert.Contains(t, rec.Body.String(), "c-all", "a concept of the whole workspace applies to the project")
	assert.NotContains(t, rec.Body.String(), "c-hidden", "a concept limited to another project stays out")

	rec = memoryReq(t, s, http.MethodGet, "/api/v1/test/concepts/c-open/relations?project=p-open", bound, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "c-hidden", "nor a relation to one")
	assert.Equal(t, http.StatusNotFound,
		do(t, s, http.MethodGet, "/api/v1/test/concepts/c-hidden/relations?project=p-open", bound, ""))

	for _, query := range []string{"?project=p-hidden", "?project_id=p-hidden", "?project=p-hidden&project_id=p-open"} {
		assert.Equal(t, http.StatusNotFound, do(t, s, http.MethodGet, "/api/v1/test/concepts"+query, bound, ""),
			"%s: another project does not exist to the token", query)
	}
	assert.Equal(t, http.StatusNotFound, do(t, s, http.MethodGet, "/api/v1/test/concepts/c-open/relations?project=p-hidden", bound, ""))
	assert.Equal(t, http.StatusForbidden, do(t, s, http.MethodGet, "/api/v1/test/concepts", bound, ""),
		"with no project named the read is the workspace's, where the token holds nothing")
}
