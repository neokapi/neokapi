package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
)

// logKinds reads a project's log as the server holds it: its key and the
// kind of each operation.
func logKinds(t *testing.T, s *Server, projectID string) (workspace.ProjectKey, []string) {
	t.Helper()
	log, key, err := s.ProjectLog(t.Context(), projectID)
	require.NoError(t, err)
	if key == "" {
		return "", nil
	}
	ops, err := log.Select(t.Context(), workspace.OpQuery{Project: key})
	require.NoError(t, err)
	var kinds []string
	for _, op := range ops {
		kinds = append(kinds, op.Kind)
	}
	return key, kinds
}

// A project created in the web is born with its context identity: the server
// mints a context key and opens the project's log with a segment of its own.
// A create from a checkout keeps the checkout's identity, its recipe's id or
// its name, and one naming two identities is refused.
func TestCreateProject_MintsTheContextKeyAndOpensTheLog(t *testing.T) {
	s, token := newTestServer(t)
	withPostgresTerms(t, s)

	create := func(body string) (int, platstore.Project) {
		t.Helper()
		rec := memoryReq(t, s, http.MethodPost, "/api/v1/test/projects", token, body)
		var p platstore.Project
		if rec.Code < 300 {
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p))
		}
		return rec.Code, p
	}

	code, web := create(`{"name":"Web","default_source_language":"en","target_languages":["nb"]}`)
	require.Equal(t, http.StatusCreated, code)
	require.NoError(t, coreproj.ValidateID(web.ContextKey))
	assert.NotEmpty(t, web.ContextKey, "the server mints a context key")
	key, kinds := logKinds(t, s, web.ID)
	assert.Equal(t, workspace.ProjectKey(web.ContextKey), key)
	assert.Equal(t, []string{workspace.OpCreateProject}, kinds, "the server's first segment opens the log")
	cs := s.ContentStore.(*bstore.PostgresStore)
	names, err := cs.ListContextObjects(t.Context(), web.ID, workspace.RemoteLogDir)
	require.NoError(t, err)
	require.Len(t, names, 1)
	first, err := cs.GetContextObject(t.Context(), web.ID, names[0])
	require.NoError(t, err)
	assert.Equal(t, platstore.ServerPusher(), first.PushedBy, "the first segment carries the server's mark")

	const recipeID = "prj_webonlyrecipeaaaaaaaaaaaaaa"
	code, fromRecipe := create(`{"id":"` + recipeID + `","name":"Recipe","default_source_language":"en"}`)
	require.Equal(t, http.StatusCreated, code)
	assert.Equal(t, recipeID, fromRecipe.ContextKey, "a recipe's id is the key")

	code, again := create(`{"id":"` + recipeID + `","name":"Recipe","default_source_language":"en"}`)
	require.Equal(t, http.StatusOK, code, "a second clone is answered with the project held")
	assert.Equal(t, recipeID, again.ContextKey)
	_, kinds = logKinds(t, s, fromRecipe.ID)
	assert.Equal(t, []string{workspace.OpCreateProject}, kinds, "connecting again opens no second log")

	code, named := create(`{"context_key":"Northsea","name":"Northsea","default_source_language":"en"}`)
	require.Equal(t, http.StatusCreated, code)
	assert.Equal(t, "Northsea", named.ContextKey, "a recipe with no id keeps its name as its key")

	code, _ = create(`{"id":"prj_webonlyrecipebbbbbbbbbbbbbb","context_key":"Northsea","name":"Two","default_source_language":"en"}`)
	assert.Equal(t, http.StatusBadRequest, code, "an id and a key naming two identities")
	code, _ = create(`{"context_key":"at_aaaaaaaaaaaaaaaa","name":"Checkout","default_source_language":"en"}`)
	assert.Equal(t, http.StatusBadRequest, code, "a key derived from one checkout")
}

// A project created before each was born with a log gets one at startup. The
// rows then become the logs' projection: a concept the workspace wrote while a
// project had no log, which no admitted operation accounts for, is dropped,
// and nothing is recorded on the server's account to keep it. Running the
// pass again changes nothing.
func TestOpenProjectLogs_BindsUnboundProjectsAndResetsTheirTerms(t *testing.T) {
	s, _ := newTestServer(t)
	cs := withPostgresTerms(t, s)
	boundProject(t, cs, "p-old", "")
	boundProject(t, cs, "prj_webonlyoldrecipeaaaaaaaaaaa", "")

	// A row written straight to the store, as the workspace's terms were
	// before every write went through the logs.
	ctx := t.Context()
	tb, err := s.wsStores.getTerms(ctx, "test")
	require.NoError(t, err)
	require.NoError(t, tb.(*sqlterms.PostgresStore).WithRecorder(nil).AddConcept(ctx, termtypes.Concept{ID: "c-berth", Domain: "harbour",
		Terms: []termtypes.Term{{Text: "berth", Locale: "en", Status: model.TermApproved}}}))
	key, _ := logKinds(t, s, "p-old")
	require.Empty(t, key, "an unbound project holds no log")

	require.NoError(t, s.openProjectLogs(ctx, cs))

	key, kinds := logKinds(t, s, "p-old")
	require.NoError(t, coreproj.ValidateID(string(key)))
	require.NotEmpty(t, key)
	assert.Equal(t, workspace.OpCreateProject, kinds[0], "the server's first segment opens the log")
	recipeKey, _ := logKinds(t, s, "prj_webonlyoldrecipeaaaaaaaaaaa")
	assert.Equal(t, workspace.ProjectKey("prj_webonlyoldrecipeaaaaaaaaaaa"), recipeKey,
		"a project created from a recipe's id keeps it, which its checkouts record under")

	assert.Empty(t, foldedTerms(t, s, "p-old"), "no admitted operation records the concept")
	assert.Empty(t, foldedTerms(t, s, "prj_webonlyoldrecipeaaaaaaaaaaa"))
	assert.Equal(t, []string{workspace.OpCreateProject}, kinds, "the server records only the log's first operation")
	stored, err := tb.Concepts(ctx)
	require.NoError(t, err)
	assert.Empty(t, stored, "the row no admitted operation accounts for is dropped")

	before, err := cs.ListContextObjects(ctx, "p-old", workspace.RemoteLogDir)
	require.NoError(t, err)
	require.NoError(t, s.openProjectLogs(ctx, cs))
	after, err := cs.ListContextObjects(ctx, "p-old", workspace.RemoteLogDir)
	require.NoError(t, err)
	assert.Equal(t, before, after, "a second pass writes nothing")
	again, _ := logKinds(t, s, "p-old")
	assert.Equal(t, key, again, "the key stays")
}
