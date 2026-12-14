package source

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// A pull writes faq/fr.json, and the file is deleted afterwards, as a clean
// build directory deletes a target the repository does not track. The server
// sends a translation once, so the next pull reads the feed from its start
// and writes the file again. A pull with every file in place, and a pull whose
// missing file has lost its source too, ask only for what changed.
func TestPull_WritesATargetDeletedSinceThePullThatWroteIt(t *testing.T) {
	ctx := context.Background()
	p := newUnwrittenProject(t)
	p.serve(t, "faq/en.json", map[string]string{"why": "Pourquoi donc ?"})
	target := filepath.Join(p.root, "faq", "fr.json")

	_, err := p.conn.Pull(ctx, venueconn.PullOptions{})
	require.NoError(t, err)
	written := p.read(t, "faq/fr.json")
	require.Contains(t, written, "Pourquoi donc ?")
	assert.Equal(t, []bproject.PulledFile{{File: "faq/fr.json", Item: "faq/en.json", Language: "fr"}},
		bproject.LoadSyncCache(p.conn.project.Layout).Pulled["main"], "the pull records the file it wrote")

	require.NoError(t, os.Remove(target))
	res, err := p.conn.Pull(ctx, venueconn.PullOptions{})
	require.NoError(t, err)
	assert.Equal(t, int64(0), p.asked[len(p.asked)-1], "the pull reads the feed from its start")
	assert.Equal(t, 1, res.FilesWritten)
	assert.Equal(t, written, p.read(t, "faq/fr.json"), "and writes the file again as it was")
	assert.Equal(t, int64(42), p.position(), "the position stands where the feed ends")

	t.Run("a pull with every file in place reads only what changed", func(t *testing.T) {
		_, err := p.conn.Pull(ctx, venueconn.PullOptions{})
		require.NoError(t, err)
		assert.Equal(t, int64(42), p.asked[len(p.asked)-1])
	})

	t.Run("a file whose source is gone too reads only what changed", func(t *testing.T) {
		require.NoError(t, os.Remove(target))
		require.NoError(t, os.Remove(filepath.Join(p.root, "faq", "en.json")))
		_, err := p.conn.Pull(ctx, venueconn.PullOptions{})
		require.NoError(t, err)
		assert.Equal(t, int64(42), p.asked[len(p.asked)-1])
	})
}

// A pull of one language reads the feed from its start for a missing file of
// that language only.
func TestPull_AMissingFileOfAnotherLanguageReadsOnlyWhatChanged(t *testing.T) {
	ctx := context.Background()
	p := newUnwrittenProject(t)
	p.conn.cache.RecordPulled("main", []string{"de"}, []bproject.PulledFile{{File: "faq/de.json", Item: "faq/en.json", Language: "de"}}, true)
	p.cursor = 42
	p.conn.refs.Consume("main", 42)

	_, err := p.conn.Pull(ctx, venueconn.PullOptions{Locales: nil})
	require.NoError(t, err)
	assert.Equal(t, int64(42), p.asked[len(p.asked)-1], "the recipe pulls French, and the missing file is German")
}
