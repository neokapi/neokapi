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

	"github.com/labstack/echo/v5"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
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
	assert.Equal(t, "https://app.example/test/p/proj1/s/pr/7", c.DetailsURL)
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
		"repository":{"full_name":"acme/site"},"installation":{"id":42},"label":{"name":%q},"sender":{"login":%q}}`, action, head, headRepo, label, sender)
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/github-app", strings.NewReader(body))
	req.Header.Set("X-GitHub-Event", "pull_request")
	req.Header.Set("X-Hub-Signature-256", githubSign("app-secret", []byte(body)))
	rec := httptest.NewRecorder()
	require.NoError(t, e.s.HandleGitHubAppWebhook(echo.New().NewContext(req, rec)))
	require.Equal(t, http.StatusAccepted, rec.Code)
}

// The bowrain:draft label turns drafting on in the pull request's overlay,
// as the person who added it, and removing it turns drafting off. The check
// names who turned it on. Another label changes nothing.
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

	e.deliverLabel(t, "labeled", "documentation", "octocat")
	assert.Empty(t, drafting(), "another label changes nothing")

	e.deliverLabel(t, "labeled", primpact.DraftLabel, "octocat")
	assert.Equal(t, "github:octocat", drafting())

	e.s.announceShipGatesForProject(t.Context(), "proj1", "pr/7")
	checks := overlayChecks(e)
	require.NotEmpty(t, checks)
	last := checks[len(checks)-1]
	require.NotNil(t, last.Output)
	assert.Contains(t, last.Output.Summary, "turned on by github:octocat")
	assert.Equal(t, "2 blocks to draft", last.Output.Title)

	e.deliverLabel(t, "unlabeled", primpact.DraftLabel, "hubot")
	assert.Empty(t, drafting(), "removing the label turns drafting off")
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
	require.Equal(t, "github:maintainer", e.overlay7(t).DraftingBy())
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
	assert.Equal(t, "github:maintainer", e.overlay7(t).DraftingBy())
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
	assert.Equal(t, "github:maintainer", e.overlay7(t).DraftingBy(), "a label on the latest head does")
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
	assert.Equal(t, "github:maintainer", st.DraftingBy(), "a push to the base repository keeps drafting")
	assert.Empty(t, st.DraftingSuspended())
	assert.False(t, e.draftsNothing(t))
}
