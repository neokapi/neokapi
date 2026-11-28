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

	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// recipeChangeVenue serves one pending recipe change, setting the brand
// coordinate, and records the changes the pull settles.
func recipeChangeVenue(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var settled []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/recipe-changes"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"id":"rc1","path":"defaults.coordinates.brand","value":"acme"}]`))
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
	srv, settled := recipeChangeVenue(t)
	proj, _ := newServerProject(t, &bproject.ServerSpec{URL: srv.URL + "/acme/proj123"}, nil)
	c := &BowrainSourceConnector{
		project: proj,
		client:  apiclient.NewWorkspaceBowrainClient(srv.URL, "acme", "proj123", "token"),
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
	srv, settled := recipeChangeVenue(t)
	proj, _ := newServerProject(t, &bproject.ServerSpec{URL: srv.URL + "/acme/proj123"}, nil)
	c := &BowrainSourceConnector{
		project: proj,
		client:  apiclient.NewWorkspaceBowrainClient(srv.URL, "acme", "proj123", "token"),
	}
	broken := []byte("version: [\n")
	require.NoError(t, os.WriteFile(proj.RecipePath(), broken, 0o644))

	out := c.applyPendingRecipeChanges(t.Context())
	require.Len(t, out, 1)
	assert.False(t, out[0].Applied)
	require.Error(t, out[0].Err)
	assert.Contains(t, out[0].Err.Error(), "write recipe")
	assert.Empty(t, settled(), "a change the recipe does not hold is not settled")

	got, err := os.ReadFile(proj.RecipePath())
	require.NoError(t, err)
	assert.Equal(t, broken, got)
}
