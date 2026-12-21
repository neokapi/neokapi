package project

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func setVenueConvergeIn(t *testing.T, recipe, value string) (string, bool, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kapi.yaml")
	require.NoError(t, os.WriteFile(path, []byte(recipe), 0o600))
	raw, err := json.Marshal(value)
	require.NoError(t, err)
	var changed bool
	_, err = Edit(context.Background(), path, LoadOptions{SkipRequiresCheck: true}, func(p *KapiProject) error {
		var serr error
		changed, serr = SetField(p, "acme.converge", raw)
		return serr
	})
	data, rerr := os.ReadFile(path)
	require.NoError(t, rerr)
	return string(data), changed, err
}

// A converge policy set on the venue reaches the recipe through a pull, in
// the venue's own block, and the rest of the block stays as written.
func TestSetFieldWritesTheVenueConvergePolicy(t *testing.T) {
	registerVenue(t, "acme")

	t.Run("replaces the value the block holds", func(t *testing.T) {
		got, changed, err := setVenueConvergeIn(t, "version: v1\nacme:\n  url: https://acme.example/ws/proj # the venue\n  converge: on-push\n", "manual")
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Contains(t, got, "converge: manual")
		assert.Contains(t, got, "url: https://acme.example/ws/proj # the venue")
		assert.NotContains(t, got, "on-push")
	})

	t.Run("adds the key to a block without one", func(t *testing.T) {
		got, changed, err := setVenueConvergeIn(t, "version: v1\nacme:\n  url: https://acme.example/ws/proj\n", "manual")
		require.NoError(t, err)
		assert.True(t, changed)
		var p KapiProject
		require.NoError(t, yaml.Unmarshal([]byte(got), &p))
		venue, ok := p.Venue()
		require.True(t, ok)
		assert.Equal(t, "manual", venue.Converge)
		assert.Equal(t, "https://acme.example/ws/proj", venue.URL)
	})

	t.Run("reports no change for the value it holds", func(t *testing.T) {
		_, changed, err := setVenueConvergeIn(t, "version: v1\nacme:\n  url: https://acme.example/ws/proj\n  converge: manual\n", "manual")
		require.NoError(t, err)
		assert.False(t, changed)
	})

	t.Run("refuses an empty value", func(t *testing.T) {
		_, _, err := setVenueConvergeIn(t, "version: v1\nacme:\n  url: https://acme.example/ws/proj\n", "")
		require.Error(t, err)
	})
}

// Without a registered venue the path names nothing the recipe can hold.
func TestSetFieldRefusesConvergeWithoutAVenue(t *testing.T) {
	registerVenue(t, "acme")
	raw, err := json.Marshal("manual")
	require.NoError(t, err)
	_, err = SetField(&KapiProject{}, "server.converge", raw)
	require.ErrorContains(t, err, "unknown or unsettable path")
}
