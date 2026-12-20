package source

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host/venue/bundle"
)

// publishServed writes what the gate project's server holds as a bundle of
// one locale into dir, and returns the manifest digest.
func publishServed(t *testing.T, p *gateProject, dir, locale string) string {
	t.Helper()
	var recs []bundle.Record
	for _, sb := range p.served {
		recs = append(recs, bundle.Record{
			Item: sb.ItemName, Name: sb.Name, Unit: sb.Unit, SourceText: sb.SourceText,
			Source: sb.Source, SourceHash: sb.ContentHash, Target: sb.Targets[locale],
			Provenance: bundle.Provenance{Origin: bundle.OriginAI},
		})
	}
	obj, err := bundle.EncodeObject(recs)
	require.NoError(t, err)
	objDigest := bundle.Digest(obj)
	writeFile(t, filepath.Join(dir, bundle.ObjectKey(objDigest)), obj)
	body, digest, err := bundle.EncodeManifest(bundle.Manifest{
		Project: "proj123", Stream: "main",
		Locales: []bundle.LocaleSummary{{Locale: locale, Admitted: len(recs)}},
		Entries: []bundle.Entry{{Locale: locale, Object: objDigest, Size: int64(len(obj)), Records: len(recs)}},
	})
	require.NoError(t, err)
	writeFile(t, filepath.Join(dir, bundle.ManifestKey(digest)), body)
	ptr, err := bundle.EncodePointer(bundle.Pointer{Manifest: digest, Project: "proj123", Stream: "main", PublishedAt: time.Unix(1, 0).UTC()})
	require.NoError(t, err)
	writeFile(t, filepath.Join(dir, bundle.LatestKey("main")), ptr)
	return digest
}

func writeFile(t *testing.T, path string, body []byte) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, body, 0o644))
}

// TestPull_FromABundle pins a pull from a published bundle. It writes the
// bundle's translations through the same gate and writers as a live pull,
// reads nothing from the server (the connector has no server client, so any
// call would fail the test), and moves nothing the checkout holds about the
// stream. A delivery host that cannot be reached leaves the last bundle's
// translations, and a bundle that does not match its digest is an error.
func TestPull_FromABundle(t *testing.T) {
	ctx := context.Background()
	p := newGateProject(t)
	p.serve(t, "msgs/en.json", "json", "nb", map[string][]model.Run{
		"saved": {model.TextR("Lagret")}, // drops {path}: the gate holds it
		"done":  {model.TextR("Ferdig")},
	})
	dir := t.TempDir()
	digest := publishServed(t, p, dir, "nb")

	var down atomic.Bool
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		http.ServeFile(w, r, filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(r.URL.Path, "/b/"))))
	}))
	defer cdn.Close()
	pointer := cdn.URL + "/b/" + bundle.LatestKey("main")

	conn := &Connector{
		app: p.conn.app, project: p.conn.project, formatReg: p.conn.formatReg,
		cache: p.conn.cache, refs: p.conn.refs, stream: "main", maxBatch: 1000,
	}
	nb := []model.LocaleID{"nb"}

	res, err := conn.Pull(ctx, venueconn.PullOptions{Locales: nb, Bundle: pointer})
	require.NoError(t, err)
	assert.Equal(t, venueconn.LevelBundle, res.Level)
	assert.Contains(t, res.LevelReason, digest)
	assert.JSONEq(t, `{"saved": "Saved to {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"),
		"the gate holds the translation that drops a placeholder, and its key keeps the source")
	require.Len(t, res.Held, 1)
	assert.Zero(t, conn.refs.Ref("main").Content, "the position does not move")
	assert.Equal(t, "bundle:"+digest, conn.cache.PinnedAt["main"])
	assert.FileExists(t, conn.lastKnownPath("", bundleLastKnown))

	t.Run("the project's delivery root reads the stream's latest publication", func(t *testing.T) {
		require.NoError(t, os.Remove(filepath.Join(p.root, "msgs", "nb.json")))
		res, err := conn.Pull(ctx, venueconn.PullOptions{Locales: nb, Bundle: cdn.URL + "/b"})
		require.NoError(t, err)
		assert.Equal(t, venueconn.LevelBundle, res.Level)
		assert.Contains(t, res.LevelReason, digest)
		assert.JSONEq(t, `{"saved": "Saved to {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
	})

	t.Run("an unreachable delivery host leaves the last bundle's translations", func(t *testing.T) {
		require.NoError(t, os.Remove(filepath.Join(p.root, "msgs", "nb.json")))
		down.Store(true)
		defer down.Store(false)
		res, err := conn.Pull(ctx, venueconn.PullOptions{Locales: nb, Bundle: pointer})
		require.NoError(t, err)
		assert.Equal(t, venueconn.LevelLastKnown, res.Level)
		assert.Contains(t, res.LevelReason, "bundle could not be reached")
		assert.JSONEq(t, `{"saved": "Saved to {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
	})

	t.Run("a stream with no bundle published yet leaves the last bundle's translations", func(t *testing.T) {
		require.NoError(t, os.Remove(filepath.Join(p.root, "msgs", "nb.json")))
		res, err := conn.Pull(ctx, venueconn.PullOptions{Locales: nb, Bundle: cdn.URL + "/b/" + bundle.LatestKey("release")})
		require.NoError(t, err)
		assert.Equal(t, venueconn.LevelLastKnown, res.Level)
		assert.JSONEq(t, `{"saved": "Saved to {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
	})

	t.Run("a bundle that does not match its digest is an error", func(t *testing.T) {
		m := filepath.Join(dir, bundle.ManifestKey(digest))
		body, err := os.ReadFile(m)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(m, append(body, ' '), 0o644))
		defer func() { _ = os.WriteFile(m, body, 0o644) }()
		_, err = conn.Pull(ctx, venueconn.PullOptions{Locales: nb, Bundle: pointer})
		require.ErrorContains(t, err, "has digest")
	})

	t.Run("a bundle of another project is refused", func(t *testing.T) {
		other := t.TempDir()
		body, d, err := bundle.EncodeManifest(bundle.Manifest{Project: "someone-else", Stream: "main"})
		require.NoError(t, err)
		writeFile(t, filepath.Join(other, bundle.ManifestKey(d)), body)
		_, err = conn.Pull(ctx, venueconn.PullOptions{Locales: nb, Bundle: filepath.Join(other, bundle.ManifestKey(d))})
		require.ErrorContains(t, err, "project someone-else")
	})
}

// A pull that names no language writes the recipe's frozen languages beside
// its targets: the bundle still holds their translations.
func TestPull_FromABundleWritesAFrozenLanguage(t *testing.T) {
	ctx := context.Background()
	p := newGateProject(t)
	p.serve(t, "msgs/en.json", "json", "nb", map[string][]model.Run{
		"done": {model.TextR("Ferdig")},
	})
	dir := t.TempDir()
	publishServed(t, p, dir, "nb")

	conn := &Connector{
		app: p.conn.app, project: p.conn.project, formatReg: p.conn.formatReg,
		cache: p.conn.cache, refs: p.conn.refs, stream: "main", maxBatch: 1000,
	}
	// The recipe on disk names nb only as frozen, so no target language
	// gives its file a place to be written.
	conn.project.Recipe.Defaults.TargetLanguages = []model.LocaleID{"ja"}
	conn.project.Recipe.Defaults.FrozenLanguages = []model.LocaleID{"nb"}
	require.NoError(t, conn.project.Save())

	res, err := conn.Pull(ctx, venueconn.PullOptions{Bundle: filepath.Join(dir, filepath.FromSlash(bundle.LatestKey("main")))})
	require.NoError(t, err)
	assert.Equal(t, venueconn.LevelBundle, res.Level)
	assert.JSONEq(t, `{"saved": "Saved to {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
}
