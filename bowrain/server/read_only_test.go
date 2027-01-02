package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/apierror"
	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	"github.com/neokapi/neokapi/bowrain/storage"
)

// withStripe gives the server a key of a Stripe account that is in memory, with the
// prices. Payment stays closed.
func withStripe(t *testing.T) func(*Config) {
	t.Helper()
	account := stripetest.New()
	t.Cleanup(account.Close)
	addPrices(account)
	return func(cfg *Config) {
		cfg.StripeSecretKey, cfg.StripeWebhookSecret = "sk_test_1", stripeTestSecret
		cfg.StripeOptions = []billing.StripeOption{billing.WithStripeAPI(account.URL)}
	}
}

// openPayment opens payment, as a person does it in ctrl. The server needs withStripe.
func (s signUps) openPayment(t *testing.T) {
	t.Helper()
	_, _, err := s.billingStore().OpenPayment(t.Context(), "admin@bowrain.test", s.trial(), time.Now())
	require.NoError(t, err)
	require.NoError(t, s.PlatformConfig.Refresh(t.Context()))
	require.True(t, s.paymentOpen())
}

func (s signUps) billingStore() *billing.PgBillingStore {
	return s.BillingStore.(*billing.PgBillingStore)
}

// endTrials moves the clock of the trials to a day on which each one is over.
func (s signUps) endTrials(t *testing.T) {
	t.Helper()
	_, err := s.billingStore().ExpireTrials(t.Context(), time.Now().AddDate(0, 0, 15), 100)
	require.NoError(t, err)
}

// subscribe gives a workspace a paid plan, as the webhook of Stripe does it.
func (s signUps) subscribe(t *testing.T, workspaceID string) {
	t.Helper()
	sub, err := s.BillingStore.GetSubscription(t.Context(), workspaceID)
	require.NoError(t, err)
	sub.Plan, sub.Status, sub.StripeSubscriptionID = billing.PlanTeam, "active", "sub_1"
	require.NoError(t, s.BillingStore.UpsertSubscription(t.Context(), sub))
	require.NoError(t, s.planSyncer().SyncWorkspacePlan(t.Context(), workspaceID, "team", ""))
}

// readOnlyWorkspace is a workspace with content on a server that sells its plans.
type readOnlyWorkspace struct {
	signUps
	token, id, project string
	// params are parts of a route, each with the value for its last parameter.
	params      [][2]string
	contentType string
	sent        int
}

// newReadOnlyWorkspace returns a workspace whose trial has ended.
func newReadOnlyWorkspace(t *testing.T) *readOnlyWorkspace {
	t.Helper()
	w := newWorkspaceInTrial(t)
	w.endTrials(t)
	return w
}

// newWorkspaceInTrial returns a workspace whose trial still runs. Nothing changes its
// project by itself.
func newWorkspaceInTrial(t *testing.T) *readOnlyWorkspace {
	t.Helper()
	s := newSignUps(t, withStripe(t))
	w := &readOnlyWorkspace{signUps: s, token: s.person(t, "kari")}
	w.id = s.onboard(t, w.token, "fernwell")["id"].(string)

	project := w.must(t, http.MethodPost, "/projects", `{"name":"Manual","default_source_language":"en","target_languages":["nb"]}`)
	w.project = project["id"].(string)
	w.must(t, http.MethodPut, "/"+w.project, `{"target_languages":["nb"],"converge_policy":"manual"}`)
	body, contentType := multipartFiles(t, map[string]string{"guide.md": "# The pump\n\nClose the valve first.\n"})
	w.contentType = contentType
	w.must(t, http.MethodPost, "/"+w.project+"/items/main", body.String())
	w.contentType = "application/json"
	var blocks []struct {
		ID string `json:"id"`
	}
	rec := w.send(t, http.MethodGet, "/"+w.project+"/blocks/main?item=guide.md", "")
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &blocks), rec.Body.String())
	require.NotEmpty(t, blocks)
	concept := w.must(t, http.MethodPost, "/concepts", `{"terms":[{"text":"valve","locale":"en"}]}`)
	voice := w.must(t, http.MethodPost, "/voice-profiles", `{"name":"Manuals"}`)
	collection := w.must(t, http.MethodPost, "/"+w.project+"/collections/main", `{"name":"Service"}`)
	w.must(t, http.MethodPost, "/"+w.project+"/tags", `{"name":"v1"}`)

	// The first name of a parameter whose value depends on the route comes first.
	w.params = [][2]string{
		{"/concepts/:cid", concept["id"].(string)},
		{"/collections/:ref/:cid", collection["id"].(string)},
		{"/voice-profiles/:id", voice["id"].(string)},
		{"/:bid", blocks[0].ID},
		{"/:tag", "v1"},
		{"/:ws/:id", w.project},
		{"/projects/:id", w.project},
		{"/:project", w.project},
		{"/:ws", "fernwell"},
		{"/:ref", "main"},
		{"/:stream", "main"},
		{"/*", "none"},
	}

	w.openPayment(t)
	return w
}

// send sends a request as the owner of the workspace. The path is the one after the
// address of the workspace, or a full one.
func (w *readOnlyWorkspace) send(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	if !strings.HasPrefix(path, "/api/") {
		path = "/api/v1/fernwell" + path
	}
	// A route that stays open, such as a stream of events, ends with the context.
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", cmp.Or(w.contentType, "application/json"))
	req.Header.Set("Authorization", "Bearer "+w.token)
	// The rate limits count by address.
	w.sent++
	req.RemoteAddr = fmt.Sprintf("203.0.%d.%d:1", w.sent/250, w.sent%250+1)
	rec := httptest.NewRecorder()
	w.GetEcho().ServeHTTP(rec, req)
	return rec
}

func (w *readOnlyWorkspace) must(t *testing.T, method, path, body string) map[string]any {
	t.Helper()
	rec := w.send(t, method, path, body)
	require.Less(t, rec.Code, 300, "%s %s: %s", method, path, rec.Body.String())
	out := map[string]any{}
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return out
}

// path is the path of a route with the values of the workspace.
func (w *readOnlyWorkspace) path(route string) string {
	parts := strings.Split(route, "/")
	for i, part := range parts {
		if !strings.HasPrefix(part, ":") && part != "*" {
			continue
		}
		before := strings.Join(strings.Split(route, "/")[:i+1], "/")
		parts[i] = "none"
		for _, p := range w.params {
			if strings.HasSuffix(before, p[0]) {
				parts[i] = p[1]
				break
			}
		}
	}
	return strings.Join(parts, "/")
}

// rejected reports whether an answer is the rejection of a read-only workspace, and
// checks what the person reads.
func rejected(t *testing.T, route string, rec *httptest.ResponseRecorder) bool {
	t.Helper()
	var body map[string]any
	if json.Unmarshal(rec.Body.Bytes(), &body) != nil || body["code"] != apierror.CodeWorkspaceReadOnly {
		return false
	}
	assert.Equal(t, http.StatusForbidden, rec.Code, route)
	assert.Equal(t, "trial_ended", body["reason"], route)
	assert.Equal(t, "The trial of this workspace has ended. The owner can subscribe under Settings, Billing. You can still read and export everything.", body["message"], route)
	assert.Equal(t, body["message"], body["error"], "%s: the released phone app shows this field", route)
	return true
}

// withoutWorkspace are the routes that change something outside a workspace. Each
// one that can reach a workspace has a check of its own.
var withoutWorkspace = map[string]string{
	"POST /api/v1/auth/callback":                    "sign-in",
	"POST /api/v1/auth/backchannel-logout":          "sign-in",
	"POST /api/v1/auth/desktop/token":               "sign-in",
	"POST /api/v1/auth/device/poll":                 "sign-in",
	"POST /api/v1/auth/device/start":                "sign-in",
	"POST /api/v1/auth/device/verify":               "sign-in",
	"POST /api/v1/auth/refresh":                     "sign-in",
	"POST /api/v1/auth/signin/email":                "sign-in",
	"POST /api/v1/auth/signin/code":                 "sign-in",
	"POST /api/v1/auth/signin/passkey/start":        "sign-in",
	"POST /api/v1/auth/signin/passkey/finish":       "sign-in",
	"POST /api/v1/auth/logout":                      "sign-in",
	"POST /api/v1/auth/token/exchange":              "sign-in",
	"PATCH /api/v1/auth/me":                         "the account",
	"POST /api/v1/auth/me/email":                    "the account",
	"DELETE /api/v1/auth/me/email":                  "the account",
	"POST /api/v1/auth/me/email/code":               "the account",
	"POST /api/v1/auth/email/confirm":               "the account",
	"POST /api/v1/auth/me/github":                   "the account",
	"DELETE /api/v1/auth/me/github":                 "the account",
	"POST /api/v1/auth/me/onboarding":               "the account, and its first workspace",
	"POST /api/v1/auth/me/terms":                    "the account",
	"POST /api/v1/auth/me/usage-data/ask":           "the account",
	"PUT /api/v1/auth/me/usage-data":                "the account",
	"POST /api/v1/account/passkeys/register/start":  "the account",
	"POST /api/v1/account/passkeys/register/finish": "the account",
	"DELETE /api/v1/account/passkeys/:id":           "the account",
	"POST /api/v1/account/deletion":                 "the account, also with a read-only workspace (TestReadOnly_DeleteAccount)",
	"POST /api/v1/workspaces":                       "a new workspace",
	"POST /api/v1/join/:code":                       "HandleAcceptInvite has the check (TestReadOnly_Join)",
	"POST /api/v1/projects/claim":                   "HandleClaimProject has the check (TestReadOnly_Claim)",
	"POST /api/v1/projects/anonymous":               "a project of no workspace",
	"POST /api/webhooks/stripe":                     "a subscription ends the read-only state",
	"POST /api/webhooks/stripe/sandbox":             "a subscription ends the read-only state",
	"POST /api/webhooks/forge/:configID":            "does nothing for a read-only workspace (TestReadOnly_ForgeWebhook)",
	"POST /api/webhooks/github-app":                 "does nothing for a read-only workspace (TestReadOnly_ForgeWebhook)",
	"/mcp/*":                                        "each call has the check (TestReadOnly_AgentTools)",
}

// staysOpen are the GET routes with a connection that stays open. Nothing that
// comes in on one of them changes the workspace.
var staysOpen = map[string]string{
	"GET /:ws/events": "sends events",
	"GET /:ws/:id/convergence/runs/:runID/events":      "sends the events of a run",
	"GET /projects/:id/convergence/runs/:runID/events": "sends the events of a run",
	"GET /:ws/:id/automations/runs/:runId/events":      "sends the events of an automation",
	"GET /:ws/:id/collab/:ref":                         "sends and receives who has the document open and where, and stores nothing",
}

// Every route is read-only by default. A route that changes something is rejected in
// a read-only workspace, unless it is on one of the lists in read_only.go.
func TestReadOnly_EveryRoute(t *testing.T) {
	w := newReadOnlyWorkspace(t)

	routed := map[string]bool{}
	var reads, writes, open []string
	for _, r := range w.GetEcho().Router().Routes() {
		if r.Method == "echo_route_not_found" {
			continue
		}
		key := r.Method + " " + r.Path
		short := r.Method + " " + strings.TrimPrefix(r.Path, apiPrefix)
		routed[key], routed[short], routed[r.Path] = true, true, true
		switch {
		case !strings.HasPrefix(r.Path, apiPrefix+"/:ws") && !strings.HasPrefix(r.Path, apiPrefix+"/projects/:id"):
			if r.Method != http.MethodGet && withoutWorkspace[key] == "" && withoutWorkspace[r.Path] == "" {
				t.Errorf("%s changes something outside a workspace: put it on the list withoutWorkspace with the reason", key)
			}
		case r.Method == http.MethodGet:
			reads = append(reads, r.Path)
		case opensInReadOnly(short, noQuery):
			open = append(open, r.Method+" "+r.Path)
		default:
			writes = append(writes, r.Method+" "+r.Path)
		}
	}
	for _, list := range []map[string]string{readsWithPost, writesInReadOnly, getsWithAI, withoutWorkspace, staysOpen} {
		for _, key := range slices.Sorted(maps.Keys(list)) {
			assert.True(t, routed[key], "%s is on a list, and the server has no such route", key)
		}
	}
	require.Greater(t, len(writes), 100)
	require.Greater(t, len(reads), 100)

	// The timed sweep of the review decks writes its own time. A sweep now means that
	// none is due while the test runs.
	w.deckSorter.sweepContained(time.Time{})
	before := w.settle(t)
	for _, route := range writes {
		method, path, _ := strings.Cut(route, " ")
		rec := w.send(t, method, w.path(path), `{}`)
		assert.True(t, rejected(t, route, rec), "%s changes a read-only workspace: %d %s", route, rec.Code, rec.Body.String())
	}
	for _, path := range reads {
		short := strings.TrimPrefix(path, apiPrefix)
		target := w.path(path)
		if staysOpen["GET "+short] != "" {
			continue
		}
		rec := w.send(t, http.MethodGet, target, "")
		assert.False(t, rejected(t, "GET "+path, rec), "GET %s is not served in a read-only workspace", path)
		assert.NotEqual(t, http.StatusInternalServerError, rec.Code, "GET %s: %s", path, rec.Body.String())
		if param := getsWithAI["GET "+short]; param != "" {
			rec := w.send(t, http.MethodGet, target+"?"+param+"=true", "")
			assert.True(t, rejected(t, "GET "+path, rec), "GET %s starts AI work", path)
		}
	}
	for _, table := range slices.Sorted(maps.Keys(computed)) {
		assert.NotEmpty(t, before[table], "%s is on a list, and the database has no such table", table)
		delete(before, table)
	}
	after := w.settle(t)
	for _, table := range slices.Sorted(maps.Keys(before)) {
		assert.Equal(t, before[table], after[table], "a GET has changed the rows of %s", table)
	}

	// The workspace is deleted last.
	slices.Sort(open)
	open = append(slices.DeleteFunc(open, func(r string) bool { return r == "DELETE /api/v1/:ws" }), "DELETE /api/v1/:ws")
	for _, route := range open {
		method, path, _ := strings.Cut(route, " ")
		rec := w.send(t, method, w.path(path), `{}`)
		assert.False(t, rejected(t, route, rec), "%s is on a list of read_only.go", route)
	}
}

// computed are the tables with an answer that the server computed from the content
// when somebody read it, and that it can compute again.
var computed = map[string]string{
	"review_plan_snapshots": "the review plan of a project",
}

// settle stops the server, returns a hash of the rows of every table, and starts a
// server on the same database. A server that has stopped has stored everything that
// follows from its requests, such as the audit log.
func (w *readOnlyWorkspace) settle(t *testing.T) map[string]string {
	t.Helper()
	require.NoError(t, w.Shutdown(t.Context()))
	db, err := storage.OpenPostgres(w.Config.DatabaseURL)
	require.NoError(t, err)
	defer db.Close()
	defer func() { w.signUps = w.restart(t) }()

	rows, err := db.QueryContext(t.Context(), `SELECT tablename FROM pg_tables WHERE schemaname = current_schema()`)
	require.NoError(t, err)
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		tables = append(tables, name)
	}
	require.NoError(t, rows.Err())
	out := map[string]string{}
	for _, name := range tables {
		var sum string
		require.NoError(t, db.QueryRowContext(t.Context(),
			`SELECT count(*) || ' ' || COALESCE(md5(string_agg(t::text, '|' ORDER BY t::text)), '') FROM "`+name+`" t`).Scan(&sum), name)
		out[name] = sum
	}
	return out
}
