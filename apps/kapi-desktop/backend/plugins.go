package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/asr"
	"github.com/neokapi/neokapi/core/av"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/version"
	"github.com/neokapi/neokapi/core/vision"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/pluginhost"
	pluginhostreg "github.com/neokapi/neokapi/host/pluginhost/registry"
)

// onDemandFormats are the formats whose plugin the desktop installs the first
// time a user opens a file in one; pluginhost.FormatProvider names the plugin.
// On macOS the kapi-pdfium plugin arrives via the Homebrew Cask → kapi-cli →
// kapi-pdfium chain, but the Linux/Windows desktop ships as a raw artifact with
// no package manager to express that dependency, so the engine has no PDF reader
// until the plugin is installed. Rather than bundle (and duplicate) the engine
// per platform, we fetch it from the registry the first time the user actually
// opens a PDF.
var onDemandFormats = []string{"pdf"}

// discoveredPlugins returns the plugins the app discovered, or nil before
// plugins are first loaded.
func (a *App) discoveredPlugins() []*pluginhost.Plugin {
	if a.pluginRuntime == nil {
		return nil
	}
	if h := a.host(); h != nil {
		return h.Plugins()
	}
	return nil
}

// ensureFormatPlugin installs, once and on demand, the plugin that provides a
// format the host currently can't read (e.g. PDF via kapi-pdfium). It is a
// best-effort, synchronous install so the immediately-following NewReader
// succeeds, and emits the same plugin-installing / plugin-progress /
// plugin-installed / plugin-error events the Plugin Manager uses, so the UI can
// show a toast. A no-op when the reader already exists or the format is not
// installed on demand.
func (a *App) ensureFormatPlugin(formatName string) {
	if a.formatReg.HasReader(registry.FormatID(formatName)) {
		return
	}
	if !slices.Contains(onDemandFormats, formatName) {
		return
	}
	if plugin, ok := pluginhost.FormatProvider(a.discoveredPlugins(), formatName); ok {
		a.installPluginOnDemand(plugin, formatName)
	}
}

// enginePluginProviders maps a media format to the plugin that provides its
// recognition/demux ENGINE: kapi-vision (image OCR), kapi-asr (audio speech),
// kapi-av (video demux). Unlike formatPluginProviders, these formats already have
// an in-core reader (the file opens as Media without the engine) so the
// on-demand trigger is the engine's availability, not the reader's.
var enginePluginProviders = map[string]string{
	"image": "vision",
	"audio": "asr",
	"video": "av",
}

// readNeedsEngine reports whether reading formatName with config uses its
// engine: an image only when OCR is on, which is the reader's default.
func readNeedsEngine(formatName string, config map[string]any) bool {
	if formatName == "image" {
		ocr, ok := config["ocr"].(bool)
		return !ok || ocr
	}
	return true
}

// mediaEngineAvailable reports whether the local engine that enriches a media
// format is already usable, so ensureMediaEngine can skip a redundant install.
func mediaEngineAvailable(formatName string) bool {
	switch formatName {
	case "image":
		return vision.Available("")
	case "audio":
		return asr.Available("")
	case "video":
		return av.FFmpegAvailable()
	}
	return false
}

// ensureMediaEngine installs, once and on demand, the engine plugin that enriches
// a media format (OCR/ASR/demux) when the read needs it and it isn't already
// available. A no-op when the engine is present, when the read does not use
// it (an image read with OCR off), or when the format has no engine provider.
// Best-effort and synchronous, emitting the same plugin-* events as
// ensureFormatPlugin so the UI can show progress.
func (a *App) ensureMediaEngine(formatName string, config map[string]any) {
	if !readNeedsEngine(formatName, config) || mediaEngineAvailable(formatName) {
		return
	}
	if plugin, ok := enginePluginProviders[formatName]; ok {
		a.installPluginOnDemand(plugin, formatName)
	}
}

// installPluginOnDemand fetches a plugin from the registry into the desktop's
// plugin dir, emitting plugin-installing / plugin-progress / plugin-installed /
// plugin-error events, and rescans so a newly installed reader registers. Shared
// by ensureFormatPlugin (reader providers) and ensureMediaEngine (engine
// providers).
func (a *App) installPluginOnDemand(plugin, forWhat string) {
	a.emitEvent("plugin-installing", map[string]string{"name": plugin})
	lastPct := -1
	_, err := host.InstallPluginFromRegistry(context.Background(), pluginhost.InstallOptions{
		IndexURL:    pluginhost.DefaultIndexURL(),
		PluginName:  plugin,
		KapiVersion: version.Version,
		TargetDir:   a.pluginDir,
		LogF:        func(msg string) { a.logger.Printf("install %s: %s", plugin, msg) },
		ProgressF: func(downloaded, total int64) {
			if total <= 0 {
				return
			}
			if pct := int(downloaded * 100 / total); pct != lastPct {
				lastPct = pct
				a.emitEvent("plugin-progress", map[string]any{"name": plugin, "percent": pct})
			}
		},
	})
	if err != nil {
		a.logger.Printf("on-demand install of %s for %s failed: %v", plugin, forWhat, err)
		a.emitEvent("plugin-error", map[string]string{"name": plugin, "error": err.Error()})
		return
	}
	a.removeLegacyPlugin(plugin)
	a.emitEvent("plugin-installed", map[string]string{"name": plugin})
	a.pluginsChanged(true) // re-registers a newly installed plugin's format reader
}

// AvailablePlugin represents a plugin available from the registry.
type AvailablePlugin struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Type        string `json:"type"`
	Installed   bool   `json:"installed"`
	// Available is true when the registry has a stable, kapi-compatible build
	// of this plugin for the running OS/arch. When false the UI disables the
	// Install button: e.g. a plugin with no windows/arm64 tarball.
	Available bool `json:"available"`
	// Platform is the running OS/arch ("windows/arm64"), for the UI to explain
	// why an unavailable plugin can't be installed.
	Platform string `json:"platform"`
}

// PluginUpdate represents a plugin with an available update.
type PluginUpdate struct {
	Name           string `json:"name"`
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
}

// SearchPlugins searches the registry index for plugins whose name or
// description matches the query. The projection is the shared host one, so the
// desktop and the CLI order results identically (by name) and mark
// installability the same way.
func (a *App) SearchPlugins(query string) ([]AvailablePlugin, error) {
	return a.searchRegistry(query)
}

// ListAvailablePlugins returns every plugin in the registry index.
func (a *App) ListAvailablePlugins() ([]AvailablePlugin, error) {
	return a.searchRegistry("")
}

// searchRegistry runs the shared registry search and maps the result into the
// frontend-facing AvailablePlugin shape.
func (a *App) searchRegistry(query string) ([]AvailablePlugin, error) {
	entries, err := host.SearchRegistry(context.Background(), pluginhost.DefaultIndexURL(), query, a.installedNames(), false)
	if err != nil {
		return nil, fmt.Errorf("search plugins: %w", err)
	}
	out := make([]AvailablePlugin, 0, len(entries))
	for _, e := range entries {
		out = append(out, AvailablePlugin{
			Name:        e.Name,
			Version:     e.Version,
			Description: e.Description,
			Type:        "manifest",
			Installed:   e.Installed,
			Available:   e.Installable,
			Platform:    e.Platform,
		})
	}
	return out, nil
}

// InstallPlugin downloads and installs a plugin asynchronously, emitting
// "plugin-installing" / "plugin-installed" / "plugin-error" events.
func (a *App) InstallPlugin(name string) {
	a.actionUsed("install_plugin")
	a.emitEvent("plugin-installing", map[string]string{"name": name})

	go func() {
		lastPct := -1
		_, err := host.InstallPluginFromRegistry(context.Background(), pluginhost.InstallOptions{
			IndexURL:    pluginhost.DefaultIndexURL(),
			PluginName:  name,
			KapiVersion: version.Version,
			TargetDir:   a.pluginDir,
			LogF: func(msg string) {
				a.logger.Printf("install %s: %s", name, msg)
			},
			// Emit download progress, throttled to whole-percent steps so the
			// UI's progress bar advances without flooding the event stream.
			ProgressF: func(downloaded, total int64) {
				if total <= 0 {
					return
				}
				pct := int(downloaded * 100 / total)
				if pct != lastPct {
					lastPct = pct
					a.emitEvent("plugin-progress", map[string]any{"name": name, "percent": pct})
				}
			},
		})
		if err != nil {
			a.emitEvent("plugin-error", map[string]string{"name": name, "error": err.Error()})
			return
		}

		a.removeLegacyPlugin(name)
		a.emitEvent("plugin-installed", map[string]string{"name": name})
		a.pluginsChanged(true)
	}()
}

// UpdatePlugin updates an installed plugin to the latest matching version
// (async). It reuses the channel, constraint and index recorded at install
// time (installed.json) instead of reinstalling with defaults, so a plugin
// tracking beta or pinned to a constraint stays on its track.
func (a *App) UpdatePlugin(name string) {
	a.actionUsed("update_plugin")
	a.emitEvent("plugin-installing", map[string]string{"name": name})

	go func() {
		lastPct := -1
		_, _, err := host.UpdatePlugin(context.Background(), name, host.PluginUpdateOverrides{
			TargetDir: a.pluginDir,
			LogF: func(msg string) {
				a.logger.Printf("update %s: %s", name, msg)
			},
			ProgressF: func(downloaded, total int64) {
				if total <= 0 {
					return
				}
				pct := int(downloaded * 100 / total)
				if pct != lastPct {
					lastPct = pct
					a.emitEvent("plugin-progress", map[string]any{"name": name, "percent": pct})
				}
			},
		})
		if err != nil {
			a.emitEvent("plugin-error", map[string]string{"name": name, "error": err.Error()})
			return
		}

		a.removeLegacyPlugin(name)
		a.emitEvent("plugin-installed", map[string]string{"name": name})
		a.pluginsChanged(true)
	}()
}

// RemovePlugin uninstalls a plugin via the plugin host, which deletes it from
// the directory it was discovered in: the same one InstallPlugin installs into.
//
// The frontend may pass either a plugin name ("okapi-bridge") or the composite
// installation ID surfaced by ListPlugins ("okapi-bridge/1.39.0"). We resolve
// whichever was given to the plugin's declared name before delegating, so the
// uninstall button works regardless of which identifier the UI threads through.
func (a *App) RemovePlugin(idOrName string) error {
	a.actionUsed("remove_plugin")
	if a.host() == nil {
		return fmt.Errorf("remove %s: plugins not loaded", idOrName)
	}
	name := a.resolvePluginName(idOrName)
	if err := a.host().Remove(name); err != nil {
		return fmt.Errorf("remove %s: %w", name, err)
	}
	a.pluginsChanged(true)
	return nil
}

// resolvePluginName maps an installation ID (parentdir/dir, as built by
// ListPlugins) or a plain name to the plugin's declared manifest name. It
// returns the input unchanged when no installed plugin matches, so callers
// still surface a clear "not installed" error from the host.
func (a *App) resolvePluginName(idOrName string) string {
	if a.host() == nil {
		return idOrName
	}
	for _, p := range a.host().Plugins() {
		id := p.Name()
		if p.Dir != "" {
			id = filepath.Base(filepath.Dir(p.Dir)) + "/" + filepath.Base(p.Dir)
		}
		if idOrName == p.Name() || idOrName == id {
			return p.Name()
		}
	}
	return idOrName
}

// CheckPluginUpdates compares installed plugins against the registry
// index. A plugin has an update when the registry's latest version
// (across the plugin's channels) is newer than the installed one.
func (a *App) CheckPluginUpdates() ([]PluginUpdate, error) {
	idx, err := a.fetchIndex()
	if err != nil {
		return nil, fmt.Errorf("check updates: %w", err)
	}
	if a.host() == nil {
		return nil, nil
	}

	var result []PluginUpdate
	for _, p := range a.host().Plugins() {
		entry, ok := idx.Plugins[p.Name()]
		if !ok {
			continue
		}
		latest := pluginhostreg.HighestVersion(entry)
		if latest == "" || pluginhostreg.CompareSemver(latest, p.Manifest.Version) <= 0 {
			continue
		}
		result = append(result, PluginUpdate{
			Name:           p.Name(),
			CurrentVersion: p.Manifest.Version,
			LatestVersion:  latest,
		})
	}
	return result, nil
}

// fetchIndex downloads the registry index, honoring the on-disk cache.
func (a *App) fetchIndex() (*pluginhostreg.IndexV2, error) {
	return pluginhostreg.FetchOrCached(context.Background(), pluginhost.DefaultIndexURL(), false)
}

func (a *App) installedNames() map[string]bool {
	names := make(map[string]bool)
	if a.host() == nil {
		return names
	}
	for _, p := range a.host().Plugins() {
		names[p.Name()] = true
	}
	return names
}

// --- Plugin status checking ---

// CheckProjectPlugins checks whether a project's declared plugin requirements
// are satisfied by the currently installed plugins. Delegates to the shared
// project.CheckPlugins implementation in core/project.
func (a *App) CheckProjectPlugins(tabID string) *project.PluginStatus {
	op := a.getOpenProject(tabID)
	if op == nil {
		return &project.PluginStatus{Satisfied: true}
	}
	return project.CheckPlugins(op.Project, a.installedPluginList())
}

// installedPluginList returns installed plugins as project.InstalledPlugin values.
func (a *App) installedPluginList() []project.InstalledPlugin {
	if a.host() == nil {
		return nil
	}
	plugins := a.host().Plugins()
	result := make([]project.InstalledPlugin, 0, len(plugins))
	for _, p := range plugins {
		result = append(result, project.InstalledPlugin{
			Name:    p.Name(),
			Version: p.Manifest.Version,
		})
	}
	return result
}

// pluginsChanged is the one place the desktop reacts to a change in its plugin
// set, whatever made it: an install, update or removal on the Plugins page, an
// on-demand install, or the watcher seeing another process change the roots.
// It rescans (unless the caller already did), forgets the run's media-engine
// discovery so the next read sees the engines installed now (a parse made
// without an engine is then made again), and tells the frontend.
func (a *App) pluginsChanged(rescan bool) {
	if rescan {
		a.rescanPlugins()
	}
	refreshMediaEngines()
	a.reloadPluginTexts()
	a.emitEvent("plugins-changed", nil)
	a.emitEvent("registries-changed", nil)
}

// refreshMediaEngines is host.RefreshMediaEngines, replaceable in a test that
// counts the refreshes.
var refreshMediaEngines = host.RefreshMediaEngines

// legacyPluginDir is where earlier desktop releases installed plugins (the
// config directory's plugins/), which no discovery root reads now.
func legacyPluginDir() string { return filepath.Join(kapiConfigDir(), "plugins") }

// legacyCacheFile is the dispatch cache earlier desktop releases kept beside
// their plugins.
const legacyCacheFile = "plugin-cache.json"

// sameDirectory reports whether a and b name the same directory, through links: a
// legacy directory that is a link to the shared one is the shared one.
func sameDirectory(a, b string) bool {
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}

// migrateLegacyPlugins moves, once, the plugins an earlier desktop release
// installed in legacyPluginDir into the shared plugin root the CLI and the
// desktop both read, under the checks an install makes
// (pluginhost.AdoptPluginDir). A plugin the shared root already holds in a
// usable form keeps that copy and the old one is removed; an empty directory
// there never wins. A plugin that fails the checks stays where it is, and the
// log says why. The old copy is removed only once the shared one is complete. The old cache file goes, and the
// directory with it once empty. It returns the plugins it moved, which the
// frontend is told about once.
func (a *App) migrateLegacyPlugins() []string {
	legacy := legacyPluginDir()
	if a.pluginDir == "" || sameDirectory(legacy, a.pluginDir) {
		return nil
	}
	entries, err := os.ReadDir(legacy)
	if err != nil {
		return nil
	}
	var moved []string
	for _, e := range entries {
		old := filepath.Join(legacy, e.Name())
		if !e.IsDir() {
			if e.Name() == legacyCacheFile {
				_ = os.Remove(old)
			}
			continue
		}
		err := pluginhost.AdoptPluginDir(old, a.pluginDir)
		if errors.Is(err, pluginhost.ErrAlreadyInstalled) {
			a.removeLegacyPlugin(e.Name())
			continue
		}
		if err != nil {
			a.logger.Printf("move the earlier install of %s: %v", e.Name(), err)
			continue
		}
		moved = append(moved, e.Name())
	}
	removeIfEmpty(legacy)
	if len(moved) > 0 {
		a.logger.Printf("moved plugins from %s to %s: %s", legacy, a.pluginDir, strings.Join(moved, ", "))
	}
	return moved
}

// removeLegacyPlugin removes name's copy from legacyPluginDir once the plugin
// is installed where it is found, so no unused executable stays behind, and
// removes the old cache file and the directory when nothing else is left. The
// directories are compared by identity: when the old directory is a link to
// the shared one, the copy there is the plugin just installed, and nothing is
// removed.
func (a *App) removeLegacyPlugin(name string) {
	legacy := legacyPluginDir()
	if a.pluginDir == "" || sameDirectory(legacy, a.pluginDir) {
		return
	}
	old := filepath.Join(legacy, name)
	if _, err := os.Lstat(old); err != nil {
		return
	}
	if sameDirectory(old, filepath.Join(a.pluginDir, name)) {
		return
	}
	if err := os.RemoveAll(old); err != nil {
		a.logger.Printf("remove the earlier install of %s at %s: %v", name, old, err)
		return
	}
	removeIfEmpty(legacy)
}

// removeIfEmpty removes the legacy directory when it holds nothing but the old
// cache file.
func removeIfEmpty(legacy string) {
	entries, err := os.ReadDir(legacy)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Name() != legacyCacheFile {
			return
		}
	}
	_ = os.Remove(filepath.Join(legacy, legacyCacheFile))
	_ = os.Remove(legacy)
}
