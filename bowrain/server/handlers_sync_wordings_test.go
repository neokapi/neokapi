package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host/venue/client"
)

func TestSyncWordings(t *testing.T) {
	srv, token := newTestServer(t)
	ts := httptest.NewServer(srv.GetEcho())
	t.Cleanup(ts.Close)
	ctx := t.Context()
	pid := createProject(t, srv, token)
	b := model.NewBlock("save", "Save")
	b.Name, b.Translatable = "save", true
	b.SetTargetText("nb", "Lagre")
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "main", "en.json", []*model.Block{b}))
	asked := func(wordings ...string) []venue.AskedWording {
		var out []venue.AskedWording
		for _, w := range wordings {
			out = append(out, venue.AskedWording{Item: "en.json", Unit: "save", Hash: venue.WordingHash(w)})
		}
		return out
	}

	for name, c := range map[string]*client.Client{
		"a project of a workspace": client.NewWorkspaceClient(ts.URL, "test", pid, token),
		"a project by its id":      client.NewProjectBearerClient(ts.URL, pid, token),
	} {
		t.Run(name, func(t *testing.T) {
			never, known, err := c.NeverHad(ctx, "nb", asked("Lagre", "Ta vare p\u00e5"))
			require.NoError(t, err)
			assert.True(t, known)
			assert.Equal(t, []bool{false, true}, never)

			never, known, err = c.NeverHad(ctx, "nb", nil)
			require.NoError(t, err)
			assert.True(t, known)
			assert.Empty(t, never)
		})
	}

	t.Run("a text named as a pull names it", func(t *testing.T) {
		c := client.NewWorkspaceClient(ts.URL, "test", pid, token)
		pulled, err := c.Pull(ctx, 0, []string{"nb"}, 100)
		require.NoError(t, err)
		require.Len(t, pulled.Blocks, 1)
		// Only the named text has these words, as its source.
		never, _, err := c.NeverHad(ctx, "nb", []venue.AskedWording{
			{Item: pulled.Blocks[0].ItemName, Unit: pulled.Blocks[0].Unit, Hash: venue.WordingHash("Save")},
			{Item: "en.json", Unit: "another", Hash: venue.WordingHash("Save")},
		})
		require.NoError(t, err)
		assert.Equal(t, []bool{false, true}, never)
	})

	t.Run("each text by itself, on its stream", func(t *testing.T) {
		other := model.NewBlock("other", "Keep")
		other.Name, other.Translatable = "other", true
		other.SetTargetText("nb", "Ta vare p\u00e5")
		require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, pid, "main", "b.json", []*model.Block{other}))
		never, known, err := client.NewWorkspaceClient(ts.URL, "test", pid, token).NeverHadHere(ctx, "nb", asked("Lagre", "Ta vare p\u00e5"))
		require.NoError(t, err)
		assert.True(t, known)
		assert.Equal(t, []bool{false, true}, never, "another text has it")
	})

	t.Run("more than one request holds", func(t *testing.T) {
		many := asked(make([]string, venue.MaxAskedWordings)...)
		never, _, err := client.NewWorkspaceClient(ts.URL, "test", pid, token).NeverHad(ctx, "nb", append(many, asked("Lagre", "Ny")...))
		require.NoError(t, err)
		require.Len(t, never, venue.MaxAskedWordings+2)
		assert.Equal(t, []bool{false, true}, never[venue.MaxAskedWordings:])
	})

	t.Run("refused", func(t *testing.T) {
		_, _, err := client.NewWorkspaceClient(ts.URL, "test", pid, token).NeverHad(ctx, "", asked("Lagre"))
		require.ErrorContains(t, err, "language is required")

		_, _, err = client.NewWorkspaceClient(ts.URL, "test", pid, token).NeverHad(ctx, "nb", []venue.AskedWording{{Item: "en.json", Unit: "save", Hash: "Lagre"}})
		require.ErrorContains(t, err, "named by its hash")

		_, _, err = client.NewWorkspaceClient(ts.URL, "test", pid, "no-such-token").NeverHad(ctx, "nb", asked("Lagre"))
		var se *client.StatusError
		require.ErrorAs(t, err, &se)
		assert.Equal(t, http.StatusUnauthorized, se.StatusCode)
	})
}
