package server

import (
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/primpact"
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
