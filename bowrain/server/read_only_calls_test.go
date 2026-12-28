package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/neokapi/neokapi/bowrain/apierror"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/observe"
	pb "github.com/neokapi/neokapi/bowrain/proto/v1"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
)

const trialEnded = "The trial of this workspace has ended. The owner can subscribe under Settings, Billing. You can still read and export everything."

// The list of stopped drafting offers an action only where the server accepts it.
func TestReadOnly_StoppedDraftingOffersNoAction(t *testing.T) {
	w := newWorkspaceInTrial(t)
	ctx := t.Context()
	project, err := w.ContentStore.GetProject(ctx, w.project)
	require.NoError(t, err)
	project.ConvergePolicy = ""
	require.NoError(t, w.ContentStore.UpdateProject(ctx, project))
	hold := func(stream, locale, reason string) {
		require.NoError(t, w.ConvergenceRunStore.HoldWork(ctx, w.project, stream, locale, []string{"guide.md"}, reason))
	}
	hold("main", "", StallFirstImport)
	hold("source", "nb", convergence.StallSourceNotReady)
	for range bstore.MaxDraftAttempts {
		_, err := w.ConvergenceRunStore.RecordDraftAttempt(ctx, w.project, "person", "guide.md", "nb", 0, true)
		require.NoError(t, err)
	}
	for _, open := range []bool{true, false} {
		if !open {
			w.endTrials(t)
		}
		for stream, action := range map[string]string{
			"main": "may_translate", "source": "may_approve", "person": "may_try_again",
		} {
			stopped := w.must(t, http.MethodGet, "/drafting?project_id="+w.project+"&stream="+stream, "")["stopped"].([]any)
			if assert.Len(t, stopped, 1, stream) {
				assert.Equal(t, open, stopped[0].(map[string]any)[action] == true, "%s, open: %v", action, open)
			}
		}
	}
}

// Payment that is closed keeps each workspace open, whatever the date is. A paid plan
// opens a workspace, and the end of that plan makes it read-only again.
func TestReadOnly_FollowsPaymentAndThePlan(t *testing.T) {
	w := newReadOnlyWorkspace(t)
	assertOpen := func(open bool, reason string) {
		t.Helper()
		rec := w.send(t, http.MethodPost, "/concepts", `{"terms":[{"text":"pump","locale":"en"}]}`)
		waiting, _ := w.must(t, http.MethodGet, "/api/v1/auth/me/review", "")["read_only"].([]any)
		if open {
			assert.Equal(t, []any{}, waiting)
			assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
			assert.Nil(t, w.must(t, http.MethodGet, "/permissions", "")["read_only"])
			assert.Nil(t, w.must(t, http.MethodGet, "/billing", "")["read_only"])
			return
		}
		assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		for _, path := range []string{"/permissions", "/billing"} {
			state, _ := w.must(t, http.MethodGet, path, "")["read_only"].(map[string]any)
			assert.Equal(t, reason, state["reason"], path)
			assert.NotEmpty(t, state["message"], path)
			if assert.Len(t, waiting, 1) {
				assert.Equal(t, map[string]any{
					"workspace": "fernwell", "workspace_name": waiting[0].(map[string]any)["workspace_name"],
					"reason": state["reason"], "message": state["message"],
				}, waiting[0])
			}
		}
	}
	paymentOpen := func() any { return w.must(t, http.MethodGet, "/api/v1/config", "")["payment_open"] }
	assert.Equal(t, true, paymentOpen())
	assertOpen(false, "trial_ended")

	now := time.Now()
	_, trials, err := w.billingStore().ClosePayment(t.Context(), "admin@bowrain.test", w.trial(), now)
	require.NoError(t, err)
	assert.EqualValues(t, 1, trials)
	require.NoError(t, w.PlatformConfig.Refresh(t.Context()))
	assertOpen(true, "")
	assert.Equal(t, false, paymentOpen())
	assert.NotContains(t, w.must(t, http.MethodGet, "/billing", "")["subscription"], "trial_ends_at",
		"while payment is closed, a trial has no end")

	w.openPayment(t)
	assertOpen(true, "")
	assert.Contains(t, w.must(t, http.MethodGet, "/billing", "")["subscription"], "trial_ends_at")
	w.endTrials(t)
	assertOpen(false, "trial_ended")

	w.subscribe(t, w.id)
	assertOpen(true, "")
	for status, reason := range map[string]string{"canceled": "subscription_ended", "unpaid": "payment_failed"} {
		sub, err := w.BillingStore.GetSubscription(t.Context(), w.id)
		require.NoError(t, err)
		sub.Plan, sub.Status = billing.PlanNone, status
		require.NoError(t, w.BillingStore.UpsertSubscription(t.Context(), sub))
		require.NoError(t, w.planSyncer().SyncWorkspacePlan(t.Context(), w.id, "free", ""))
		assertOpen(false, reason)
	}
}

// The owner of a read-only workspace hands it over, and the new owner can subscribe.
func TestReadOnly_HandOver(t *testing.T) {
	w := newReadOnlyWorkspace(t)
	w.person(t, "ola")
	require.NoError(t, w.AuthStore.AddMember(t.Context(), w.id, "ola", platauth.RoleAdmin))
	rec := w.send(t, http.MethodPost, "/members/ola/hand-over", `{}`)
	require.Less(t, rec.Code, 300, rec.Body.String())
	member, err := w.AuthStore.GetMembership(t.Context(), w.id, "ola")
	require.NoError(t, err)
	assert.Equal(t, platauth.RoleOwner, member.Role)
}

// An invitation from before stays valid. The person can accept it once the workspace
// has a plan again.
func TestReadOnly_Join(t *testing.T) {
	w := newWorkspaceInTrial(t)
	invite := w.must(t, http.MethodPost, "/invites", `{"role":"member","email":"ola@fernwell.test"}`)
	w.endTrials(t)
	ola := w.person(t, "ola")
	join := func() *httptest.ResponseRecorder {
		return membersRequest(t, w.Server, http.MethodPost, "/api/v1/join/"+invite["code"].(string), ola, nil)
	}

	rec := join()
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, apierror.CodeWorkspaceReadOnly, body["code"])
	assert.Equal(t, "The trial of this workspace has ended. The owner can subscribe under Settings, Billing.", body["message"],
		"somebody who has not joined cannot read anything there")

	w.subscribe(t, w.id)
	rec = join()
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// A project that `kapi` made without an account stays claimable while the workspace
// of the person is read-only.
func TestReadOnly_Claim(t *testing.T) {
	w := newReadOnlyWorkspace(t)
	code, made := postJSON(t, w.GetEcho(), "", "/api/v1/projects/anonymous", `{"name":"Leaflet","default_source_language":"en"}`)
	require.Equal(t, http.StatusCreated, code, "%v", made)
	token := made["claim_token"].(string)

	code, body := claimWith(t, w.Server, w.token, token)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, apierror.CodeWorkspaceReadOnly, body["code"])
	assert.Equal(t, trialEnded, body["message"])

	w.subscribe(t, w.id)
	code, body = claimWith(t, w.Server, w.token, token)
	assert.Equal(t, http.StatusOK, code, "%v", body)
}

// testGitHubApp is a GitHub App whose webhook secret is "app-secret".
func testGitHubApp(t *testing.T) *forge.GitHubApp {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	app, err := forge.NewGitHubApp("1", string(pem.EncodeToMemory(&pem.Block{
		Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key),
	})), "app-secret")
	require.NoError(t, err)
	return app
}

// A push to the repository of a read-only workspace is acknowledged and does nothing.
// It is not kept for later: the first push after the owner subscribes brings the
// whole branch in.
func TestReadOnly_ForgeWebhook(t *testing.T) {
	w := newWorkspaceInTrial(t)
	const repo = `"repository":{"full_name":"fernwell/manual"}`
	_, err := w.ConnectorConfigStore.Upsert(t.Context(), &bstore.ConnectorConfig{
		ID: "site", WorkspaceID: w.id, Type: "forge", Name: "manual",
		Config: map[string]string{
			"id": "site", "repo": "https://github.com/fernwell/manual.git", "branch": "main",
			"token": "tok", "webhook_secret": "s3cret", "project_id": w.project,
		},
	})
	require.NoError(t, err)
	app := testGitHubApp(t)
	withJobs := func() {
		t.Helper()
		store, err := jobs.NewJobStore(w.wsStores.pgDB)
		require.NoError(t, err)
		w.JobStore, w.JobQueue, w.GitHubApp = store, jobs.NewChannelQueue(4), app
	}
	withJobs()
	queued := func() int {
		all, err := w.JobStore.ListJobs(t.Context(), w.id, nil, 10)
		require.NoError(t, err)
		return len(all)
	}
	deliver := func(path, event, secret, body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/webhooks/"+path, strings.NewReader(body))
		req.Header.Set("X-GitHub-Event", event)
		req.Header.Set("X-Hub-Signature-256", githubSign(secret, []byte(body)))
		rec := httptest.NewRecorder()
		w.GetEcho().ServeHTTP(rec, req)
		assert.Equal(t, http.StatusAccepted, rec.Code, "%s: %s", path, rec.Body.String())
	}
	push := `{"ref":"refs/heads/main",` + repo + `}`
	deliver("forge/site", "push", "s3cret", push)
	deliver("github-app", "push", "app-secret", push)
	require.Equal(t, 2, queued(), "the trial still runs")

	w.endTrials(t)
	before := w.settle(t)
	withJobs()
	deliver("forge/site", "push", "s3cret", push)
	deliver("github-app", "push", "app-secret", push)
	for _, action := range []string{"opened", "labeled", "closed"} {
		deliver("github-app", "pull_request", "app-secret", strings.ReplaceAll(prPayload(action, 7, "abc", "fernwell/manual"), "acme/site", "fernwell/manual"))
	}
	w.prImpact.wait()
	assert.Equal(t, 2, queued())
	assert.Equal(t, before, w.settle(t))
	withJobs()

	w.subscribe(t, w.id)
	deliver("forge/site", "push", "s3cret", push)
	assert.Equal(t, 3, queued())
}

// The agent tools read a read-only workspace, and change nothing in it.
func TestReadOnly_AgentTools(t *testing.T) {
	w := newReadOnlyWorkspace(t)
	ms, err := w.newMCPServer()
	require.NoError(t, err)
	e := echo.New()
	e.Use(observe.RequestIDMiddleware())
	ms.RegisterRoutes(e)
	none := &storeFault{}
	opened, _ := mcpAsk(t.Context(), t, e, none, w.token, "", "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "test", "version": "1"},
	}, 0)
	call := func(tool string, args map[string]any) mcpAnswer {
		got, _ := mcpAsk(t.Context(), t, e, none, w.token, opened.session, "tools/call", map[string]any{"name": tool, "arguments": args}, 0)
		return got
	}

	read := call("get_project", map[string]any{"project_id": w.project})
	assert.False(t, read.failed, read.text)
	for tool, args := range map[string]map[string]any{
		"create_project": {"workspace_id": w.id, "name": "New", "source_language": "en", "target_languages": []string{"nb"}},
		"create_version": {"project_id": w.project, "label": "v2"},
		// No HTTP route does the same, so it counts as a change.
		"run_flow": {"project_id": w.project, "flow_name": "pseudo-translate", "target_locale": "nb"},
	} {
		got := call(tool, args)
		assert.True(t, got.failed, tool)
		assert.Contains(t, got.text, trialEnded, tool)
	}
}

// A gRPC client reads a read-only workspace, and changes nothing in it.
func TestReadOnly_GRPC(t *testing.T) {
	w := newReadOnlyWorkspace(t)
	g := NewGRPCServer(w.Server)
	claims, err := platauth.ValidateToken(w.token, w.Config.JWTSecret)
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), grpcUserKey{}, claims)

	_, err = g.ListVersions(ctx, &pb.ListVersionsRequest{ProjectId: w.project})
	require.NoError(t, err)
	_, err = g.CreateVersion(ctx, &pb.CreateVersionRequest{ProjectId: w.project, Label: "v2"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Equal(t, trialEnded, status.Convert(err).Message())
	_, err = g.authorize(ctx, "ExecuteFlow", w.id, w.project, "missing")
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "no HTTP route does the same, so it counts as a change")
}

// The commit of a push that comes after the end of the trial changes nothing. What the
// push sent before is no content yet.
func TestReadOnly_PushStopsBeforeTheCommit(t *testing.T) {
	w := newWorkspaceInTrial(t)
	before := w.settle(t)
	w.endTrials(t)
	for _, step := range []string{"POST push/init", "POST push/uploads", "PUT push/chunks/up1/0", "POST push/commit"} {
		method, path, _ := strings.Cut(step, " ")
		rec := w.send(t, method, fmt.Sprintf("/%s/sync/main/%s", w.project, path), `{}`)
		assert.True(t, rejected(t, step, rec), "%s: %d %s", step, rec.Code, rec.Body.String())
	}
	after := w.settle(t)
	for _, table := range []string{"blocks", "items", "convergence_work", "translation_jobs"} {
		require.NotEmpty(t, before[table], table)
		assert.Equal(t, before[table], after[table], table)
	}
}
