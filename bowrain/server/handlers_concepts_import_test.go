package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/apierror"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
)

// importCSVAs posts csv to the CSV import route as who, naming updateOf as
// the import it updates when set, and returns the status and response.
func importCSVAs(t *testing.T, h *kgHarness, who, file, csv, updateOf string) (int, importConceptsResponse) {
	t.Helper()
	body, err := json.Marshal(ImportCSVRequest{CSVContent: csv, SourceLocale: "en", TargetLocale: "nb", Source: file, UpdateOf: updateOf})
	require.NoError(t, err)
	c, rec := h.req(http.MethodPost, "/", string(body), platauth.PermManageTerms)
	require.NoError(t, h.srv.HandleImportConceptsCSV(withActor(c, who)))
	var out importConceptsResponse
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	}
	return rec.Code, out
}

// Each import is one the server mints. Two people importing files with the
// same name are two imports, and the second changes nothing the first wrote;
// the first person updates their own import by naming it, chosen from the
// list of earlier imports.
func TestConceptImport_UpdatesOnlyTheImportItNames(t *testing.T) {
	h := newKGHarness(t)

	status, ann := importCSVAs(t, h, "ann", "terms.csv", "Save,Lagre\n", "")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, 1, ann.Created)
	require.NotEmpty(t, ann.Import)

	status, bob := importCSVAs(t, h, "bob", "terms.csv", "Save,Spare\n", "")
	require.Equal(t, http.StatusOK, status)
	assert.NotEqual(t, ann.Import, bob.Import, "the same file name is a different import")
	assert.Zero(t, bob.Imported)
	require.Len(t, bob.Conflicts, 1)
	assert.Equal(t, "Lagre", storedConcept(t, h.tb(t), "term:en:save").Terms[1].Text)

	c, rec := h.req(http.MethodGet, "/", "", platauth.PermManageTerms)
	require.NoError(t, h.srv.HandleListConceptImports(c))
	require.Equal(t, http.StatusOK, rec.Code)
	var imports []sqlterms.ImportRecord
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &imports))
	require.Len(t, imports, 2, "bob's import is listed though it wrote nothing")
	byID := map[string]sqlterms.ImportRecord{imports[0].ID: imports[0], imports[1].ID: imports[1]}
	assert.Equal(t, "ann", byID[ann.Import].CreatedBy)
	assert.Equal(t, "terms.csv", byID[ann.Import].Name)
	assert.Equal(t, "bob", byID[bob.Import].CreatedBy)

	status, update := importCSVAs(t, h, "carol", "terms.csv", "Save,Lagre data\n", ann.Import)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, 1, update.Updated)
	assert.Equal(t, ann.Import, update.Import)
	assert.Equal(t, "Lagre data", storedConcept(t, h.tb(t), "term:en:save").Terms[1].Text)
	r, ok, err := h.tb(t).(sqlterms.Store).GetImport(t.Context(), ann.Import)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "ann", r.CreatedBy, "the creator stays listed")
	assert.Equal(t, "carol", r.UpdatedBy)

	status, _ = importCSVAs(t, h, "bob", "terms.csv", "Save,Spare\n", "import-nobody-made")
	assert.Equal(t, http.StatusNotFound, status, "an update must name an import the workspace holds")
}

// An import that the database ends in the middle stores nothing, publishes no
// event, and the response says so. Without the fault, the same request imports
// the whole file, with one event for each concept, published once all of them are
// stored, and one entry in the feed.
func TestConceptImport_AllOrNothing(t *testing.T) {
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	cfg.DatabaseURL = pgtest.NewEmptyDatabase(t)
	srv := shutdownOnCleanup(t, NewServer(cfg))
	require.NoError(t, srv.StartupError())
	ctx := t.Context()
	ada := &platauth.User{ID: "ada", Email: "ada@fernwell.test", Name: "Ada"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, ada))
	ws := &platauth.Workspace{ID: "ws-fernwell", Name: "Fernwell", Slug: "fernwell", Plan: "team"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, ws))
	require.NoError(t, srv.AuthStore.AddMember(ctx, ws.ID, ada.ID, platauth.RoleOwner))
	require.NoError(t, srv.AuthStore.SeedDefaultRoleTemplates(ctx, ws.ID))
	token, err := platauth.GenerateToken(ada, cfg.JWTSecret, time.Hour)
	require.NoError(t, err)

	db := srv.wsStores.pgDB
	count := func(table string) int {
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n))
		return n
	}
	var mu sync.Mutex
	var events []platev.Event
	var stored []int
	sub := srv.EventBus.SubscribeAll(func(ev platev.Event) {
		if strings.HasPrefix(string(ev.Type), "concept.") {
			var concepts int
			assert.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tb_concepts`).Scan(&concepts))
			mu.Lock()
			defer mu.Unlock()
			events, stored = append(events, ev), append(stored, concepts)
		}
	})
	defer srv.EventBus.Unsubscribe(sub)

	const n = 40
	var csv strings.Builder
	for i := range n {
		fmt.Fprintf(&csv, "berth %d,kaiplass %d\n", i, i)
	}
	body, err := json.Marshal(ImportCSVRequest{CSVContent: csv.String(), SourceLocale: "en", TargetLocale: "nb", Source: "terms.csv"})
	require.NoError(t, err)
	send := func(want int, into any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/fernwell/concepts/import/csv", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, req)
		require.Equal(t, want, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), into))
	}

	// Terms are recorded in the logs of the projects, and there is none yet.
	var refused ErrorResponse
	send(http.StatusConflict, &refused)
	assert.Equal(t, "nothing was imported: "+termslog.ErrNoProject.Error(), refused.Error)

	proj := &platstore.Project{Name: "Harbour", WorkspaceID: ws.ID, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}, Properties: map[string]string{}}
	platstore.MintContextKey(proj)
	require.NoError(t, srv.ContentStore.CreateProject(ctx, proj))
	_, err = db.ExecContext(ctx, `CREATE FUNCTION reject_term() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.text = 'kaiplass 23' THEN RAISE EXCEPTION 'the disk is full'; END IF;
			RETURN NEW;
		END $$`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE TRIGGER reject_term BEFORE INSERT ON tb_terms FOR EACH ROW EXECUTE FUNCTION reject_term()`)
	require.NoError(t, err)
	logged := count("context_objects")
	var failed ErrorResponse
	send(http.StatusInternalServerError, &failed)
	assert.Equal(t, apierror.CodeNothingImported, failed.Code)
	assert.Contains(t, failed.Message, "nothing of the file was imported")
	assert.NotEmpty(t, failed.Reference)
	assert.NotContains(t, failed.Error+failed.Message+failed.Details, "disk", "the cause is logged, and not sent")
	for _, table := range []string{"tb_concepts", "tb_terms", "tb_imports"} {
		assert.Zero(t, count(table), table)
	}
	assert.Equal(t, logged, count("context_objects"), "no log has a part of the import")

	_, err = db.ExecContext(ctx, `DROP TRIGGER reject_term ON tb_terms`)
	require.NoError(t, err)
	var got importConceptsResponse
	send(http.StatusOK, &got)
	assert.Equal(t, n, got.Created)
	assert.Equal(t, 1, count("tb_imports"))
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(events) >= n
	}, 30*time.Second, 20*time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, events, n, "one event for each concept, and none for the import that failed")
	var shown []int
	for i, ev := range events {
		assert.Equal(t, n, stored[i], "every concept is stored when an event arrives")
		if total := platev.ParseContextChange(ev.Data).Counts.Total(); total > 0 {
			shown = append(shown, total)
		}
	}
	assert.Equal(t, []int{n}, shown, "one of them has the feed's entry, for the whole import")
}

// An import that is rejected is answered as any other write of the terms, and the
// error says that nothing was imported.
func TestImportFailed(t *testing.T) {
	for name, tt := range map[string]struct {
		err    error
		status int
		want   ErrorResponse
	}{
		"an update of no import": {sqlterms.ErrImportNotFound, http.StatusNotFound,
			ErrorResponse{Error: "update_of matches no import in this workspace"}},
		"a concept that reaches no log": {&termslog.UnreachedError{Concept: "c-web"}, http.StatusConflict,
			ErrorResponse{Error: "nothing was imported: concept c-web is limited to projects that have no log to record it in"}},
		"a person who may not write there": {&contextop.AdmitError{Reason: contextop.RefusedNoWrite}, http.StatusForbidden,
			ErrorResponse{Error: "nothing was imported: the principal may not write to the project's context", Code: contextNoWriteCode}},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), rec)
			require.NoError(t, importFailed(c, fmt.Errorf("%w: %w", sqlterms.ErrNothingImported, tt.err)))
			assert.Equal(t, tt.status, rec.Code)
			var got ErrorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			got.Reference = ""
			assert.Equal(t, tt.want, got)
		})
	}
}
