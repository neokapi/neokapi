package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/primpact"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// overlayChecks returns the overlay check runs the fake GitHub received.
func overlayChecks(e *prImpactEnv) []forge.CheckRun {
	creates, _, _, _ := e.gh.snapshot()
	var out []forge.CheckRun
	for _, c := range creates {
		if c.Name == primpact.OverlayCheckName {
			out = append(out, c)
		}
	}
	return out
}

// makeOverlay creates an overlay of the given origin in a project, holding
// one item with one untranslated block.
func makeOverlay(t *testing.T, e *prImpactEnv, projectID, name string, origin venue.OverlayOrigin) {
	t.Helper()
	st := &platstore.Stream{ProjectID: projectID, Name: name, Parent: "main", Kind: platstore.StreamKindOverlay}
	st.SetOrigin(origin)
	require.NoError(t, e.cs.CreateStream(t.Context(), st))
	_, err := platstore.ReplaceItem(t.Context(), e.cs, projectID, name, &platstore.Item{
		Name: "locales/en.json", Format: "json", ItemType: "file", Properties: map[string]string{},
	}, []*model.Block{model.NewBlock("welcome", "Welcome back")}, nil)
	require.NoError(t, err)
}

// An overlay of a pull request shows its state as a check run on the pull
// request's latest head, once its ship states are derived. A derivation that
// changes nothing posts nothing more. The check is neutral while blocks are
// left for main, and it never fails.
func TestOverlayReport_PostsACheckOnThePullRequest(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.greenPR(7, "head7777")
	e.deliver(t, "opened", 7, "head7777", "acme/site")
	e.s.prImpact.wait()

	makeOverlay(t, e, "proj1", "pr/7", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#7"})
	e.s.announceShipGatesForProject(t.Context(), "proj1", "pr/7")

	checks := overlayChecks(e)
	require.Len(t, checks, 1)
	c := checks[0]
	assert.Equal(t, "head7777", c.HeadSHA)
	assert.Equal(t, "completed", c.Status)
	assert.Equal(t, "neutral", c.Conclusion)
	assert.Equal(t, "https://app.example/test/content?project=proj1&stream=pr%2F7", c.DetailsURL)
	require.NotNil(t, c.Output)
	assert.Equal(t, "2 blocks left for main", c.Output.Title, "one block, in French and German")
	assert.Contains(t, c.Output.Summary, "| fr | 0 of 1 | 1 | 0 |")

	e.s.announceShipGatesForProject(t.Context(), "proj1", "pr/7")
	assert.Len(t, overlayChecks(e), 1, "the same report is not posted twice for one head")
}

// The origin is the client's claim, so an overlay posts only to a pull
// request of a repository its own project is bound to, and only once the
// pull request's head is known.
func TestOverlayReport_PostsOnlyToItsProjectsRepository(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.greenPR(7, "head7777")
	e.deliver(t, "opened", 7, "head7777", "acme/site")
	e.s.prImpact.wait()

	// A pull request of a repository no connector binds.
	makeOverlay(t, e, "proj1", "pr/other", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/other#7"})
	e.s.announceShipGatesForProject(t.Context(), "proj1", "pr/other")

	// A pull request whose head was never delivered.
	makeOverlay(t, e, "proj1", "pr/8", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#8"})
	e.s.announceShipGatesForProject(t.Context(), "proj1", "pr/8")

	// Another project in the workspace naming acme/site's pull request.
	require.NoError(t, e.cs.CreateProject(t.Context(), &platstore.Project{
		ID: "proj2", Name: "Other", DefaultSourceLanguage: "en", WorkspaceID: "test-ws",
		TargetLanguages: []model.LocaleID{"fr"},
	}))
	makeOverlay(t, e, "proj2", "pr/7", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#7"})
	e.s.announceShipGatesForProject(t.Context(), "proj2", "pr/7")

	// A named preview is shown on its page only.
	makeOverlay(t, e, "proj1", "try-x", venue.OverlayOrigin{Kind: venue.OriginPreview})
	e.s.announceShipGatesForProject(t.Context(), "proj1", "try-x")

	assert.Empty(t, overlayChecks(e))
}

// A pull request that closes, merged or not, closes its overlay in the
// project its repository is bound to, with the content the overlay held.
// Another pull request's overlay, and another project's overlay naming the
// same pull request, stay.
func TestOverlayClose_ClosedPullRequestDeletesItsOverlay(t *testing.T) {
	e := newPRImpactEnv(t, "")
	makeOverlay(t, e, "proj1", "pr/7", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "Acme/Site#7"})
	makeOverlay(t, e, "proj1", "pr/8", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#8"})
	require.NoError(t, e.cs.CreateProject(t.Context(), &platstore.Project{
		ID: "proj2", Name: "Other", DefaultSourceLanguage: "en", WorkspaceID: "test-ws",
		TargetLanguages: []model.LocaleID{"fr"},
	}))
	makeOverlay(t, e, "proj2", "pr/7", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#7"})

	e.deliver(t, "closed", 7, "head7777", "acme/site")

	_, err := e.cs.GetStream(t.Context(), "proj1", "pr/7")
	require.Error(t, err, "the closed pull request's overlay is gone")
	items, err := e.cs.ListItems(t.Context(), "proj1", "pr/7")
	require.NoError(t, err)
	assert.Empty(t, items)
	_, err = e.cs.GetStream(t.Context(), "proj1", "pr/8")
	require.NoError(t, err, "another pull request's overlay stays")
	_, err = e.cs.GetStream(t.Context(), "proj2", "pr/7")
	require.NoError(t, err, "a project the repository is not bound to keeps its overlay")
}

// githubIDOf is the GitHub account id the tests give a login.
func githubIDOf(login string) int64 {
	var id int64 = 1000
	for _, r := range login {
		id = id*31 + int64(r)
	}
	return id & 0x7fffffff
}

// linkGitHub links login's GitHub account to the member userID.
func (e *prImpactEnv) linkGitHub(t *testing.T, userID, login string) {
	t.Helper()
	require.NoError(t, e.s.forgeAccounts().LinkForgeAccount(t.Context(), auth.ForgeAccount{
		UserID: userID, Forge: auth.ForgeGitHub, AccountID: githubIDOf(login), Login: login,
	}))
}

// deliverLabel sends a signed labeled or unlabeled event for pull request 7
// at head7777, from the base repository.
func (e *prImpactEnv) deliverLabel(t *testing.T, action, label, sender string) {
	t.Helper()
	e.deliverLabelAt(t, action, label, sender, "head7777", "acme/site")
}

// deliverLabelAt sends a signed labeled or unlabeled event for pull request
// 7 at a head of a head repository.
func (e *prImpactEnv) deliverLabelAt(t *testing.T, action, label, sender, head, headRepo string) {
	t.Helper()
	body := fmt.Sprintf(`{"action":%q,"number":7,"pull_request":{"head":{"sha":%q,"repo":{"full_name":%q}},"base":{"ref":"main"}},
		"repository":{"full_name":"acme/site"},"installation":{"id":42},"label":{"name":%q},"sender":{"login":%q,"id":%d}}`,
		action, head, headRepo, label, sender, githubIDOf(sender))
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/github-app", strings.NewReader(body))
	req.Header.Set("X-GitHub-Event", "pull_request")
	req.Header.Set("X-Hub-Signature-256", githubSign("app-secret", []byte(body)))
	rec := httptest.NewRecorder()
	require.NoError(t, e.s.HandleGitHubAppWebhook(echo.New().NewContext(req, rec)))
	require.Equal(t, http.StatusAccepted, rec.Code)
}

// The bowrain:draft label, added by a member who manages the project and
// linked their GitHub account, turns drafting on in the pull request's
// overlay, as that member, and removing it turns drafting off. The check
// names who turned it on by their GitHub login. Another label changes
// nothing.
func TestOverlayDrafting_LabelTurnsDraftingOnAndOff(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.greenPR(7, "head7777")
	e.deliver(t, "opened", 7, "head7777", "acme/site")
	e.s.prImpact.wait()
	makeOverlay(t, e, "proj1", "pr/7", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#7"})
	drafting := func() string {
		st, err := e.cs.GetStream(t.Context(), "proj1", "pr/7")
		require.NoError(t, err)
		return st.DraftingBy()
	}

	e.deliverLabel(t, "labeled", "documentation", "maintainer")
	assert.Empty(t, drafting(), "another label changes nothing")

	e.deliverLabel(t, "labeled", primpact.DraftLabel, "maintainer")
	assert.Equal(t, "member:test-user", drafting())

	e.s.announceShipGatesForProject(t.Context(), "proj1", "pr/7")
	checks := overlayChecks(e)
	require.NotEmpty(t, checks)
	last := checks[len(checks)-1]
	require.NotNil(t, last.Output)
	assert.Contains(t, last.Output.Summary, "turned on by @maintainer")
	assert.Equal(t, "2 blocks to draft", last.Output.Title)

	e.deliverLabel(t, "unlabeled", primpact.DraftLabel, "hubot")
	assert.Empty(t, drafting(), "removing the label turns drafting off")
}

// The label added by anyone but a member who manages the project leaves
// drafting off: a GitHub account nobody linked, one linked to a member
// without the manage-project permission, and one linked to a person outside
// the workspace. The check says who added the label and why it changed
// nothing, and names the role that can turn drafting on but none of the
// people who hold it. A manager's label then does.
func TestOverlayDrafting_LabelFromSomeoneElseLeavesDraftingOff(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.greenPR(7, "head7777")
	e.deliver(t, "opened", 7, "head7777", "acme/site")
	e.s.prImpact.wait()
	makeOverlay(t, e, "proj1", "pr/7", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#7"})
	ctx := t.Context()
	require.NoError(t, e.s.AuthStore.CreateUser(ctx, &platauth.User{ID: "u-viewer", Email: "viewer@example.com", Name: "Vee"}))
	require.NoError(t, e.s.AuthStore.AddMember(ctx, "test-ws", "u-viewer", platauth.RoleViewer))
	e.linkGitHub(t, "u-viewer", "watcher")
	require.NoError(t, e.s.AuthStore.CreateUser(ctx, &platauth.User{ID: "u-out", Email: "out@example.com", Name: "Out"}))
	e.linkGitHub(t, "u-out", "outsider")

	for _, login := range []string{"stranger", "watcher", "outsider"} {
		e.deliverLabel(t, "labeled", primpact.DraftLabel, login)
		st := e.overlay7(t)
		assert.Empty(t, st.DraftingBy(), "%s turns nothing on", login)
		assert.Equal(t, login, st.DraftingRefusedBy())
		assert.True(t, e.draftsNothing(t))
		summary := e.lastOverlaySummary(t)
		assert.Contains(t, summary, "@"+login+" added the `bowrain:draft` label")
		assert.Contains(t, summary, "only when a project manager who has linked their GitHub account in Bowrain adds it")
		assert.Contains(t, summary, "[Who can turn drafting on]("+primpact.DraftingDocsURL+")")
		assert.NotContains(t, summary, "@maintainer", "the check names no manager")
		e.deliverLabel(t, "unlabeled", primpact.DraftLabel, login)
		assert.Empty(t, e.overlay7(t).DraftingRefusedBy(), "removing the label forgets the refusal")
	}

	e.deliverLabel(t, "labeled", primpact.DraftLabel, "maintainer")
	st := e.overlay7(t)
	assert.Equal(t, "member:test-user", st.DraftingBy())
	assert.Equal(t, "maintainer", st.DraftingLabelBy())
	assert.Empty(t, st.DraftingRefusedBy())
}

// A refused label tells the project's managers in Bowrain, once per label
// application: a member without the manage-project permission hears
// nothing, and a redelivered webhook tells nobody again. The check names no
// manager, whether or not one linked a GitHub account.
func TestOverlayDrafting_RefusedLabelNotifiesManagersOnce(t *testing.T) {
	e := newPRImpactEnv(t, "")
	ctx := t.Context()
	e.s.NotificationStore = bstore.NewNotificationStore(e.cs.DB().DB)
	e.s.PreferenceStore = bstore.NewPreferenceStore(e.cs.DB().DB)
	e.s.NotificationDispatcher = event.NewNotificationDispatcher(e.s.EventBus, e.s.NotificationStore, e.s.PreferenceStore, e.s, nil)
	t.Cleanup(e.s.NotificationDispatcher.Close)
	e.s.subscribeDraftLabelRefusals()

	require.NoError(t, e.s.AuthStore.CreateUser(ctx, &platauth.User{ID: "u-viewer", Email: "viewer@example.com", Name: "Vee"}))
	require.NoError(t, e.s.AuthStore.AddMember(ctx, "test-ws", "u-viewer", platauth.RoleViewer))
	_, err := e.s.forgeAccounts().UnlinkForgeAccount(ctx, "test-user", auth.ForgeGitHub)
	require.NoError(t, err)
	e.greenPR(7, "head7777")
	e.deliver(t, "opened", 7, "head7777", "acme/site")
	e.s.prImpact.wait()
	makeOverlay(t, e, "proj1", "pr/7", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#7"})

	refusals := func(userID string) []bstore.Notification {
		list, err := e.s.NotificationStore.List(ctx, userID, 50, false)
		require.NoError(t, err)
		var out []bstore.Notification
		for _, n := range list {
			if n.Type == bstore.NotificationDraftLabelRefused {
				out = append(out, n)
			}
		}
		return out
	}

	e.deliverLabel(t, "labeled", primpact.DraftLabel, "stranger")
	e.deliverLabel(t, "labeled", primpact.DraftLabel, "stranger") // redelivered
	summary := e.lastOverlaySummary(t)
	assert.Contains(t, summary, "@stranger added the `bowrain:draft` label")
	assert.NotContains(t, summary, "maintainer")

	// A second application of the label, by someone else, after it was
	// removed. The bus delivers in order, so once its notification is in,
	// any notification the redelivery had caused would be too.
	e.deliverLabel(t, "unlabeled", primpact.DraftLabel, "stranger")
	e.deliverLabel(t, "labeled", primpact.DraftLabel, "other")
	require.Eventually(t, func() bool { return len(refusals("test-user")) == 2 }, 5*time.Second, 10*time.Millisecond)
	got := refusals("test-user")
	require.Len(t, got, 2, "one notification per label application")
	var bodies []string
	for _, n := range got {
		assert.Equal(t, "Drafting requested on acme/site#7", n.Title)
		assert.Equal(t, string(bstore.CategoryProject), n.Category)
		assert.Equal(t, "proj1", n.ProjectID)
		bodies = append(bodies, n.Body)
	}
	assert.ElementsMatch(t, []string{"@stranger", "@other"}, []string{
		strings.Fields(bodies[0])[0], strings.Fields(bodies[1])[0],
	})
	assert.Contains(t, got[0].Body, "link your GitHub account under Account settings, then remove the label and add it again")
	assert.Empty(t, refusals("u-viewer"), "a member who does not manage the project is not told")
}

// A member turns drafting on or off through the stream API, in an overlay
// only, and the overlay records the member.
func TestOverlayDrafting_StreamAPI(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	branches, ok := srv.ContentStore.(platstore.StreamBranchStore)
	require.True(t, ok)
	overlay := &platstore.Stream{ProjectID: pid, Name: "try-x", Parent: "main", Kind: platstore.StreamKindOverlay}
	overlay.SetOrigin(venue.OverlayOrigin{Kind: venue.OriginPreview})
	require.NoError(t, branches.CreateStream(t.Context(), overlay))
	require.NoError(t, branches.CreateStream(t.Context(), &platstore.Stream{ProjectID: pid, Name: "feature/x", Parent: "main"}))

	put := func(stream string, on bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPut, "/api/v1/test/"+pid+"/streams/"+stream+"/drafting", strings.NewReader(fmt.Sprintf(`{"on":%t}`, on)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, r)
		return rec
	}
	rec := put("feature%2Fx", true)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	rec = put("try-x", true)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	st, err := srv.ContentStore.GetStream(t.Context(), pid, "try-x")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(st.DraftingBy(), "member:"), st.DraftingBy())
	assert.NotContains(t, st.DraftingBy(), "@", "the overlay stores the member's id, never an email")
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.NotEmpty(t, body["drafting_by_name"], "a member reads who turned it on by name")

	rec = put("try-x", false)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	st, err = srv.ContentStore.GetStream(t.Context(), pid, "try-x")
	require.NoError(t, err)
	assert.Empty(t, st.DraftingBy())
}

// Turning drafting on through the stream API needs the manage-project
// permission, as the label does: managing streams is not enough.
func TestOverlayDrafting_StreamAPINeedsManageProject(t *testing.T) {
	srv, _ := newTestServer(t)
	overlay := &platstore.Stream{ProjectID: "proj-x", Name: "try-x", Parent: "main", Kind: platstore.StreamKindOverlay}
	overlay.SetOrigin(venue.OverlayOrigin{Kind: venue.OriginPreview})
	branches, ok := srv.ContentStore.(platstore.StreamBranchStore)
	require.True(t, ok)
	require.NoError(t, srv.ContentStore.(*bstore.PostgresStore).CreateProject(t.Context(), &platstore.Project{
		ID: "proj-x", Name: "X", DefaultSourceLanguage: "en", WorkspaceID: "test-ws",
	}))
	require.NoError(t, branches.CreateStream(t.Context(), overlay))
	put := func(perms platauth.Permission) (*httptest.ResponseRecorder, error) {
		r := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"on":true}`))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(r, rec)
		c.Set("workspace_id", "test-ws")
		c.Set("user_id", "test-user")
		setCallerPermissions(c, perms)
		c.SetPathValues(echo.PathValues{{Name: "ws", Value: "test"}, {Name: "id", Value: "proj-x"}, {Name: "stream", Value: "try-x"}})
		return rec, srv.HandleSetOverlayDrafting(c)
	}
	_, err := put(platauth.PermViewContent | platauth.PermManageStreams | platauth.PermRunFlows)
	require.ErrorIs(t, err, errAccessDenied, "managing streams does not turn drafting on")
	st, err := srv.ContentStore.GetStream(t.Context(), "proj-x", "try-x")
	require.NoError(t, err)
	assert.Empty(t, st.DraftingBy())

	rec, err := put(platauth.PermViewContent | platauth.PermManageProject)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// A member's name never reaches a forge: the check on a pull request says
// only that a workspace member turned drafting on.
func TestOverlayDrafting_CheckNamesNoMember(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.greenPR(7, "head7777")
	e.deliver(t, "opened", 7, "head7777", "acme/site")
	e.s.prImpact.wait()
	makeOverlay(t, e, "proj1", "pr/7", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#7"})
	_, err := e.s.setOverlayDrafting(t.Context(), "proj1", "pr/7", "member:user-123", "",
		map[string]string{platstore.StreamPropertySameRepository: "true"})
	require.NoError(t, err)

	e.s.announceShipGatesForProject(t.Context(), "proj1", "pr/7")
	checks := overlayChecks(e)
	require.NotEmpty(t, checks)
	out := checks[len(checks)-1].Output
	require.NotNil(t, out)
	assert.Contains(t, out.Summary, "turned on by a workspace member")
	assert.NotContains(t, out.Summary, "user-123")
}

// forkEnv is a pull request from the fork mallory/site, opened at fork1111,
// with an overlay whose preview holds fork1111's content.
func forkEnv(t *testing.T) *prImpactEnv {
	t.Helper()
	e := newPRImpactEnv(t, "")
	e.greenPR(7, "fork1111")
	e.deliver(t, "opened", 7, "fork1111", "mallory/site")
	e.s.prImpact.wait()
	makeOverlay(t, e, "proj1", "pr/7", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#7"})
	e.previewed(t, "fork1111")
	return e
}

// previewed records that a preview of the given head landed in pr/7, as the
// worker records it once the content has landed.
func (e *prImpactEnv) previewed(t *testing.T, head string) {
	t.Helper()
	require.NoError(t, e.cs.SetStreamProperties(t.Context(), "proj1", "pr/7",
		map[string]string{platstore.StreamPropertyContentHead: head}, nil))
}

func (e *prImpactEnv) overlay7(t *testing.T) *platstore.Stream {
	t.Helper()
	st, err := e.cs.GetStream(t.Context(), "proj1", "pr/7")
	require.NoError(t, err)
	return st
}

func (e *prImpactEnv) draftsNothing(t *testing.T) bool {
	t.Helper()
	off, err := jobs.DraftsNothing(t.Context(), e.s.ContentStore, "proj1", "pr/7")
	require.NoError(t, err)
	return off
}

// lastOverlaySummary is the summary of the latest overlay check posted.
func (e *prImpactEnv) lastOverlaySummary(t *testing.T) string {
	t.Helper()
	e.s.announceShipGatesForProject(t.Context(), "proj1", "pr/7")
	checks := overlayChecks(e)
	require.NotEmpty(t, checks)
	out := checks[len(checks)-1].Output
	require.NotNil(t, out)
	return out.Summary
}

// deliverOn sends a signed pull request event for pull request 7 that
// targets the given base branch.
func (e *prImpactEnv) deliverOn(t *testing.T, action, head, headRepo, base string) {
	t.Helper()
	body := fmt.Sprintf(`{"action":%q,"number":7,"pull_request":{"head":{"sha":%q,"repo":{"full_name":%q}},"base":{"ref":%q,"sha":"base0000"}},
		"repository":{"full_name":"acme/site"},"installation":{"id":42}}`, action, head, headRepo, base)
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/github-app", strings.NewReader(body))
	req.Header.Set("X-GitHub-Event", "pull_request")
	req.Header.Set("X-Hub-Signature-256", githubSign("app-secret", []byte(body)))
	rec := httptest.NewRecorder()
	require.NoError(t, e.s.HandleGitHubAppWebhook(echo.New().NewContext(req, rec)))
	require.Equal(t, http.StatusAccepted, rec.Code)
}

// A fork's pull request drafts only the content of the head that was
// labelled: the person who labelled it approved the content they saw, and
// the fork's author may not label. A push to the fork drafts nothing, the
// check says why, and labelling the new head drafts it.
func TestOverlayDrafting_ForkPushDraftsNothing(t *testing.T) {
	e := forkEnv(t)
	e.deliverLabelAt(t, "labeled", primpact.DraftLabel, "maintainer", "fork1111", "mallory/site")
	require.Equal(t, "member:test-user", e.overlay7(t).DraftingBy())
	assert.Equal(t, "fork1111", e.overlay7(t).DraftingHead())
	assert.False(t, e.draftsNothing(t), "the labelled head's content drafts")

	e.deliver(t, "synchronize", 7, "fork2222", "mallory/site")
	e.s.prImpact.wait()
	e.previewed(t, "fork2222")
	assert.True(t, e.draftsNothing(t), "the fork's new content drafts nothing")
	assert.Contains(t, e.overlay7(t).DraftingSuspended(), "fork222")
	assert.Contains(t, e.lastOverlaySummary(t), "Drafting is suspended: the fork pushed fork222")

	e.deliverLabelAt(t, "unlabeled", primpact.DraftLabel, "maintainer", "fork2222", "mallory/site")
	e.deliverLabelAt(t, "labeled", primpact.DraftLabel, "maintainer", "fork2222", "mallory/site")
	assert.Empty(t, e.overlay7(t).DraftingSuspended())
	assert.False(t, e.draftsNothing(t), "labelling the new head drafts it")
}

// failSuspension is the server's store with every write of a drafting
// suspension failing.
type failSuspension struct{ *bstore.PostgresStore }

func (f failSuspension) SetStreamProperties(ctx context.Context, projectID, stream string, set map[string]string, unset []string) error {
	if _, ok := set[platstore.StreamPropertyDraftingSuspended]; ok {
		return errors.New("injected: the suspension was not written")
	}
	return f.PostgresStore.SetStreamProperties(ctx, projectID, stream, set, unset)
}

// A fork's push drafts nothing even when recording the suspension fails:
// what stops drafting is the overlay's content no longer being the labelled
// head's, and the check still says so.
func TestOverlayDrafting_ForkPushDraftsNothingWhenTheSuspensionFails(t *testing.T) {
	e := forkEnv(t)
	e.deliverLabelAt(t, "labeled", primpact.DraftLabel, "maintainer", "fork1111", "mallory/site")
	require.False(t, e.draftsNothing(t))

	e.s.ContentStore = failSuspension{e.cs}
	e.deliver(t, "synchronize", 7, "fork2222", "mallory/site")
	e.s.prImpact.wait()
	require.Empty(t, e.overlay7(t).DraftingSuspended(), "the injected failure kept the suspension out")
	e.previewed(t, "fork2222")

	assert.True(t, e.draftsNothing(t), "the fork's new content drafts nothing")
	assert.Equal(t, "member:test-user", e.overlay7(t).DraftingBy())
	assert.Contains(t, e.lastOverlaySummary(t), "a head other than the one drafting was turned on at")
}

// A label added at a head older than the pull request's latest turns
// nothing on: the person approved content the pull request no longer holds.
func TestOverlayDrafting_LabelOnAnOldHeadIsRefused(t *testing.T) {
	e := forkEnv(t)
	e.deliver(t, "synchronize", 7, "fork2222", "mallory/site")
	e.s.prImpact.wait()

	e.deliverLabelAt(t, "labeled", primpact.DraftLabel, "maintainer", "fork1111", "mallory/site")
	assert.Empty(t, e.overlay7(t).DraftingBy(), "a label on an old head turns nothing on")
	assert.True(t, e.draftsNothing(t))

	e.deliverLabelAt(t, "labeled", primpact.DraftLabel, "maintainer", "fork2222", "mallory/site")
	assert.Equal(t, "member:test-user", e.overlay7(t).DraftingBy(), "a label on the latest head does")
}

// A fork's pull request re-targeted away from the tracked branch is still
// tracked: its next push drafts nothing.
func TestOverlayDrafting_RetargetedForkPushDraftsNothing(t *testing.T) {
	e := forkEnv(t)
	e.deliverLabelAt(t, "labeled", primpact.DraftLabel, "maintainer", "fork1111", "mallory/site")
	require.False(t, e.draftsNothing(t))

	e.deliverOn(t, "edited", "fork1111", "mallory/site", "dev")
	e.deliverOn(t, "synchronize", "fork2222", "mallory/site", "dev")
	e.previewed(t, "fork2222")

	assert.True(t, e.draftsNothing(t), "the re-targeted fork's new content drafts nothing")
	assert.Contains(t, e.overlay7(t).DraftingSuspended(), "fork222")
	latest, err := e.s.PRImpactHeads.Latest(t.Context(), "acme/site", 7)
	require.NoError(t, err)
	assert.Equal(t, "fork2222", latest, "the head is recorded whatever branch the pull request targets")
}

// A pull request from the base repository keeps drafting across pushes,
// since only people with write access push there.
func TestOverlayDrafting_SameRepositoryPushKeepsDrafting(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.greenPR(7, "head7777")
	e.deliver(t, "opened", 7, "head7777", "acme/site")
	e.s.prImpact.wait()
	makeOverlay(t, e, "proj1", "pr/7", venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#7"})
	e.previewed(t, "head7777")

	e.deliverLabel(t, "labeled", primpact.DraftLabel, "maintainer")
	e.deliver(t, "synchronize", 7, "head8888", "acme/site")
	e.s.prImpact.wait()
	e.previewed(t, "head8888")

	st := e.overlay7(t)
	assert.Equal(t, "member:test-user", st.DraftingBy(), "a push to the base repository keeps drafting")
	assert.Empty(t, st.DraftingSuspended())
	assert.False(t, e.draftsNothing(t))
}

// deliverClosed sends a signed closed event for pull request 7, merged or
// not, into a base branch through an installation.
func (e *prImpactEnv) deliverClosed(t *testing.T, merged bool, base string, installation int64) {
	t.Helper()
	body := fmt.Sprintf(`{"action":"closed","number":7,"pull_request":{"merged":%t,"head":{"sha":"head7777","repo":{"full_name":"acme/site"}},"base":{"ref":%q,"sha":"base0000"}},
		"repository":{"full_name":"acme/site"},"installation":{"id":%d}}`, merged, base, installation)
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/github-app", strings.NewReader(body))
	req.Header.Set("X-GitHub-Event", "pull_request")
	req.Header.Set("X-Hub-Signature-256", githubSign("app-secret", []byte(body)))
	rec := httptest.NewRecorder()
	require.NoError(t, e.s.HandleGitHubAppWebhook(echo.New().NewContext(req, rec)))
	require.Equal(t, http.StatusAccepted, rec.Code)
}

// reviewedOverlay makes main hold French translations of a file the pull
// request changes, copies the file into pr/7 as a preview that changes it
// does, and records decisions on the copies in pr/7. Through a review action:
//   - greet: recycled, approved with a note by a member who may review;
//   - fresh: drafted with AI, approved by the member who may review;
//   - later: recycled, approved by a member who may no longer review;
//   - stranger: recycled, approved by a user id no account holds;
//   - nope: recycled, rejected with a note by the member who may review.
//
// Written by no review action, as a push writes a record:
//   - bye: recycled, approved by an AI identity;
//   - anon: recycled, approved with no decider;
//   - claimed: recycled, approved naming the member who may review.
func reviewedOverlay(t *testing.T, e *prImpactEnv) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, e.s.AuthStore.CreateUser(ctx, &platauth.User{ID: "u-reviewer", Email: "reviewer@example.com", Name: "Rae Viewer"}))
	require.NoError(t, e.s.AuthStore.AddMember(ctx, "test-ws", "u-reviewer", platauth.RoleAdmin))
	require.NoError(t, e.s.AuthStore.CreateUser(ctx, &platauth.User{ID: "u-former", Email: "former@example.com", Name: "Former Reviewer"}))
	require.NoError(t, e.s.AuthStore.AddMember(ctx, "test-ws", "u-former", platauth.RoleMember))

	block := func(key, src, tgt, kind string) *model.Block {
		b := model.NewBlock(key, src)
		b.SetTargetText("fr", tgt)
		b.StampTargetProvenance("fr", model.TargetStatusTranslated, model.Origin{Kind: kind})
		return b
	}
	for _, stream := range []string{"main"} {
		_, err := platstore.ReplaceItem(ctx, e.cs, "proj1", stream, &platstore.Item{
			Name: "locales/new.json", Format: "json", ItemType: "file", Properties: map[string]string{},
		}, []*model.Block{
			block("greet", "Hello there", "Bonjour", model.OriginMemory),
			block("bye", "See you", "A bientot", model.OriginMemory),
			block("fresh", "Brand new words", "Des mots tout neufs", "ai"),
			block("later", "Later on", "Plus tard", model.OriginMemory),
			block("anon", "Nobody said", "Personne ne l'a dit", model.OriginMemory),
			block("stranger", "Someone else", "Quelqu'un d'autre", model.OriginMemory),
			block("nope", "Wrong register", "Yo, salut", model.OriginMemory),
			block("claimed", "Claimed by a push", "Revendiqué", model.OriginMemory),
		}, nil)
		require.NoError(t, err)
	}
	st := &platstore.Stream{ProjectID: "proj1", Name: "pr/7", Parent: "main", Kind: platstore.StreamKindOverlay}
	st.SetOrigin(venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#7"})
	require.NoError(t, e.cs.CreateStream(ctx, st))
	require.NoError(t, e.cs.CopyItemsFromParent(ctx, "proj1", "pr/7", []string{"locales/new.json"}))
	held, err := e.cs.ItemBlocks(ctx, "proj1", "pr/7", "locales/new.json", nil)
	require.NoError(t, err)
	require.Len(t, held, 8)
	bySource := map[string]*venue.StoredBlock{}
	for _, sb := range held {
		bySource[sb.Block.SourceText()] = sb
	}
	decide := func(source, by, note string) venue.UnitDecision {
		sb := bySource[source]
		require.NotNil(t, sb, source)
		d := unitDecisionFor(sb, "fr", model.TargetStatusEstablished, true, by, "", nil)
		d.Note = note
		return d
	}
	rejected := unitDecisionFor(bySource["Wrong register"], "fr", model.TargetStatusDraft, false, "reviewer@example.com", "", nil)
	rejected.Note = "Too casual for the product"
	// What a member's review action wrote, as the review routes write it.
	reviewedBy := func(userID string, ds ...venue.UnitDecision) {
		_, err := e.cs.UpsertUnitDecisions(platstore.WithReviewer(ctx, userID), "proj1", "pr/7", ds)
		require.NoError(t, err)
	}
	reviewedBy("u-reviewer",
		decide("Hello there", "reviewer@example.com", "Matches the product's greeting"),
		decide("Brand new words", "reviewer@example.com", ""),
		rejected)
	reviewedBy("u-former", decide("Later on", "former@example.com", ""))
	reviewedBy("u-gone", decide("Someone else", "nobody@example.com", ""))
	// What no review action wrote: the record names a decider, and a reviewer
	// at that, and nothing the server recorded says who decided.
	_, err = e.cs.UpsertUnitDecisions(ctx, "proj1", "pr/7", []venue.UnitDecision{
		decide("See you", "ai/judge", ""),
		decide("Nobody said", "", ""),
		decide("Claimed by a push", "reviewer@example.com", "Named, never reviewed"),
	})
	require.NoError(t, err)
}

// A pull request merged into the tracked branch carries onto main what a
// member who may review decided on recycled translations in its overlay,
// before the overlay is deleted. Main gates each decision as it gates one
// made on main: a decision by an AI identity, by a member who has lost the
// review permission, by no one, or by an identity no account holds is
// dropped, and one on a translation drafted in the overlay stays behind.
//
// It runs on the bare store and behind the event-emitting decorator the
// server holds in production: the carry reads decision provenance and
// target authors through the decorator's forwarding.
func TestOverlayClose_MergedPullRequestCarriesTheReviewToMain(t *testing.T) {
	for _, decorated := range []bool{false, true} {
		name := "bare store"
		if decorated {
			name = "behind the event decorator"
		}
		t.Run(name, func(t *testing.T) { mergedPullRequestCarriesTheReview(t, decorated) })
	}
}

func mergedPullRequestCarriesTheReview(t *testing.T, decorated bool) {
	e := newPRImpactEnv(t, "")
	if decorated {
		bus := event.NewChannelEventBus()
		t.Cleanup(bus.Close)
		e.s.ContentStore = event.NewEventEmittingStore(e.s.ContentStore, bus)
	}
	reviewedOverlay(t, e)

	e.deliverClosed(t, true, "main", 42)

	_, err := e.cs.GetStream(t.Context(), "proj1", "pr/7")
	require.Error(t, err, "the merged pull request's overlay is gone")
	onMain := decisionsOnMain(t, e, "locales/new.json")
	require.Len(t, onMain, 2, "only the reviewing member's decisions on recycled translations reach main")
	carried := map[string]venue.UnitDecision{}
	for _, d := range onMain {
		carried[d.ReviewState] = d
	}
	require.Len(t, carried, 2, "one approval and one rejection")
	no := carried[venue.ReviewStateRejected]
	assert.Equal(t, "reviewer@example.com", no.DecidedBy, "a rejection is carried too")
	assert.Equal(t, "Too casual for the product", no.Note)
	assert.Equal(t, string(model.TargetStatusDraft), no.Status)
	d := carried[venue.ReviewStateApproved]
	assert.Equal(t, "fr", d.Variant)
	assert.Equal(t, "reviewer@example.com", d.DecidedBy, "main attributes the decision to the member's account")
	assert.Equal(t, "approved", d.ReviewState)
	assert.Equal(t, "Matches the product's greeting", d.Note)
	assert.NotEmpty(t, d.Revision)
	stamped, err := time.Parse(time.RFC3339Nano, d.Updated)
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), stamped, time.Minute, "a carried record carries the server's time")
}

// A pull request closed without merging, merged into a branch other than
// the tracked one, or delivered through an installation of another
// workspace carries nothing onto main. Its overlay is closed all the same.
func TestOverlayClose_CarriesNothingUnlessMergedIntoTheTrackedBranch(t *testing.T) {
	for _, tc := range []struct {
		name         string
		merged       bool
		base         string
		installation int64
	}{
		{"closed unmerged", false, "main", 42},
		{"merged into another branch", true, "dev", 42},
		{"merged through another workspace's installation", true, "main", 99},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPRImpactEnv(t, "")
			reviewedOverlay(t, e)

			e.deliverClosed(t, tc.merged, tc.base, tc.installation)

			_, err := e.cs.GetStream(t.Context(), "proj1", "pr/7")
			require.Error(t, err, "the overlay is closed")
			assert.Empty(t, decisionsOnMain(t, e, "locales/new.json"))
		})
	}
}

// A verdict main recorded after the overlay's stands: the carried decision
// does not replace it.
func TestOverlayClose_MainKeepsItsNewerVerdict(t *testing.T) {
	e := newPRImpactEnv(t, "")
	reviewedOverlay(t, e)
	ctx := t.Context()
	onOverlay, err := e.cs.ListUnitDecisions(ctx, "proj1", "pr/7")
	require.NoError(t, err)
	var greet venue.UnitDecision
	for _, d := range onOverlay {
		if d.Note == "Matches the product's greeting" {
			greet = d
		}
	}
	require.NotEmpty(t, greet.Unit)
	newer := greet
	newer.Stream, newer.ReviewState, newer.Status = "main", venue.ReviewStateRejected, string(model.TargetStatusDraft)
	newer.Note, newer.DecidedBy = "Main changed the greeting", "reviewer@example.com"
	newer.Updated = time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	_, err = e.cs.UpsertUnitDecisions(ctx, "proj1", "main", []venue.UnitDecision{newer})
	require.NoError(t, err)

	e.deliverClosed(t, true, "main", 42)

	var onMain []venue.UnitDecision
	for _, d := range decisionsOnMain(t, e, "locales/new.json") {
		if d.Unit == greet.Unit {
			onMain = append(onMain, d)
		}
	}
	require.Len(t, onMain, 1)
	assert.Equal(t, venue.ReviewStateRejected, onMain[0].ReviewState, "main's newer verdict stands")
	assert.Equal(t, "Main changed the greeting", onMain[0].Note)
}

// A decision dated in the future by its record does not win over a verdict
// main recorded after the review: the server's clock orders them.
func TestOverlayClose_FutureDatedDecisionDoesNotOverrideMain(t *testing.T) {
	e := newPRImpactEnv(t, "")
	reviewedOverlay(t, e)
	ctx := t.Context()
	onOverlay, err := e.cs.ListUnitDecisions(ctx, "proj1", "pr/7")
	require.NoError(t, err)
	var greet venue.UnitDecision
	for _, d := range onOverlay {
		if d.Note == "Matches the product's greeting" {
			greet = d
		}
	}
	require.NotEmpty(t, greet.Unit)
	future := greet
	future.Updated = time.Now().AddDate(1, 0, 0).UTC().Format(time.RFC3339Nano)
	future.DecidedAt = future.Updated
	_, err = e.cs.UpsertUnitDecisions(platstore.WithReviewer(ctx, "u-reviewer"), "proj1", "pr/7", []venue.UnitDecision{future})
	require.NoError(t, err)

	later := greet
	later.Stream, later.ReviewState, later.Status = "main", venue.ReviewStateRejected, string(model.TargetStatusDraft)
	later.Note, later.DecidedBy = "Main changed the greeting", "reviewer@example.com"
	later.Updated = time.Now().UTC().Format(time.RFC3339Nano)
	_, err = e.cs.UpsertUnitDecisions(ctx, "proj1", "main", []venue.UnitDecision{later})
	require.NoError(t, err)

	e.deliverClosed(t, true, "main", 42)

	var onMain []venue.UnitDecision
	for _, d := range decisionsOnMain(t, e, "locales/new.json") {
		if d.Unit == greet.Unit {
			onMain = append(onMain, d)
		}
	}
	require.Len(t, onMain, 1)
	assert.Equal(t, venue.ReviewStateRejected, onMain[0].ReviewState, "main's later verdict stands")
	assert.Equal(t, "Main changed the greeting", onMain[0].Note)
}

// mainBlock is main's stored block with a given source text in
// locales/new.json.
func mainBlock(t *testing.T, e *prImpactEnv, source string) *venue.StoredBlock {
	t.Helper()
	held, err := e.cs.ItemBlocks(t.Context(), "proj1", "main", "locales/new.json", nil)
	require.NoError(t, err)
	for _, sb := range held {
		if sb.Block.SourceText() == source {
			return sb
		}
	}
	require.Failf(t, "no block on main", "source %q", source)
	return nil
}

// Separation of duties is judged on main, against main's target: a member
// who wrote main's translation by hand cannot have their approval of it in
// the overlay carried to main while the workspace blocks self-review.
func TestOverlayClose_SeparationOfDutiesIsJudgedOnMain(t *testing.T) {
	e := newPRImpactEnv(t, "")
	reviewedOverlay(t, e)
	ctx := t.Context()
	require.NoError(t, e.s.AuthStore.SetSoDMode(ctx, "test-ws", platauth.SoDBlock))
	greet := mainBlock(t, e, "Hello there")
	_, err := e.cs.DB().ExecContext(ctx,
		`INSERT INTO block_history (project_id, block_id, locale, change_type, text, author, stream)
		 VALUES ('proj1', $1, 'fr', 'target_modified', 'Bonjour', 'u-reviewer', 'main')`, greet.Block.ID)
	require.NoError(t, err)

	e.deliverClosed(t, true, "main", 42)

	for _, d := range decisionsOnMain(t, e, "locales/new.json") {
		assert.NotEqual(t, greet.SourceID, d.Unit, "the author of main's translation may not approve it")
	}
}

// A decision is carried only onto the translation it blesses: when main
// holds another translation of the block, or does not hold the block yet,
// nothing is written to main at the merge. A decision on a block main does
// not hold yet waits as a pending carry (overlay_pending_carry_test.go).
func TestOverlayClose_CarriesNothingOntoAnotherTranslation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, e *prImpactEnv)
	}{
		{"main holds another translation", func(t *testing.T, e *prImpactEnv) {
			other := model.NewBlock("greet", "Hello there")
			other.SetTargetText("fr", "Salut")
			other.StampTargetProvenance("fr", model.TargetStatusTranslated, model.Origin{Kind: model.OriginMemory})
			_, err := platstore.ReplaceItem(t.Context(), e.cs, "proj1", "main", &platstore.Item{
				Name: "locales/new.json", Format: "json", ItemType: "file", Properties: map[string]string{},
			}, []*model.Block{other}, nil)
			require.NoError(t, err)
		}},
		{"main does not hold the content yet", func(t *testing.T, e *prImpactEnv) {
			require.NoError(t, e.cs.DeleteItem(t.Context(), "proj1", "main", "locales/new.json"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPRImpactEnv(t, "")
			reviewedOverlay(t, e)
			tc.setup(t, e)

			e.deliverClosed(t, true, "main", 42)

			assert.Empty(t, decisionsOnMain(t, e, "locales/new.json"))
		})
	}
}

// decisionsOnMain lists main's decisions on one item.
func decisionsOnMain(t *testing.T, e *prImpactEnv, item string) []venue.UnitDecision {
	t.Helper()
	all, err := e.cs.ListUnitDecisions(t.Context(), "proj1", "main")
	require.NoError(t, err)
	var out []venue.UnitDecision
	for _, d := range all {
		if d.ItemName == item {
			out = append(out, d)
		}
	}
	return out
}
