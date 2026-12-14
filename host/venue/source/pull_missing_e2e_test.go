//go:build e2e

package source

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// The server drafts the French catalog and a pull writes it. The file is then
// deleted, as a clean build directory or a `git clean` deletes a target the
// repository does not track, and nothing on the server changes. The next pull
// writes the file again with the translations the server holds.
func TestPullE2E_APullWritesATargetDeletedSinceTheLastPull(t *testing.T) {
	s := newE2ESession(t)
	c := s.checkout(t)
	up(t, c)
	s.push(t, c)

	resp := s.call(t, http.MethodPost, "/api/v1/"+s.ws+"/"+s.pid+"/actions/main/pseudo-translate?item="+url.QueryEscape(arbSource),
		`{"target_locale":"fr"}`)
	require.Equal(t, http.StatusOK, resp.code, resp.body)

	_, err := c.Pull(context.Background(), venueconn.PullOptions{})
	require.NoError(t, err)
	target := filepath.Join(c.project.Root, "l10n", "app_fr.arb")
	pulled, err := os.ReadFile(target)
	require.NoError(t, err)

	require.NoError(t, os.Remove(target))
	res, err := c.Pull(context.Background(), venueconn.PullOptions{})
	require.NoError(t, err)

	again, err := os.ReadFile(target)
	require.NoError(t, err, "the pull writes the deleted target again")
	assert.Equal(t, string(pulled), string(again), "with the translations the server holds")
	assert.Equal(t, 1, res.FilesWritten)
}
