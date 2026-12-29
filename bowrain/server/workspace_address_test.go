package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	fwmemory "github.com/neokapi/neokapi/memory"
)

// addressEnv is two servers on one database, as in production.
type addressEnv struct {
	one, two *Server
	db       *storage.PgDB
	secret   string
	ada      string // the token of Ada, who makes the workspaces
}

func newAddressEnv(t *testing.T) *addressEnv {
	t.Helper()
	cfg := DefaultConfig()
	cfg.JWTSecret = "test-secret"
	cfg.DatabaseURL = pgtest.NewEmptyDatabase(t)
	env := &addressEnv{secret: cfg.JWTSecret}
	for _, srv := range []**Server{&env.one, &env.two} {
		*srv = shutdownOnCleanup(t, NewServer(cfg))
		require.NoError(t, (*srv).StartupError())
	}
	env.db = env.one.wsStores.pgDB
	env.ada = env.person(t, "ada")
	return env
}

// person adds a member of the server and returns their token.
func (e *addressEnv) person(t *testing.T, name string) string {
	t.Helper()
	u := &platauth.User{ID: name, Email: name + "@fernwell.test", Name: name}
	require.NoError(t, e.one.AuthStore.CreateUser(t.Context(), u))
	token, err := platauth.GenerateToken(u, e.secret, time.Hour)
	require.NoError(t, err)
	return token
}

// workspace makes a workspace with one project at slug and returns its id.
func (e *addressEnv) workspace(t *testing.T, token, slug string) string {
	t.Helper()
	code, body := postJSON(t, e.one.GetEcho(), token, "/api/v1/workspaces", fmt.Sprintf(`{"name":"Fernwell","slug":%q}`, slug))
	require.Equal(t, http.StatusCreated, code, "%v", body)
	code, answer := e.call(t, e.one, token, http.MethodPost, slug+"/projects", `{"name":"Help","default_source_language":"en","target_languages":["nb"]}`)
	require.Equal(t, http.StatusCreated, code, answer)
	return body["id"].(string)
}

// term adds a term to the workspace at slug.
func (e *addressEnv) term(t *testing.T, token, slug, text string) {
	t.Helper()
	code, body := e.call(t, e.one, token, http.MethodPost, slug+"/concepts",
		fmt.Sprintf(`{"terms":[{"text":%q,"locale":"en","status":"approved"}]}`, text))
	require.Equal(t, http.StatusCreated, code, body)
}

func (e *addressEnv) call(t *testing.T, srv *Server, token, method, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.GetEcho().ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// move changes the address of a workspace.
func (e *addressEnv) move(t *testing.T, token, from, to string) (int, string) {
	t.Helper()
	return e.call(t, e.one, token, http.MethodPatch, from, fmt.Sprintf(`{"slug":%q}`, to))
}

// A workspace that changes its address has everything it had: its terms,
// content memory, usage, limit, email choices, digest, feed and links.
// Every server sees it at once, and no answer shows what the rows are stored
// under.
func TestAWorkspaceKeepsWhatItHasWhenItsAddressChanges(t *testing.T) {
	e := newAddressEnv(t)
	ctx := t.Context()
	id := e.workspace(t, e.ada, "fernwell")
	_, err := e.db.ExecContext(ctx, `INSERT INTO projects (id, name, workspace_id) VALUES ('help', 'Help', $1)`, id)
	require.NoError(t, err)
	_, err = e.db.ExecContext(ctx, `INSERT INTO ai_quotas (workspace_slug, monthly_limit) VALUES ('fernwell', 5000)`)
	require.NoError(t, err)

	e.term(t, e.ada, "fernwell", "Sign in")
	tm, err := e.one.wsStores.getMemory(ctx, "fernwell")
	require.NoError(t, err)
	require.NoError(t, tm.Add(ctx, fwmemory.Entry{ID: "e-1", HintSrcLang: "en", Variants: map[model.LocaleID][]model.Run{
		"en": {{Text: &model.TextRun{Text: "Sign in"}}}, "nb": {{Text: &model.TextRun{Text: "Logg inn"}}},
	}}))
	require.NoError(t, e.one.QuotaStore.RecordUsage(ctx, jobs.AIUsageRecord{WorkspaceID: id, ProjectID: "help", Model: "m", TotalTokens: 1200}))
	for name, blocks := range map[string]int{"fernwell": 41, id: 42} { // an older row is filed under the address
		require.NoError(t, e.one.ActivityStore.Create(ctx, &bstore.Activity{WorkspaceID: name, ProjectID: "help", ActorID: "ada", Type: bstore.ActivityItemPushed, Kind: bstore.FeedKindPush, Counts: map[string]int{"blocks": blocks}}))
	}
	_, err = bstore.NewNotificationStore(e.db.DB).Create(ctx, &bstore.Notification{UserID: "ada", Title: "A question", LinkURL: "/fernwell/review?item=1"})
	require.NoError(t, err)
	job := &jobs.TranslationJob{ID: "waiting", WorkspaceID: id, WorkspaceSlug: "fernwell", ProjectID: "help", ItemName: "billing.md", TargetLocale: "nb", Status: jobs.StatusQueued}
	require.NoError(t, e.one.JobStore.CreateJob(ctx, job))
	code, body := e.call(t, e.one, e.ada, http.MethodPut, "fernwell/notification-preferences", `{"preferences":[{"category":"task","channels":{"email":false}}]}`)
	require.Equal(t, http.StatusOK, code, body)
	code, body = e.call(t, e.one, e.ada, http.MethodPut, "fernwell/digest-settings", `{"frequency":"weekly","timezone":"UTC"}`)
	require.Equal(t, http.StatusOK, code, body)

	look := func(t *testing.T, address string) {
		t.Helper()
		for name, srv := range map[string]*Server{"one": e.one, "two": e.two} {
			for path, want := range map[string]string{
				"/feed":                     `"blocks":41`,
				"/digest-settings":          `"weekly"`,
				"/notification-preferences": `"email":false`,
				"/notifications":            `"/` + address + `/review?item=1"`,
				"/ai-usage":                 `"used_tokens":1200`,
				"/concepts":                 `Sign in`,
				"/jobs":                     `"waiting"`,
				"/jobs/waiting":             `"waiting"`,
				"/translation-memory/count": `1`,
			} {
				code, body := e.call(t, srv, e.ada, http.MethodGet, address+path, "")
				assert.Equal(t, http.StatusOK, code, "%s %s: %s", name, path, body)
				assert.Contains(t, body, want, "%s %s", name, path)
				if address != "fernwell" {
					assert.NotContains(t, strings.ReplaceAll(body, "@fernwell.test", ""), "fernwell", "%s %s", name, path)
				}
			}
			remaining, err := srv.QuotaStore.CheckQuota(ctx, id)
			require.NoError(t, err)
			assert.EqualValues(t, 3800, remaining, "its own limit, and what it has used of it")
			held, err := srv.wsStores.memoryOf(ctx, job.WorkspaceID)
			require.NoError(t, err)
			n, err := held.Count(ctx)
			require.NoError(t, err)
			assert.Equal(t, 1, n, "a job that began under the first address finds the same store")
		}
	}
	look(t, "fernwell")

	at := "fernwell"
	for _, next := range []string{"harbour", "quayside", "fernwell", "harbour"} {
		t.Run(at+" to "+next, func(t *testing.T) {
			code, body := e.move(t, e.ada, at, next)
			require.Equal(t, http.StatusOK, code, body)
			var w map[string]any
			require.NoError(t, json.Unmarshal([]byte(body), &w))
			assert.Equal(t, next, w["slug"])
			assert.NotContains(t, w, "store_key")
			look(t, next)
			code, _ = e.call(t, e.two, e.ada, http.MethodGet, at+"/concepts", "")
			assert.Equal(t, http.StatusNotFound, code, "the former address opens nothing")
		})
		at = next
	}
}

// A new workspace has none of the rows of the one that had its address before:
// one that moved away, or one that was deleted.
func TestANewWorkspaceStartsEmpty(t *testing.T) {
	e := newAddressEnv(t)
	ctx := t.Context()
	nils := e.person(t, "nils")
	terms := func(token, slug string) string {
		t.Helper()
		code, body := e.call(t, e.two, token, http.MethodGet, slug+"/concepts", "")
		require.Equal(t, http.StatusOK, code, body)
		return body
	}
	e.workspace(t, e.ada, "fernwell")
	e.term(t, e.ada, "fernwell", "berth")
	code, body := e.move(t, e.ada, "fernwell", "harbour")
	require.Equal(t, http.StatusOK, code, body)

	code, _ = e.call(t, e.one, nils, http.MethodPost, "workspaces", `{"name":"New","slug":"fernwell"}`)
	assert.Equal(t, http.StatusConflict, code, "the address stays reserved for a while")
	_, err := e.db.ExecContext(ctx, `UPDATE workspace_slug_reservations SET reserved_until = NOW() - interval '1 minute'`)
	require.NoError(t, err)
	e.workspace(t, nils, "fernwell")
	assert.NotContains(t, terms(nils, "fernwell"), "berth")
	e.term(t, nils, "fernwell", "gangway")
	assert.Contains(t, terms(nils, "fernwell"), "gangway")
	assert.Contains(t, terms(e.ada, "harbour"), "berth")
	assert.NotContains(t, terms(e.ada, "harbour"), "gangway")

	gone := e.workspace(t, e.ada, "quayside")
	e.term(t, e.ada, "quayside", "mooring")
	require.NoError(t, e.one.AuthStore.DeleteWorkspace(ctx, gone, "ada"))
	e.workspace(t, nils, "quayside")
	assert.NotContains(t, terms(nils, "quayside"), "mooring")
}

// An address another workspace has, or has reserved, or is known by, answers
// 409, and one nobody can have answers 400. Nothing of the request is saved.
func TestAnAddressAWorkspaceCannotHave(t *testing.T) {
	e := newAddressEnv(t)
	nils := e.person(t, "nils")
	e.workspace(t, e.ada, "harbour")
	e.workspace(t, e.ada, "moved")
	code, body := e.move(t, e.ada, "moved", "moved-on")
	require.Equal(t, http.StatusOK, code, body)
	require.NoError(t, e.one.AuthStore.CreateWorkspace(t.Context(), &platauth.Workspace{ID: "k3v9x2mq", Name: "Globex", Slug: "globex"}))
	e.workspace(t, nils, "fernwell")

	for slug, want := range map[string]int{
		"harbour": http.StatusConflict, "moved": http.StatusConflict, "k3v9x2mq": http.StatusConflict,
		"settings": http.StatusBadRequest, "Two Words": http.StatusBadRequest,
	} {
		t.Run(slug, func(t *testing.T) {
			code, body := e.call(t, e.one, nils, http.MethodPatch, "fernwell", fmt.Sprintf(`{"name":"Changed","slug":%q}`, slug))
			assert.Equal(t, want, code, body)
			if want == http.StatusConflict {
				assert.Contains(t, body, `is not available. Choose another name for the address of the workspace`)
			}
			w, err := e.one.AuthStore.GetWorkspaceBySlug(t.Context(), "fernwell")
			require.NoError(t, err)
			assert.Equal(t, "Fernwell", w.Name)

			code, body = e.call(t, e.one, nils, http.MethodPost, "workspaces", fmt.Sprintf(`{"name":"New","slug":%q}`, slug))
			assert.Equal(t, want, code, body)
		})
	}
}

// A workspace that takes an address and a new one that asks for it at the same
// moment: one has it, and the other is answered 409. The same holds for the
// address a workspace gives up.
func TestAnAddressGoesToOneOfTwo(t *testing.T) {
	e := newAddressEnv(t)
	nils := e.person(t, "nils")
	at := "berth"
	e.workspace(t, e.ada, at)
	for i := range 12 {
		next, asked := fmt.Sprintf("berth-%d", i), at
		if i%2 == 0 {
			asked = next
		}
		var moved, made int
		var start, done sync.WaitGroup
		start.Add(1)
		done.Go(func() {
			start.Wait()
			moved, _ = e.call(t, e.one, e.ada, http.MethodPatch, at, fmt.Sprintf(`{"slug":%q}`, next))
		})
		done.Go(func() {
			start.Wait()
			made, _ = e.call(t, e.two, nils, http.MethodPost, "workspaces", fmt.Sprintf(`{"name":"New","slug":%q}`, asked))
		})
		start.Done()
		done.Wait()
		if asked == at {
			assert.Equal(t, http.StatusOK, moved)
			assert.Equal(t, http.StatusConflict, made, "the address is reserved from the moment it is given up")
			at = next
			continue
		}
		assert.ElementsMatch(t, []int{http.StatusConflict, map[bool]int{true: http.StatusOK, false: http.StatusCreated}[moved == http.StatusOK]}, []int{moved, made})
		if moved == http.StatusOK {
			at = next
		}
	}
}

// A workspace may look up and take back the address it had, and nobody else.
func TestAWorkspaceTakesItsAddressBack(t *testing.T) {
	e := newAddressEnv(t)
	e.workspace(t, e.ada, "fernwell")
	for _, move := range [][2]string{{"fernwell", "harbour"}, {"harbour", "quayside"}, {"quayside", "fernwell"}, {"fernwell", "quayside"}} {
		code, body := e.move(t, e.ada, move[0], move[1])
		require.Equal(t, http.StatusOK, code, body)
	}
	held, err := e.one.AuthStore.ListSlugReservations(t.Context())
	require.NoError(t, err)
	var slugs []string
	for _, r := range held {
		slugs = append(slugs, r.Slug)
		assert.WithinDuration(t, time.Now().Add(auth.SlugReservationWindow), r.ReservedUntil, time.Minute)
	}
	assert.ElementsMatch(t, []string{"fernwell", "harbour"}, slugs, "the address it has now is not reserved")
}

// A member of a workspace that has moved, and a token of it, read its present
// address at the old one. Anybody else reads there what an address that nobody
// ever had answers.
func TestAnOldAddressTellsAMemberWhereTheWorkspaceIs(t *testing.T) {
	e := newAddressEnv(t)
	id := e.workspace(t, e.ada, "fernwell")
	stranger := e.person(t, "nils")
	other := e.workspace(t, stranger, "quayside")
	token := func(user, workspaceID string) string {
		_, plain, err := e.one.Services.Auth.CreateAPIToken(t.Context(), service.APITokenSpec{
			UserID: user, WorkspaceID: workspaceID, Name: "pipeline", ScopesJSON: `["read"]`,
		})
		require.NoError(t, err)
		return plain
	}
	require.NoError(t, e.one.AuthStore.AddMember(t.Context(), other, "ada", platauth.RoleMember))
	code, body := e.move(t, e.ada, "fernwell", "harbour")
	require.Equal(t, http.StatusOK, code, body)

	for name, caller := range map[string]string{"member": e.ada, "token": token("ada", id)} {
		code, body := e.call(t, e.two, caller, http.MethodGet, "fernwell/projects", "")
		assert.Equal(t, http.StatusNotFound, code, name)
		var answer map[string]any
		require.NoError(t, json.Unmarshal([]byte(body), &answer), name)
		assert.Equal(t, "workspace_moved", answer["error"], name)
		assert.Equal(t, "harbour", answer["address"], name)
		assert.Contains(t, answer["message"], "server.url of kapi.yaml", name)
	}

	for name, caller := range map[string]string{
		"another person": stranger,
		"a token for another workspace of the member": token("ada", other),
		"nobody": "",
	} {
		wantCode, want := e.call(t, e.two, caller, http.MethodGet, "never-used/projects", "")
		code, body := e.call(t, e.two, caller, http.MethodGet, "fernwell/projects", "")
		assert.Equal(t, wantCode, code, name)
		assert.Equal(t, want, body, name)
	}

	code, _ = e.call(t, e.two, e.ada, http.MethodPatch, "fernwell", `{"name":"Changed"}`)
	assert.Equal(t, http.StatusNotFound, code)
	_, body = e.call(t, e.two, e.ada, http.MethodGet, "harbour", "")
	assert.NotContains(t, body, "Changed", "the old address takes no write")
}

// Every table that names a workspace by its key is asked whether an address
// still has rows.
func TestRowsUnderAnAddress(t *testing.T) {
	db := pgtest.NewTestDB(t)
	tables := map[string]string{
		"activities":               "workspace_id",
		"ai_quotas":                "workspace_slug",
		"ai_usage":                 "workspace_slug",
		"digest_settings":          "workspace_id",
		"digest_state":             "workspace_id",
		"memory_entry_decisions":   "workspace_id",
		"notification_preferences": "workspace_id",
		"tb_concepts":              "workspace_id",
		"tb_imports":               "workspace_id",
		"tm_entries":               "workspace_id",
		"tm_import_sessions":       "workspace_id",
	}
	require.Equal(t, len(tables), strings.Count(rowsUnderAddress, "EXISTS"), "a table of the query is missing here")
	for table, column := range tables {
		t.Run(table, func(t *testing.T) {
			slug := strings.ReplaceAll(table, "_", "-")
			found, err := hasRowsUnderAddress(t.Context(), db, slug)
			require.NoError(t, err)
			assert.False(t, found)
			fileRow(t, db, table, column, slug)
			found, err = hasRowsUnderAddress(t.Context(), db, slug)
			require.NoError(t, err)
			assert.True(t, found)
		})
	}
}

// fileRow adds a row to table with slug in column, and any value in the other
// columns that need one.
func fileRow(t *testing.T, db *storage.PgDB, table, column, slug string) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(),
		`SELECT column_name, data_type FROM information_schema.columns
		 WHERE table_schema = current_schema() AND table_name = $1
		   AND is_nullable = 'NO' AND column_default IS NULL AND is_identity = 'NO' AND column_name <> $2`, table, column)
	require.NoError(t, err)
	defer rows.Close()
	columns, values := []string{column}, []string{"$1"}
	for rows.Next() {
		var name, kind string
		require.NoError(t, rows.Scan(&name, &kind))
		value, ok := map[string]string{
			"text": "'x'", "integer": "1", "bigint": "1", "boolean": "false",
			"jsonb": "'{}'", "timestamp with time zone": "now()",
		}[kind]
		require.True(t, ok, "no value for %s.%s of type %s", table, name, kind)
		columns, values = append(columns, name), append(values, value)
	}
	require.NoError(t, rows.Err())
	_, err = db.ExecContext(t.Context(), fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		table, strings.Join(columns, ", "), strings.Join(values, ", ")), slug)
	require.NoError(t, err)
}
