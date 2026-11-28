package commands

import (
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
			t.Setenv("BOWRAIN_CONFIG_DIR", t.TempDir())
			t.Setenv("BOWRAIN_AUTH_TOKEN", "signed-in-token")
			t.Setenv("BOWRAIN_SERVER_URL", srv.URL)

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
	assert.Contains(t, err.Error(), "set bowrain.url in it to https://bowrain.example/acme/claimed")
	got, err := os.ReadFile(proj.RecipePath())
	require.NoError(t, err)
	assert.Equal(t, broken, got)
}
