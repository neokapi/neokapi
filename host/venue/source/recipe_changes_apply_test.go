package source

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// brandChange is one pending recipe change, setting the brand coordinate.
const brandChange = `[{"id":"rc1","path":"defaults.coordinates.brand","value":"acme"}]`

// recipeChangeVenue serves changes, a JSON list of pending recipe changes,
// and records the changes the pull settles.
func recipeChangeVenue(t *testing.T, changes string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var settled []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/recipe-changes"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(changes))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/applied"):
			mu.Lock()
			settled = append(settled, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), settled...)
	}
}

// A venue recipe change is applied to the recipe as it stands, so an edit
// made to the recipe after the pull's project was loaded is kept beside it,
// and the change is settled on the venue once the recipe holds it.
func TestPendingRecipeChangesKeepAnEditMadeSinceTheLoad(t *testing.T) {
	srv, settled := recipeChangeVenue(t, brandChange)
	proj, _ := newServerProject(t, &bproject.ServerSpec{URL: srv.URL + "/acme/proj123"}, nil)
	c := &Connector{
		project: proj,
		client:  apiclient.NewWorkspaceClient(srv.URL, "acme", "proj123", "token"),
	}

	path := proj.RecipePath()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append([]byte("# edited by hand\n"), data...), 0o644))

	out := c.applyPendingRecipeChanges(t.Context())
	require.Len(t, out, 1)
	assert.True(t, out[0].Applied, "outcome: %+v", out[0])
	require.NoError(t, out[0].Err)

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(got), "# edited by hand")
	assert.Contains(t, string(got), "brand: acme")
	assert.Len(t, settled(), 1)
}

// A recipe the change cannot be written into leaves the venue's change
// pending: nothing is settled, and the outcome names the failure.
func TestPendingRecipeChangesStayPendingWhenTheRecipeCannotBeWritten(t *testing.T) {
	srv, settled := recipeChangeVenue(t, brandChange)
	proj, _ := newServerProject(t, &bproject.ServerSpec{URL: srv.URL + "/acme/proj123"}, nil)
	c := &Connector{
		project: proj,
		client:  apiclient.NewWorkspaceClient(srv.URL, "acme", "proj123", "token"),
	}
	broken := []byte("version: [\n")
	require.NoError(t, os.WriteFile(proj.RecipePath(), broken, 0o644))

	out := c.applyPendingRecipeChanges(t.Context())
	require.Len(t, out, 1)
	assert.False(t, out[0].Applied)
	require.Error(t, out[0].Err)
	assert.Contains(t, out[0].Err.Error(), "write kapi.yaml")
	assert.Empty(t, settled(), "a change the recipe does not hold is not settled")

	got, err := os.ReadFile(proj.RecipePath())
	require.NoError(t, err)
	assert.Equal(t, broken, got)
}

// Each venue change is applied on its own: one the recipe cannot take is
// reported and stays pending, one that disagrees with the recipe is reported
// as a conflict, and the changes after them still apply and are settled.
func TestOnePendingRecipeChangeDoesNotBlockTheOthers(t *testing.T) {
	srv, settled := recipeChangeVenue(t, `[
		{"id":"rc1","path":"defaults.no_such_field","value":"x"},
		{"id":"rc2","path":"defaults.coordinates.brand","value":"acme"},
		{"id":"rc3","path":"defaults.coordinates.brand","value":"northwind"},
		{"id":"rc4","path":"defaults.coordinates.market","value":"nordics"}
	]`)
	proj, _ := newServerProject(t, &bproject.ServerSpec{URL: srv.URL + "/acme/proj123"}, nil)
	c := &Connector{
		project: proj,
		client:  apiclient.NewWorkspaceClient(srv.URL, "acme", "proj123", "token"),
	}

	out := c.applyPendingRecipeChanges(t.Context())
	require.Len(t, out, 4)
	require.Error(t, out[0].Err, "an unsettable path is reported")
	assert.False(t, out[0].Applied)
	assert.True(t, out[1].Applied, "outcome: %+v", out[1])
	assert.Equal(t, "acme", out[2].Conflict, "a later change that disagrees with an earlier one is a conflict")
	assert.False(t, out[2].Applied)
	assert.True(t, out[3].Applied, "outcome: %+v", out[3])

	got, err := os.ReadFile(proj.RecipePath())
	require.NoError(t, err)
	assert.Contains(t, string(got), "brand: acme")
	assert.Contains(t, string(got), "market: nordics")
	assert.Equal(t, []string{
		"/api/v1/acme/projects/proj123/recipe-changes/rc2/applied",
		"/api/v1/acme/projects/proj123/recipe-changes/rc4/applied",
	}, settled(), "only the changes the recipe holds are settled")
}

// A pull brings the languages a change added and removed into a kapi.yaml
// that was edited too, and keeps the languages added here. Where the venue
// does not say what the change started from, a language only the recipe has
// is reported and nothing is written.
func TestPendingTargetLanguagesJoinTheOnesAddedHere(t *testing.T) {
	for name, tc := range map[string]struct {
		mine, value, was string
		want             string
		conflict         string
	}{
		"the recipe holds what the venue had": {mine: "[de]", was: `["de"]`, value: `["fr","de"]`, want: "[fr, de]"},
		"a language added on each side":       {mine: "[de, es]", was: `["de"]`, value: `["de","fr"]`, want: "[de, es, fr]"},
		"one removed there, one added here":   {mine: "[de, fr, es]", was: `["de","fr"]`, value: `["de"]`, want: "[de, es]"},
		"a change the recipe holds already":   {mine: "[de, fr, es]", was: `["de"]`, value: `["de","fr"]`, want: "[de, fr, es]"},
		"no word of what the venue had":       {mine: "[de]", value: `["de","fr"]`, want: "[de, fr]"},
		"no word, and a language of its own":  {mine: "[de, es]", value: `["de","fr"]`, want: "[de, es]", conflict: "de, es"},
	} {
		t.Run(name, func(t *testing.T) {
			change := `[{"id":"rc1","path":"defaults.target_languages","value":` + tc.value
			if tc.was != "" {
				change += `,"was":` + tc.was
			}
			srv, settled := recipeChangeVenue(t, change+"}]")
			proj, _ := newServerProject(t, &bproject.ServerSpec{URL: srv.URL + "/acme/proj123"}, nil)
			c := &Connector{
				project: proj,
				client:  apiclient.NewWorkspaceClient(srv.URL, "acme", "proj123", "token"),
			}
			_, err := project.Edit(t.Context(), proj.RecipePath(), project.LoadOptions{SkipRequiresCheck: true}, func(p *project.KapiProject) error {
				p.Defaults.TargetLanguages = nil
				for l := range strings.SplitSeq(strings.Trim(tc.mine, "[]"), ", ") {
					p.Defaults.TargetLanguages = append(p.Defaults.TargetLanguages, model.LocaleID(l))
				}
				return nil
			})
			require.NoError(t, err)

			out := c.applyPendingRecipeChanges(t.Context())
			require.Len(t, out, 1)
			require.NoError(t, out[0].Err)
			assert.Equal(t, tc.conflict, out[0].Conflict)
			assert.Equal(t, tc.conflict == "", out[0].Applied)
			assert.Len(t, settled(), map[bool]int{true: 1}[tc.conflict == ""])

			got, err := project.LoadWithOptions(proj.RecipePath(), project.LoadOptions{SkipRequiresCheck: true})
			require.NoError(t, err)
			var languages []string
			for _, l := range got.Defaults.TargetLanguages {
				languages = append(languages, string(l))
			}
			assert.Equal(t, tc.want, "["+strings.Join(languages, ", ")+"]")
		})
	}
}

// A dry run writes no file, kapi.yaml included, and the change keeps waiting
// for the pull that does.
func TestADryRunLeavesPendingRecipeChangesWaiting(t *testing.T) {
	srv, settled := recipeChangeVenue(t, brandChange)
	conn := scopeConnector(t, srv, "proj123")
	conn.client = apiclient.NewWorkspaceClient(srv.URL, "acme", "proj123", "token")
	path := conn.project.RecipePath()
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	_, _ = conn.Pull(t.Context(), venueconn.PullOptions{DryRun: true})
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
	assert.Empty(t, settled())

	_, _ = conn.Pull(t.Context(), venueconn.PullOptions{})
	after, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(after), "brand: acme")
	assert.Len(t, settled(), 1)
}
