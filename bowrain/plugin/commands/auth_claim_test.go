package commands

import (
	"bytes"
	"cmp"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/venue/project"
)

// `kapi auth claim` with no token argument sends the sync state's claim token
// only to the server it was issued by: a sync state that records no server,
// or records another than the one the person is signed in to, sends nothing.
func TestAuthClaimSendsTheCachedTokenOnlyToItsServer(t *testing.T) {
	for _, tc := range []struct {
		name     string
		recorded func(signedIn string) string
		want     string
	}{
		{"no server recorded", func(string) string { return "" }, "records no server it was issued by"},
		{"another server recorded", func(string) string { return "https://issuer.example" }, "was issued by https://issuer.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()
			t.Setenv("KAPI_SERVER_CONFIG_DIR", t.TempDir())
			t.Setenv("KAPI_SERVER_TOKEN", "signed-in-token")
			t.Setenv("KAPI_SERVER_URL", srv.URL)

			root := t.TempDir()
			proj, err := project.InitProject(t.Context(), root, &project.Recipe{
				Defaults: coreproj.Defaults{SourceLanguage: "en"},
				Server:   &project.ServerSpec{URL: srv.URL + "/projects/proj123"},
			})
			require.NoError(t, err)
			cache := project.LoadSyncCache(proj.Layout)
			cache.ClaimToken = "clm_issued_elsewhere"
			cache.ServerURL = tc.recorded(srv.URL)
			require.NoError(t, cache.Save(proj.Layout))

			t.Setenv("KAPI_NO_PROJECT", "1")
			cmd := &cobra.Command{Use: "claim", RunE: authClaimCmd.RunE, SilenceUsage: true, SilenceErrors: true}
			addProjectFlag(cmd)
			cmd.SetArgs([]string{"-p", root})
			err = cmd.Execute()
			require.ErrorContains(t, err, tc.want)
			assert.Zero(t, requests.Load(), "nothing reached the signed-in server")
		})
	}
}

// A project claimed in a browser has spent the token its checkout holds. The
// command connects the checkout when the project is in one of the person's
// workspaces, and says what to do when it is in none. The checkout keeps its
// token whenever the command fails.
func TestAuthClaimConnectsACheckoutWhoseProjectIsClaimed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int    // 400 when not given
		refusal string // the server's error for the claim
		holds   bool   // the person's workspace holds the project
		want    string // the error, empty when the command connects the checkout
	}{
		{name: "by this person", refusal: "invalid claim token", holds: true},
		{name: "by someone else, or deleted", refusal: "invalid claim token", want: "none of your workspaces on"},
		{name: "by this person, and the claim expired before it finished", refusal: "claim token expired", holds: true},
		{name: "expired and never claimed", refusal: "claim token expired", want: "or its claim has expired, and none of your workspaces on"},
		{name: "by someone else, just now", status: http.StatusConflict, refusal: "project_claimed_by_another", want: "someone else has claimed this project. Ask them to add you to it"},
		// The token is not spent, so the project is not looked for.
		{name: "not claimed, and the person has no workspace", refusal: "no personal workspace found", holds: true, want: "no personal workspace found"},
		{name: "not claimed, for the server failed", status: http.StatusServiceUnavailable, refusal: "project_claim_failed", holds: true, want: "claim failed (HTTP 503)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "Bearer signed-in-token", r.Header.Get("Authorization"))
				switch r.URL.Path {
				case "/api/v1/projects/claim":
					w.WriteHeader(cmp.Or(tc.status, http.StatusBadRequest))
					_, _ = w.Write([]byte(`{"error":"` + tc.refusal + `"}`))
				case "/api/v1/workspaces":
					_, _ = w.Write([]byte(`[{"slug":"harbour"}]`))
				case "/api/v1/harbour/proj123":
					if !tc.holds {
						w.WriteHeader(http.StatusNotFound)
						_, _ = w.Write([]byte(`{"error":"project not found"}`))
						return
					}
					_, _ = w.Write([]byte(`{"context_key":"kapi-1"}`))
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			t.Setenv("KAPI_SERVER_CONFIG_DIR", t.TempDir())
			t.Setenv("KAPI_SERVER_TOKEN", "signed-in-token")
			t.Setenv("KAPI_SERVER_URL", srv.URL)
			t.Setenv("KAPI_NO_PROJECT", "1")

			root := t.TempDir()
			proj, err := project.InitProject(t.Context(), root, &project.Recipe{
				Defaults: coreproj.Defaults{SourceLanguage: "en"},
				Server:   &project.ServerSpec{URL: srv.URL + "/projects/proj123"},
			})
			require.NoError(t, err)
			cache := project.LoadSyncCache(proj.Layout)
			cache.StoreClaimToken(srv.URL, "proj123", "clm_spent")
			require.NoError(t, cache.Save(proj.Layout))

			cmd := &cobra.Command{Use: "claim", RunE: authClaimCmd.RunE, SilenceUsage: true, SilenceErrors: true}
			addProjectFlag(cmd)
			cmd.SetArgs([]string{"-p", root})
			var out bytes.Buffer
			cmd.SetOut(&out)
			err = cmd.Execute()

			now, lerr := project.Load(root)
			require.NoError(t, lerr)
			if tc.want != "" {
				require.ErrorContains(t, err, tc.want)
				assert.Equal(t, srv.URL+"/projects/proj123", now.Recipe.Server.URL, "the recipe is as it was")
				assert.Equal(t, "clm_spent", project.LoadSyncCache(proj.Layout).ClaimToken)
				return
			}
			require.NoError(t, err)
			assert.Contains(t, out.String(), "already claimed")
			assert.Equal(t, "harbour", now.Recipe.Server.Workspace())
			assert.Equal(t, "proj123", now.Recipe.Server.ProjectID())
			assert.Empty(t, project.LoadSyncCache(proj.Layout).ClaimToken)
		})
	}
}

// After a claim, the recipe's server URL is pointed at the claimed project
// in the recipe as it stands, so a change made to the recipe since the
// command loaded it is kept beside the new URL.
func TestPointRecipeAtClaimKeepsAChangeMadeSinceTheLoad(t *testing.T) {
	root := t.TempDir()
	proj, err := project.InitProject(t.Context(), root, &project.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en"},
		Server:   &project.ServerSpec{URL: "https://bowrain.example/projects/proj123"},
	})
	require.NoError(t, err)
	loaded, err := project.Load(proj.RecipePath())
	require.NoError(t, err)

	other, err := project.LoadRecipe(proj.RecipePath())
	require.NoError(t, err)
	other.Name = "renamed elsewhere"
	require.NoError(t, project.SaveRecipe(proj.RecipePath(), other))

	require.NoError(t, pointRecipeAtClaim(t.Context(), loaded.RecipePath(), loaded.Recipe.Server.ServerURL(), "acme", "claimed"))

	got, err := project.LoadRecipe(proj.RecipePath())
	require.NoError(t, err)
	assert.Equal(t, "renamed elsewhere", got.Name)
	assert.Equal(t, "https://bowrain.example/acme/claimed", got.Server.URL)
}

// A recipe the claimed URL cannot be written into fails the command, which
// says that the claim happened and what to put in the recipe by hand.
func TestPointRecipeAtClaimFailsLoudlyWhenTheRecipeCannotBeWritten(t *testing.T) {
	root := t.TempDir()
	proj, err := project.InitProject(t.Context(), root, &project.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en"},
		Server:   &project.ServerSpec{URL: "https://bowrain.example/projects/proj123"},
	})
	require.NoError(t, err)
	broken := []byte("version: [\n")
	require.NoError(t, os.WriteFile(proj.RecipePath(), broken, 0o644))

	err = pointRecipeAtClaim(t.Context(), proj.RecipePath(), "https://bowrain.example", "acme", "claimed")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the project is claimed on the server")
	assert.Contains(t, err.Error(), "set server.url in it to https://bowrain.example/acme/claimed")
	got, err := os.ReadFile(proj.RecipePath())
	require.NoError(t, err)
	assert.Equal(t, broken, got)
}
