package source

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// TestPull_FallsBackToTheLastKnownTranslations pins the levels a pull uses. A
// pull that reaches the server writes its translations and records them as the
// last known. A pull that cannot reach it writes the last known ones, through
// the same gate, and moves nothing it holds about the server. With nothing
// recorded it writes nothing and reports the source level. None of it is an
// error.
func TestPull_FallsBackToTheLastKnownTranslations(t *testing.T) {
	ctx := context.Background()
	p := newGateProject(t)
	p.serve(t, "msgs/en.json", "json", "nb", map[string][]model.Run{
		"saved": {model.TextR("Lagret i {path}")},
		"done":  {model.TextR("Ferdig")},
	})
	lastKnown := filepath.Join(t.TempDir(), "cache", "last-known.json.gz")
	opts := venueconn.PullOptions{Locales: []model.LocaleID{"nb"}, LastKnown: lastKnown}

	t.Run("with nothing recorded, an unreachable server leaves the source", func(t *testing.T) {
		p.down.Store(true)
		defer func() { p.down.Store(false) }()
		res, err := p.conn.Pull(ctx, opts)
		require.NoError(t, err)
		assert.Equal(t, venueconn.LevelSource, res.Level)
		assert.Contains(t, res.LevelReason, "could not be reached")
		assert.NoFileExists(t, filepath.Join(p.root, "msgs", "nb.json"))
	})

	res, err := p.conn.Pull(ctx, opts)
	require.NoError(t, err)
	assert.Equal(t, venueconn.LevelLive, res.Level)
	assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
	require.FileExists(t, lastKnown, "a pull that reached the server records what it brought")
	position := p.conn.refs.Ref("main").Content

	t.Run("an unreachable server leaves the last known translations", func(t *testing.T) {
		require.NoError(t, os.Remove(filepath.Join(p.root, "msgs", "nb.json")))
		p.down.Store(true)
		defer func() { p.down.Store(false) }()
		res, err := p.conn.Pull(ctx, opts)
		require.NoError(t, err)
		assert.Equal(t, venueconn.LevelLastKnown, res.Level)
		assert.Contains(t, res.LevelReason, "last pull that reached it")
		assert.JSONEq(t, `{"saved": "Lagret i {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
		assert.Equal(t, position, p.conn.refs.Ref("main").Content, "the position does not move")
	})

	t.Run("another branch of the checkout keeps its own last known file", func(t *testing.T) {
		assert.NotEqual(t, p.conn.lastKnownPath("", ""), (&Connector{project: p.conn.project, stream: "feature/x"}).lastKnownPath("", ""))
		assert.Equal(t, "feature%2Fx.json.gz", filepath.Base((&Connector{project: p.conn.project, stream: "feature/x"}).lastKnownPath("", "")))
	})

	t.Run("a server that refuses is an error, not an outage", func(t *testing.T) {
		p.status.Store(http.StatusUnauthorized)
		defer func() { p.status.Store(0) }()
		_, err := p.conn.Pull(ctx, opts)
		require.Error(t, err)
	})
}

// testOwner is the owner the last known file tests read and write for.
var testOwner = lastKnownOwner{Server: "https://bowrain.example", Project: "proj123", Stream: "main"}

func lastKnownBlock(name, nb string) apiclient.SyncBlock {
	return apiclient.SyncBlock{ItemName: "msgs/en.json", Name: name, SourceText: name, Targets: map[string][]apiclient.SyncSegment{
		"nb": {{ID: "0", Runs: []apiclient.SyncRun{{Text: &apiclient.SyncTextRun{Text: nb}}}}},
	}}
}

// TestLastKnown_BelongsToOneOwner pins that a last known file is read and
// written only for the server, project and stream that wrote it. A file of
// another branch, or copied from another project, is no fallback, and a pull
// that records over one replaces it rather than merging with it.
func TestLastKnown_BelongsToOneOwner(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		other lastKnownOwner
	}{
		{name: "another stream", other: lastKnownOwner{Server: testOwner.Server, Project: testOwner.Project, Stream: "feature/x"}},
		{name: "another project", other: lastKnownOwner{Server: testOwner.Server, Project: "proj999", Stream: testOwner.Stream}},
		{name: "another server", other: lastKnownOwner{Server: "https://elsewhere.example", Project: testOwner.Project, Stream: testOwner.Stream}},
	} {
		t.Run(tc.name+"'s file is not read", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "lk.json.gz")
			require.NoError(t, recordLastKnown(path, tc.other, []apiclient.SyncBlock{lastKnownBlock("a", "fremmed")}, []string{"nb"}, now))
			lk, err := readLastKnown(path, testOwner)
			require.NoError(t, err)
			assert.Nil(t, lk)
		})
		t.Run("a write over "+tc.name+"'s file replaces it", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "lk.json.gz")
			require.NoError(t, recordLastKnown(path, tc.other, []apiclient.SyncBlock{lastKnownBlock("a", "fremmed")}, []string{"nb"}, now))
			require.NoError(t, recordLastKnown(path, testOwner, []apiclient.SyncBlock{lastKnownBlock("b", "egen")}, []string{"nb"}, now))
			lk, err := readLastKnown(path, testOwner)
			require.NoError(t, err)
			require.NotNil(t, lk)
			require.Len(t, lk.Blocks, 1, "nothing of the other owner's file is merged")
			assert.Equal(t, "b", lk.Blocks[0].Name)
		})
	}
}

// TestRecordLastKnown_MergesLanguagesAndBlocks pins what the last known file
// keeps: a newer translation replaces the one of its language, one the server no
// longer has goes out, and every language the pull did not ask for and every
// block it was not sent stays.
func TestRecordLastKnown_MergesLanguagesAndBlocks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lk.json.gz")
	seg := func(text string) []apiclient.SyncSegment {
		return []apiclient.SyncSegment{{ID: "0", Runs: []apiclient.SyncRun{{Text: &apiclient.SyncTextRun{Text: text}}}}}
	}
	block := func(name, nb, ja string) apiclient.SyncBlock {
		b := apiclient.SyncBlock{ItemName: "msgs/en.json", Name: name, SourceText: name, Targets: map[string][]apiclient.SyncSegment{}}
		if nb != "" {
			b.Targets["nb"] = seg(nb)
		}
		if ja != "" {
			b.Targets["ja"] = seg(ja)
		}
		return b
	}
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	require.NoError(t, recordLastKnown(path, testOwner, []apiclient.SyncBlock{block("a", "en", "ichi"), block("b", "to", ""), block("d", "fire", ""), block("e", "fem", "go")}, []string{"nb", "ja"}, now))
	require.NoError(t, recordLastKnown(path, testOwner, []apiclient.SyncBlock{block("a", "ein", ""), block("c", "tre", ""), block("d", "", ""), block("e", "", "")}, []string{"nb"}, now.Add(time.Hour)))

	lk, err := readLastKnown(path, testOwner)
	require.NoError(t, err)
	require.NotNil(t, lk)
	assert.Equal(t, now.Add(time.Hour), lk.Saved)
	got := map[string]string{}
	for _, b := range lk.Blocks {
		for loc, segs := range b.Targets {
			got[b.Name+"/"+loc] = segs[0].Runs[0].Text.Text
		}
	}
	assert.Equal(t, map[string]string{"a/nb": "ein", "a/ja": "ichi", "b/nb": "to", "c/nb": "tre", "e/ja": "go"}, got)

	missing, err := readLastKnown(filepath.Join(t.TempDir(), "none.json.gz"), testOwner)
	require.NoError(t, err)
	assert.Nil(t, missing, "no file is no translations, and no error")
}

// TestUnreachable pins which failures a pull falls back on: no answer, or
// the server failing. A refusal is an answer.
func TestUnreachable(t *testing.T) {
	assert.True(t, unreachable(&url.Error{Op: "Get", URL: "http://x", Err: errors.New("connection refused")}))
	assert.True(t, unreachable(fmt.Errorf("pull: %w", apiclient.NewStatusError("pull", http.StatusBadGateway, nil))))
	assert.False(t, unreachable(apiclient.NewStatusError("pull", http.StatusUnauthorized, nil)))
	assert.False(t, unreachable(errors.New("decode pull response: unexpected EOF")))
}

// TestPull_LastKnownGoesThroughTheGate pins that a pull from the last known
// translations writes through the same gate as a live one: a translation the
// gate holds is recorded with the rest and is held again, so the file keeps
// its source.
func TestPull_LastKnownGoesThroughTheGate(t *testing.T) {
	ctx := context.Background()
	p := newGateProject(t)
	p.serve(t, "msgs/en.json", "json", "nb", map[string][]model.Run{
		"saved": {model.TextR("Lagret")},
		"done":  {model.TextR("Ferdig")},
	})
	opts := venueconn.PullOptions{Locales: []model.LocaleID{"nb"}, LastKnown: filepath.Join(t.TempDir(), "last-known.json.gz")}

	res, err := p.conn.Pull(ctx, opts)
	require.NoError(t, err)
	require.Len(t, res.Held, 1)

	require.NoError(t, os.Remove(filepath.Join(p.root, "msgs", "nb.json")))
	p.down.Store(true)
	res, err = p.conn.Pull(ctx, opts)
	require.NoError(t, err)
	assert.Equal(t, venueconn.LevelLastKnown, res.Level)
	assert.JSONEq(t, `{"saved": "Saved to {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"),
		"the held translation in the last known file is not written")
	require.Len(t, res.Held, 1)
	assert.Equal(t, "saved", res.Held[0].Block)
	assert.Equal(t, gatePlaceholders, res.Held[0].Rule)
}

// TestPull_LastKnownNeedsNoVoice pins that a pull writes the last known
// translations on a machine whose store does not hold the voice profile the
// recipe binds: a fresh runner, with the server that shares the context down.
// The pull's gate needs no voice, so the translations are written, the gate
// still holds an unsound one, and the result says the voice was not there.
func TestPull_LastKnownNeedsNoVoice(t *testing.T) {
	ctx := context.Background()
	p := newGateProject(t)
	p.serve(t, "msgs/en.json", "json", "nb", map[string][]model.Run{
		"saved": {model.TextR("Lagret")},
		"done":  {model.TextR("Ferdig")},
	})
	opts := venueconn.PullOptions{Locales: []model.LocaleID{"nb"}, LastKnown: filepath.Join(t.TempDir(), "last-known.json.gz")}
	res, err := p.conn.Pull(ctx, opts)
	require.NoError(t, err)
	assert.Empty(t, res.LevelReason, "a pull whose voice is unbound checks every write")

	p.conn.project.Recipe.Defaults.Voice = &coreproj.VoiceBinding{Profile: "neokapi-documentation"}
	require.NoError(t, p.conn.project.Save())
	require.NoError(t, os.Remove(filepath.Join(p.root, "msgs", "nb.json")))
	p.down.Store(true)
	res, err = p.conn.Pull(ctx, opts)
	require.NoError(t, err)
	assert.Equal(t, venueconn.LevelLastKnown, res.Level)
	assert.Contains(t, res.LevelReason, "the voice profile was not available")
	assert.JSONEq(t, `{"saved": "Saved to {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
	require.Len(t, res.Held, 1)
	assert.Equal(t, gatePlaceholders, res.Held[0].Rule)
}
