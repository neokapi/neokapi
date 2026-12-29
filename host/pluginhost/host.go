// Package pluginhost is the host-side runtime for kapi's unified plugin
// model (#438). It discovers plugins on disk, builds dispatch tables
// from their manifests, and provides Mode A/B/C entry points.
package pluginhost

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/plugin/manifest"
)

// systemSourceOrder is the Source.Order of OS-managed install roots
// (e.g. /opt/homebrew/share/kapi/plugins). Plugins discovered there are owned
// by the OS package manager and must not be removed by kapi.
const systemSourceOrder = 3

// UserSourceOrder is the Source.Order of the user plugin root
// ($XDG_DATA_HOME/kapi/plugins), the root `kapi plugin install` writes to
// when no $KAPI_PLUGINS_DIR is set.
const UserSourceOrder = 2

// Source identifies which discovery root a plugin came from. Lower
// numeric values win on conflict (KAPI_PLUGINS_DIR > XDG > system).
type Source struct {
	Order int    // 1 = $KAPI_PLUGINS_DIR, 2 = XDG, 3 = system
	Label string // human-readable, e.g. "$KAPI_PLUGINS_DIR" or "/opt/homebrew/share/kapi/plugins"
	Path  string // absolute filesystem path
}

// Plugin is one discovered plugin: its manifest, install dir, and source.
type Plugin struct {
	// Dir is the absolute path to the plugin's install directory (the
	// dir containing manifest.json).
	Dir string

	// Source identifies which discovery root surfaced this plugin.
	Source Source

	// Manifest is the parsed manifest.json contents.
	Manifest *manifest.Manifest

	// BinaryPath is the absolute path to the plugin's executable
	// (Dir + "/" + Manifest.Binary).
	BinaryPath string

	// Retired is set when this discovered plugin matches a compiled-in
	// Tombstone. A retired plugin stays listed (so it can be surfaced and
	// pruned) but contributes nothing to dispatch: kapi never loads or runs
	// it. Nil for an active plugin.
	Retired *Tombstone
}

// Name returns the plugin's declared name.
func (p *Plugin) Name() string { return p.Manifest.Plugin }

// Version returns the plugin's declared version.
func (p *Plugin) Version() string { return p.Manifest.Version }

// System reports whether the plugin came from an OS-managed install root
// (Homebrew and the like), which the OS package manager updates.
func (p *Plugin) System() bool { return p.Source.Order >= systemSourceOrder }

// Host is the in-memory state of all discovered plugins for one kapi
// process. It is built once at startup and consumed by command
// dispatch, MCP, format-detection, and recipe schema validation.
type Host struct {
	mu      sync.RWMutex
	plugins []*Plugin
	refused []Refusal // found in a root and not loaded, with why (safety.go)

	// Dispatch tables, built from plugins on construction.
	commandDispatch   map[string]*CommandRoute         // command name → owning plugin + manifest entry
	mcpDispatch       map[string]*MCPRoute             // MCP tool name → owning plugin + manifest entry
	formatDispatch    map[string]*FormatRoute          // format name → owning plugin + manifest entry
	segmenterDispatch map[string]*SegmenterRoute       // segmenter engine name → owning plugin + manifest entry
	commentDispatch   map[string]*CommentRoute         // comment language → owning plugin + manifest entry
	schemaExt         []SchemaExtensionRegistration    // recipe schema extensions surfaced from manifests
	contributions     []*ContributionRoute             // contributions to built-in commands
	configNS          map[string]*ConfigNamespaceRoute // `kapi config` key prefix → owning plugin
}

// ContributionRoute names a command contribution and the plugin that owns it.
// Unlike CommandRoute (one plugin owns the whole command), multiple plugins may
// contribute to the same built-in command, so contributions are kept as a slice.
type ContributionRoute struct {
	Plugin       *Plugin
	Contribution manifest.CommandContribution
}

// CommandRoute names a command capability and the plugin it dispatches to.
type CommandRoute struct {
	Plugin  *Plugin
	Command manifest.Command
}

// MCPRoute names an MCP tool capability and the plugin it dispatches to.
type MCPRoute struct {
	Plugin *Plugin
	Tool   manifest.MCPTool
}

// FormatRoute names a format capability and the plugin it dispatches to.
type FormatRoute struct {
	Plugin *Plugin
	Format manifest.Format
}

// SegmenterRoute names a segmenter capability and the plugin it dispatches to.
type SegmenterRoute struct {
	Plugin    *Plugin
	Segmenter manifest.Segmenter
}

// CommentRoute names a comment language and the plugin that locates its
// comments.
type CommentRoute struct {
	Plugin   *Plugin
	Language manifest.CommentLanguage
}

// ConfigNamespaceRoute names a `kapi config` key prefix and the plugin that
// owns it. There is one config verb; a plugin claims a namespace under it
// rather than shipping a competing config command.
type ConfigNamespaceRoute struct {
	Plugin    *Plugin
	Namespace manifest.ConfigNamespace
}

// App is the config app name backing the namespace, defaulting to the prefix.
func (r *ConfigNamespaceRoute) App() string {
	if r.Namespace.App != "" {
		return r.Namespace.App
	}
	return r.Namespace.Prefix
}

// SchemaExtensionRegistration pairs a discovered manifest schema_extension
// entry with the plugin that owns it.
type SchemaExtensionRegistration struct {
	Plugin    *Plugin
	Extension manifest.SchemaExtension
}

// NewHost builds a Host from a slice of discovered plugins. Conflicts
// (two plugins claiming the same command/mcp-tool/format name) cause
// the conflicting capability to be omitted from dispatch tables; an
// optional collector receives a description of every conflict.
// Refused returns the plugins found in a discovery root and not loaded, each
// with the reason and the fix, for a listing or a note that names them.
func (h *Host) Refused() []Refusal {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return append([]Refusal(nil), h.refused...)
}

// SetRefused records the plugins discovery refused, for a host built
// outside a Runtime.
func (h *Host) SetRefused(refused []Refusal) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refused = append([]Refusal(nil), refused...)
}

// RefusedPlugin returns the refusal for the plugin named name, if it was found
// and not loaded.
func (h *Host) RefusedPlugin(name string) (Refusal, bool) {
	for _, r := range h.Refused() {
		if r.Name == name {
			return r, true
		}
	}
	return Refusal{}, false
}

func NewHost(plugins []*Plugin, conflicts func(msg string)) *Host {
	if conflicts == nil {
		conflicts = func(string) {}
	}
	h := &Host{
		plugins:           plugins,
		commandDispatch:   map[string]*CommandRoute{},
		mcpDispatch:       map[string]*MCPRoute{},
		formatDispatch:    map[string]*FormatRoute{},
		segmenterDispatch: map[string]*SegmenterRoute{},
		commentDispatch:   map[string]*CommentRoute{},
		configNS:          map[string]*ConfigNamespaceRoute{},
	}

	// Sort plugins by source precedence (lower = higher priority), then
	// by name for determinism.
	sortedPlugins := append([]*Plugin(nil), plugins...)
	sort.SliceStable(sortedPlugins, func(i, j int) bool {
		if sortedPlugins[i].Source.Order != sortedPlugins[j].Source.Order {
			return sortedPlugins[i].Source.Order < sortedPlugins[j].Source.Order
		}
		return sortedPlugins[i].Name() < sortedPlugins[j].Name()
	})

	// Within a single name, only the highest-precedence plugin survives.
	seenName := map[string]*Plugin{}
	for _, p := range sortedPlugins {
		if existing, ok := seenName[p.Name()]; ok {
			conflicts(fmt.Sprintf(
				"plugin %q declared in both %s and %s. Using %s; remove the other to silence this warning",
				p.Name(), existing.Source.Label, p.Source.Label, existing.Source.Label,
			))
			continue
		}
		seenName[p.Name()] = p
	}

	dedup := make([]*Plugin, 0, len(seenName))
	for _, p := range sortedPlugins {
		if seenName[p.Name()] == p {
			dedup = append(dedup, p)
		}
	}
	h.plugins = dedup

	// Keep ownership claims even after removing a conflicting route. Otherwise
	// a third provider can register the same capability after the first two
	// have cancelled each other out.
	type capabilityKey struct {
		kind string
		name string
	}
	owners := map[capabilityKey]*Plugin{}
	claim := func(kind, name string, plugin *Plugin) *Plugin {
		key := capabilityKey{kind: kind, name: name}
		if owner := owners[key]; owner != nil {
			return owner
		}
		owners[key] = plugin
		return nil
	}

	for _, p := range dedup {
		// A retired plugin stays in the list (for surfacing + prune) but is
		// inert: it contributes nothing to any dispatch table, so kapi never
		// loads or runs it. Enforcement is offline (compiled-in tombstone), so
		// it holds even with no registry and the binary still on disk.
		if t, ok := LookupTombstone(p.Name()); ok {
			rt := t
			p.Retired = &rt
			continue
		}
		for _, c := range p.Manifest.Capabilities.Commands {
			if existing := claim("command", c.Name, p); existing != nil {
				conflicts(fmt.Sprintf(
					"command %q is provided by plugins %q and %q, and neither will dispatch until one is removed",
					c.Name, existing.Name(), p.Name(),
				))
				delete(h.commandDispatch, c.Name)
				continue
			}
			h.commandDispatch[c.Name] = &CommandRoute{Plugin: p, Command: c}
		}
		for _, t := range p.Manifest.Capabilities.MCPTools {
			if existing := claim("MCP tool", t.Name, p); existing != nil {
				conflicts(fmt.Sprintf(
					"MCP tool %q is provided by plugins %q and %q, and neither will dispatch until one is removed",
					t.Name, existing.Name(), p.Name(),
				))
				delete(h.mcpDispatch, t.Name)
				continue
			}
			h.mcpDispatch[t.Name] = &MCPRoute{Plugin: p, Tool: t}
		}
		for _, f := range p.Manifest.Capabilities.Formats {
			if existing := claim("format", f.Name, p); existing != nil {
				conflicts(fmt.Sprintf(
					"format %q is provided by plugins %q and %q, and neither will dispatch until one is removed",
					f.Name, existing.Name(), p.Name(),
				))
				delete(h.formatDispatch, f.Name)
				continue
			}
			h.formatDispatch[f.Name] = &FormatRoute{Plugin: p, Format: f}
		}
		for _, s := range p.Manifest.Capabilities.Segmenters {
			if existing := claim("segmenter", s.Name, p); existing != nil {
				conflicts(fmt.Sprintf(
					"segmenter %q is provided by plugins %q and %q, and neither will dispatch until one is removed",
					s.Name, existing.Name(), p.Name(),
				))
				delete(h.segmenterDispatch, s.Name)
				continue
			}
			h.segmenterDispatch[s.Name] = &SegmenterRoute{Plugin: p, Segmenter: s}
		}
		for _, c := range p.Manifest.Capabilities.Comments {
			if existing := claim("comments", c.Language, p); existing != nil {
				conflicts(fmt.Sprintf(
					"comments in %q are read by plugins %q and %q, and neither will be used until one is removed",
					c.Language, existing.Name(), p.Name(),
				))
				delete(h.commentDispatch, c.Language)
				continue
			}
			h.commentDispatch[c.Language] = &CommentRoute{Plugin: p, Language: c}
		}
		for _, ext := range p.Manifest.Capabilities.SchemaExtensions {
			h.schemaExt = append(h.schemaExt, SchemaExtensionRegistration{Plugin: p, Extension: ext})
		}
		for _, cc := range p.Manifest.Capabilities.CommandContributions {
			h.contributions = append(h.contributions, &ContributionRoute{Plugin: p, Contribution: cc})
		}
		for _, ns := range p.Manifest.Capabilities.ConfigNamespaces {
			if ns.Prefix == "" {
				continue
			}
			if existing := claim("config namespace", ns.Prefix, p); existing != nil {
				conflicts(fmt.Sprintf(
					"config namespace %q is claimed by plugins %q and %q, and neither will resolve until one is removed",
					ns.Prefix, existing.Name(), p.Name(),
				))
				delete(h.configNS, ns.Prefix)
				continue
			}
			h.configNS[ns.Prefix] = &ConfigNamespaceRoute{Plugin: p, Namespace: ns}
		}
	}

	// A file extension belongs to one comment language. Two languages claiming
	// one leave neither in use for any extension.
	claims := map[string][]string{}
	for language, r := range h.commentDispatch {
		for _, ext := range r.Language.Extensions {
			claims[strings.ToLower(ext)] = append(claims[strings.ToLower(ext)], language)
		}
	}
	for _, ext := range slices.Sorted(maps.Keys(claims)) {
		languages := claims[ext]
		if len(languages) < 2 {
			continue
		}
		slices.Sort(languages)
		conflicts(fmt.Sprintf("comments in %s files are claimed by the languages %s, and none will be used until one is removed", ext, strings.Join(languages, ", ")))
		for _, language := range languages {
			delete(h.commentDispatch, language)
		}
	}

	return h
}

// Plugins returns the deduplicated set of plugins this Host dispatches
// to, in source-precedence + alphabetical order.
func (h *Host) Plugins() []*Plugin {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*Plugin, len(h.plugins))
	copy(out, h.plugins)
	return out
}

// Dirs returns the directory of each plugin that kapi uses, in the order of
// plugins. A retired plugin contributes nothing, so it is left out.
func Dirs(plugins []*Plugin) []string {
	dirs := make([]string, 0, len(plugins))
	for _, p := range plugins {
		if p.Retired == nil {
			dirs = append(dirs, p.Dir)
		}
	}
	return dirs
}

// Plugin returns the plugin with the given name, or nil if not found.
func (h *Host) Plugin(name string) *Plugin {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, p := range h.plugins {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

// Remove uninstalls the named plugin, deleting it from the exact directory it
// was discovered in (Plugin.Dir) and dropping it from the host's dispatch
// tables. This is the single uninstall entry point for every front-end (CLI,
// desktop): callers pass only the plugin name, the plugin system owns where
// each plugin lives, so install, discovery, and removal can never disagree on
// the directory.
//
// It refuses to remove OS-managed (system) installs, which belong to the OS
// package manager, and reports an error when the plugin is not installed.
func (h *Host) Remove(name string) error {
	h.mu.Lock()
	var target *Plugin
	for _, p := range h.plugins {
		if p.Name() == name {
			target = p
			break
		}
	}
	if target == nil {
		h.mu.Unlock()
		return fmt.Errorf("plugin %q is not installed", name)
	}
	if target.Source.Order >= systemSourceOrder {
		label := target.Source.Label
		h.mu.Unlock()
		return fmt.Errorf("plugin %q is a system install (%s) and must be removed via the OS package manager", name, label)
	}
	dir := target.Dir
	// Drop from the in-memory tables so the host stays consistent without a
	// full re-discovery; routing for the removed plugin stops immediately.
	h.dropPluginLocked(target)
	h.mu.Unlock()

	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove %s: %w", name, err)
	}
	return nil
}

// dropPluginLocked removes p from the plugins slice and every dispatch table.
// Callers must hold h.mu.
func (h *Host) dropPluginLocked(p *Plugin) {
	kept := h.plugins[:0]
	for _, q := range h.plugins {
		if q != p {
			kept = append(kept, q)
		}
	}
	h.plugins = kept
	for k, r := range h.commandDispatch {
		if r.Plugin == p {
			delete(h.commandDispatch, k)
		}
	}
	for k, r := range h.mcpDispatch {
		if r.Plugin == p {
			delete(h.mcpDispatch, k)
		}
	}
	for k, r := range h.formatDispatch {
		if r.Plugin == p {
			delete(h.formatDispatch, k)
		}
	}
	for k, r := range h.segmenterDispatch {
		if r.Plugin == p {
			delete(h.segmenterDispatch, k)
		}
	}
	for k, r := range h.commentDispatch {
		if r.Plugin == p {
			delete(h.commentDispatch, k)
		}
	}
	for k, r := range h.configNS {
		if r.Plugin == p {
			delete(h.configNS, k)
		}
	}
	keptExt := h.schemaExt[:0]
	for _, e := range h.schemaExt {
		if e.Plugin != p {
			keptExt = append(keptExt, e)
		}
	}
	h.schemaExt = keptExt
	keptContrib := h.contributions[:0]
	for _, c := range h.contributions {
		if c.Plugin != p {
			keptContrib = append(keptContrib, c)
		}
	}
	h.contributions = keptContrib
}

// CommandRoute returns the dispatch entry for a top-level command, or
// nil when the command is not provided by any plugin.
func (h *Host) CommandRoute(name string) *CommandRoute {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.commandDispatch[name]
}

// MCPRoute returns the dispatch entry for an MCP tool.
func (h *Host) MCPRoute(name string) *MCPRoute {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.mcpDispatch[name]
}

// FormatRoute returns the dispatch entry for a format.
func (h *Host) FormatRoute(name string) *FormatRoute {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.formatDispatch[name]
}

// SegmenterRoute returns the dispatch entry for a segmenter engine.
func (h *Host) SegmenterRoute(name string) *SegmenterRoute {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.segmenterDispatch[name]
}

// SegmenterRoutes returns all segmenter dispatch entries, sorted by engine name.
func (h *Host) SegmenterRoutes() []*SegmenterRoute {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*SegmenterRoute, 0, len(h.segmenterDispatch))
	for _, r := range h.segmenterDispatch {
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Segmenter.Name < out[j].Segmenter.Name
	})
	return out
}

// CommentRoutes returns every comment language a plugin reads, sorted by
// language.
func (h *Host) CommentRoutes() []*CommentRoute {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*CommentRoute, 0, len(h.commentDispatch))
	for _, r := range h.commentDispatch {
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Language.Language < out[j].Language.Language
	})
	return out
}

// CommandRoutes returns all command dispatch entries. The slice is
// sorted by command name for determinism.
func (h *Host) CommandRoutes() []*CommandRoute {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*CommandRoute, 0, len(h.commandDispatch))
	for _, r := range h.commandDispatch {
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Command.Name < out[j].Command.Name
	})
	return out
}

// ContributionRoutes returns all command-contribution entries, sorted by the
// target command name then the owning plugin for deterministic wiring order.
func (h *Host) ContributionRoutes() []*ContributionRoute {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*ContributionRoute, len(h.contributions))
	copy(out, h.contributions)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Contribution.Command != out[j].Contribution.Command {
			return out[i].Contribution.Command < out[j].Contribution.Command
		}
		return out[i].Plugin.Name() < out[j].Plugin.Name()
	})
	return out
}

// MCPRoutes returns all MCP tool dispatch entries, sorted by name.
func (h *Host) MCPRoutes() []*MCPRoute {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*MCPRoute, 0, len(h.mcpDispatch))
	for _, r := range h.mcpDispatch {
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Tool.Name < out[j].Tool.Name
	})
	return out
}

// ConfigNamespaceRoute returns the plugin owning the given `kapi config` key
// prefix, or nil when no installed plugin claims it.
func (h *Host) ConfigNamespaceRoute(prefix string) *ConfigNamespaceRoute {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.configNS[prefix]
}

// ConfigNamespaceRoutes returns every claimed `kapi config` namespace, sorted
// by prefix.
func (h *Host) ConfigNamespaceRoutes() []*ConfigNamespaceRoute {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*ConfigNamespaceRoute, 0, len(h.configNS))
	for _, r := range h.configNS {
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Namespace.Prefix < out[j].Namespace.Prefix
	})
	return out
}

// SchemaExtensions returns all schema_extension registrations surfaced
// by discovered plugins.
func (h *Host) SchemaExtensions() []SchemaExtensionRegistration {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]SchemaExtensionRegistration, len(h.schemaExt))
	copy(out, h.schemaExt)
	return out
}
