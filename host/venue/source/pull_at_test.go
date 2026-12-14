package source

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// TestPull_AtATagWritesItsTranslations pins the pinned level. A pull at a
// release tag writes the translations the tag holds, through the same gate as
// a live pull, and moves nothing the checkout holds about the stream. The next
// live pull writes the live translations again. A server too old to know a
// pull at a tag serves the live stream, and the pull refuses it rather than
// writing the live translations as the tag's.
func TestPull_AtATagWritesItsTranslations(t *testing.T) {
	ctx := context.Background()
	p := newGateProject(t)
	p.serve(t, "msgs/en.json", "json", "nb", map[string][]model.Run{
		"saved": {model.TextR("Lagret")}, // drops {path}: the gate holds it
		"done":  {model.TextR("Fullført")},
	})
	p.tagged["v1.0"], p.served = p.served, nil
	p.serve(t, "msgs/en.json", "json", "nb", map[string][]model.Run{
		"saved": {model.TextR("Lagret i {path}")},
		"done":  {model.TextR("Ferdig")},
	})
	nb := []model.LocaleID{"nb"}

	res, err := p.conn.Pull(ctx, venueconn.PullOptions{Locales: nb})
	require.NoError(t, err)
	require.Equal(t, venueconn.LevelLive, res.Level)
	position := p.conn.refs.Ref("main").Content
	require.NotZero(t, position)
	liveKnown := p.conn.lastKnownPath("", "")
	require.FileExists(t, liveKnown)

	res, err = p.conn.Pull(ctx, venueconn.PullOptions{Locales: nb, At: "v1.0"})
	require.NoError(t, err)
	assert.Equal(t, venueconn.LevelPinned, res.Level)
	assert.Contains(t, res.LevelReason, "v1.0")
	assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Fullført"}`, p.read(t, "msgs/nb.json"),
		"the tag's translations are written; the gate holds the one that drops a placeholder, and its key keeps what the file held")
	require.Len(t, res.Held, 1)
	assert.Equal(t, position, p.conn.refs.Ref("main").Content, "the position does not move")
	assert.FileExists(t, p.conn.lastKnownPath("", "v1.0"), "the tag's translations are its last known ones")
	assert.Equal(t, "v1.0", p.conn.cache.PinnedAt["main"])

	t.Run("an unreachable server leaves the tag's last known translations", func(t *testing.T) {
		p.down.Store(true)
		defer func() { p.down.Store(false) }()
		res, err := p.conn.Pull(ctx, venueconn.PullOptions{Locales: nb, At: "v1.0"})
		require.NoError(t, err)
		assert.Equal(t, venueconn.LevelLastKnown, res.Level)
		assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Fullført"}`, p.read(t, "msgs/nb.json"))
	})

	t.Run("another tag has no last known translations of its own", func(t *testing.T) {
		p.down.Store(true)
		defer func() { p.down.Store(false) }()
		res, err := p.conn.Pull(ctx, venueconn.PullOptions{Locales: nb, At: "v0.9"})
		require.NoError(t, err)
		assert.Equal(t, venueconn.LevelSource, res.Level)
	})

	t.Run("a tag the server lacks is an error", func(t *testing.T) {
		_, err := p.conn.Pull(ctx, venueconn.PullOptions{Locales: nb, At: "v9"})
		require.Error(t, err)
	})

	t.Run("a server that ignores the tag is refused", func(t *testing.T) {
		p.ignoresAt.Store(true)
		defer func() { p.ignoresAt.Store(false) }()
		_, err := p.conn.Pull(ctx, venueconn.PullOptions{Locales: nb, At: "v1.0"})
		require.ErrorContains(t, err, "newer Bowrain server")
		assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Fullført"}`, p.read(t, "msgs/nb.json"))
	})

	// The next live pull writes the live translations again, though the
	// server has sent them all before.
	res, err = p.conn.Pull(ctx, venueconn.PullOptions{Locales: nb})
	require.NoError(t, err)
	assert.Equal(t, venueconn.LevelLive, res.Level)
	assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
	assert.Empty(t, p.conn.cache.PinnedAt)
	assert.Equal(t, "main.json.gz", filepath.Base(liveKnown))
}
