//go:build e2e

package source

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// The server drafts the French catalog and a pull writes it. Then one original
// changes, so the server's translation of it is from an earlier original. The
// file has that translation already and a pull reports nothing. Once the file
// has none, a pull reports the one it did not write.
func TestPullE2E_ReportsAnEarlierTranslationOnlyWhereTheFileHasNone(t *testing.T) {
	s := newE2ESession(t)
	c := s.checkout(t)
	s.push(t, c)
	s.draftFrench(t)
	pull := func() *venueconn.PullResult {
		t.Helper()
		res, err := c.Pull(context.Background(), venueconn.PullOptions{})
		require.NoError(t, err)
		return res
	}
	require.Empty(t, pull().Held)

	source, target := filepath.Join(c.project.Root, arbSource), filepath.Join(c.project.Root, "l10n", "app_fr.arb")
	original, err := os.ReadFile(source)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(source, []byte(strings.Replace(string(original), "Goodbye now", "See you soon", 1)), 0o644))
	s.push(t, c)
	require.Equal(t, 1, s.grade(t, c, "farewell").staleCount, "the server's translation is from the earlier original")

	pulled, err := os.ReadFile(target)
	require.NoError(t, err)
	for range 2 {
		assert.Empty(t, pull().Held)
	}
	after, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, string(pulled), string(after))

	require.NoError(t, os.Remove(target))
	held := pull().Held
	require.Len(t, held, 1)
	assert.Equal(t, venueconn.HeldStale, held[0].Rule)
}
