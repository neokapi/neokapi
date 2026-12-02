package pluginhost_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/host/pluginhost"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Plugin discovery must use install-time caching, not per-run manifest parsing
// (AD-007: the dispatch cache "skips manifest parsing entirely" when no root
// changed). This guards against a regression that reintroduces a per-invocation
// parse — which would add startup latency proportional to the number of
// installed plugins.
//
// The check is deterministic, not a wall-clock timer: it primes the cache, then
// corrupts a manifest's content while keeping its size and modification time,
// and touching no directory, so every freshness check still passes. A warm
// start that honors the cache returns the good cached plugin; a warm start
// that re-parses per run would hit the corrupt manifest and drop it.
func TestRuntime_WarmStartUsesCacheNoReparse(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir()) // isolate CacheLocation()
	tmp := t.TempDir()
	writeManifest(t, tmp, "fakebridge", fakeBridgeManifest)
	manifestPath := filepath.Join(tmp, "fakebridge", "manifest.json")

	opts := isolatedOpts(tmp)

	// Cold start: discovers, parses, and writes the install-time cache.
	rt1 := pluginhost.NewRuntime(pluginhost.RuntimeOptions{
		Discover: opts, FormatReg: registry.NewFormatRegistry(), UseCache: true,
	})
	require.Len(t, rt1.Rescan().Plugins(), 1)
	rt1.Shutdown()

	// Corrupt the manifest content only: the same size and modification time,
	// and no dir entry added, removed or renamed, so the cache stays fresh.
	info, err := os.Stat(manifestPath)
	require.NoError(t, err)
	corrupt := []byte(strings.Repeat("x", int(info.Size())))
	require.NoError(t, os.WriteFile(manifestPath, corrupt, 0o644))
	require.NoError(t, os.Chtimes(manifestPath, info.ModTime(), info.ModTime()))

	// Warm start (fresh Runtime → no in-memory state): must serve from the
	// cache and never read/parse the now-corrupt manifest.
	rt2 := pluginhost.NewRuntime(pluginhost.RuntimeOptions{
		Discover: opts, FormatReg: registry.NewFormatRegistry(), UseCache: true,
	})
	defer rt2.Shutdown()
	plugins := rt2.Rescan().Plugins()
	require.Len(t, plugins, 1, "warm start must load plugins from the cache, not re-parse manifests per run")
	assert.Equal(t, "fakebridge", plugins[0].Name())
}

// warmPlugins starts a fresh Runtime over opts with the cache on and returns
// the name@version of every plugin it loads.
func warmPlugins(t *testing.T, opts pluginhost.DiscoverOptions) []string {
	t.Helper()
	rt := pluginhost.NewRuntime(pluginhost.RuntimeOptions{
		Discover: opts, FormatReg: registry.NewFormatRegistry(), UseCache: true,
	})
	defer rt.Shutdown()
	var out []string
	for _, p := range rt.Rescan().Plugins() {
		out = append(out, p.Name()+"@"+p.Manifest.Version)
	}
	return out
}

// pluginManifest is a minimal valid manifest for name at version.
func pluginManifest(name, version string) string {
	return `{"manifest_version": "1", "plugin": "` + name + `", "version": "` + version +
		`", "binary": "kapi-` + name + `", "capabilities": {"commands": [{"name": "` + name + `-hello", "description": "x"}]}}`
}

// The cache answers a warm start only while nothing a plugin change touches
// has moved: installing, removing or upgrading a plugin is seen on the next
// run, including an upgrade that rewrites the manifest in place and leaves
// every directory's modification time alone.
func TestRuntime_CacheNoticesPluginChanges(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	opts := isolatedOpts(root)
	writeManifest(t, root, "alpha", pluginManifest("alpha", "1.0.0"))

	require.Equal(t, []string{"alpha@1.0.0"}, warmPlugins(t, opts), "cold start")
	require.Equal(t, []string{"alpha@1.0.0"}, warmPlugins(t, opts), "warm start")

	// Install: a new directory under the root.
	writeManifest(t, root, "beta", pluginManifest("beta", "2.0.0"))
	assert.ElementsMatch(t, []string{"alpha@1.0.0", "beta@2.0.0"}, warmPlugins(t, opts), "after install")

	// Upgrade in place: the manifest's content is rewritten through the same
	// file, which changes no directory entry, so neither the root's nor the
	// plugin directory's times move and only the manifest's own size and
	// time can tell.
	manifestPath := filepath.Join(root, "beta", "manifest.json")
	require.NoError(t, os.WriteFile(manifestPath, []byte(pluginManifest("beta", "2.0.10")), 0o644))
	assert.ElementsMatch(t, []string{"alpha@1.0.0", "beta@2.0.10"}, warmPlugins(t, opts), "after upgrade in place")

	// Remove.
	require.NoError(t, os.RemoveAll(filepath.Join(root, "alpha")))
	assert.Equal(t, []string{"beta@2.0.10"}, warmPlugins(t, opts), "after remove")

	// Deleting the cache gives the same answer.
	require.NoError(t, os.Remove(pluginhost.CacheLocation()))
	assert.Equal(t, []string{"beta@2.0.10"}, warmPlugins(t, opts), "after deleting the cache")
}

// BenchmarkRuntime_WarmDiscover measures the warm-start path (cache present,
// roots unchanged). It should stay flat as plugins are added — a jump signals
// per-run manifest parsing has returned.
func BenchmarkRuntime_WarmDiscover(b *testing.B) {
	b.Setenv("XDG_CACHE_HOME", b.TempDir())
	tmp := b.TempDir()
	dir := filepath.Join(tmp, "fakebridge")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(fakeBridgeManifest), 0o644); err != nil {
		b.Fatal(err)
	}
	opts := isolatedOpts(tmp)

	// Prime the cache once.
	pluginhost.NewRuntime(pluginhost.RuntimeOptions{Discover: opts, UseCache: true}).Rescan()

	b.ResetTimer()
	for range b.N {
		rt := pluginhost.NewRuntime(pluginhost.RuntimeOptions{Discover: opts, UseCache: true})
		rt.Rescan()
		rt.Shutdown()
	}
}
