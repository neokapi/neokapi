package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/dataroot"

	"github.com/neokapi/neokapi/core/channel"
	"github.com/spf13/viper"
)

// AppConfig holds application-level configuration loaded via Viper.
type AppConfig struct {
	v *viper.Viper
	// set has the keys that Set has set, in lower case. They come before the
	// environment variables.
	set map[string]bool
	// computer is the settings file of the whole computer, and nil without one.
	computer *viper.Viper
}

// NewAppConfig creates a reader for kapi's app configuration: the global config
// file (plugins, formats, flow, the default AI provider/model), plus env-var
// overrides and built-in defaults.
//
// # One path, shared with the writer
//
// The file is pinned to [GlobalConfigFilePath], the function every writer uses
// (SetGlobalConfig, UnsetGlobalConfig, AddGlobalRegistry), so reader and writer
// always name the same file. Two consequences follow:
//
//  1. The working directory is never searched. A project's recipe is also
//     named `kapi.yaml`, and reading it as the app config would empty
//     `ai.provider` inside every project.
//  2. The reader follows the writer's platform directory, which on macOS is
//     not `$HOME/.config/kapi`.
//
// `$HOME/.config/kapi/kapi.yaml` and `/etc/kapi/kapi.yaml` are still read as
// lower-precedence layers, unless $KAPI_CONFIG_DIR is set (see
// legacyConfigPaths).
func NewAppConfig() *AppConfig {
	v := viper.New()
	v.SetConfigType("yaml")
	v.SetConfigFile(GlobalConfigFilePath())

	// Set defaults
	v.SetDefault(KeyFlowChannelBuffer, 64)
	pluginDir := "./plugins"
	if configDir := dataroot.UserConfigDir(); configDir != "" {
		pluginDir = filepath.Join(configDir, "kapi", "plugins")
	}
	v.SetDefault(KeyPluginsDirectory, pluginDir)
	v.SetDefault(KeyPluginsRegistry, DefaultRegistryURL)

	return &AppConfig{v: v, set: map[string]bool{}}
}

// envName is the environment variable of a setting: KAPI_PLUGINS_DIRECTORY for
// plugins.directory.
func envName(key string) string {
	return "KAPI_" + strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
}

// personal reports whether only the person's own file sets key. The block
// `telemetry:` has the answer of the person who uses kapi. Whoever sets an
// environment variable or writes the file of the whole computer can be somebody
// else.
func personal(key string) bool {
	block, _, _ := strings.Cut(strings.ToLower(key), ".")
	return block == "telemetry"
}

// read is the value of key: the one Set has set, else the one of its
// environment variable (personal), else the one of the files and the defaults.
//
// viper's AutomaticEnv is not used here. With it, a variable with the name of a
// whole block hides every setting in the block, as KAPI_TELEMETRY does to
// telemetry.consent.
func read[T any](c *AppConfig, key string, get func(v *viper.Viper, key string) T) T {
	if val := os.Getenv(envName(key)); val != "" && !personal(key) && !c.set[strings.ToLower(key)] {
		one := viper.New()
		one.Set(key, val)
		return get(one, key)
	}
	return get(c.v, key)
}

// NewOverlayAppConfig creates a config reader that layers app-specific config
// on top of the shared kapi config. App-specific settings are read from
// ~/.config/<appName>/<appName>.yaml; shared settings (plugins, formats, flow)
// come from the kapi config.
func NewOverlayAppConfig(appName string, configure func(cfg *AppConfig)) *AppConfig {
	cfg := NewAppConfig()

	overlayPath := GlobalConfigFilePath(appName)
	if _, err := os.Stat(overlayPath); err == nil {
		overlay := viper.New()
		overlay.SetConfigFile(overlayPath)
		overlay.SetConfigType("yaml")
		if err := overlay.ReadInConfig(); err != nil {
			// A present-but-unreadable overlay config is a real error; only
			// a missing file (filtered by os.Stat above) is acceptable.
			fmt.Fprintf(os.Stderr, "Warning: overlay config %s: %v\n", overlayPath, err)
		} else {
			// Merge into the file-layer (not Set) so env vars still beat the
			// overlay file and flag > env > file precedence is preserved.
			if err := cfg.v.MergeConfigMap(overlay.AllSettings()); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: merge overlay config %s: %v\n", overlayPath, err)
			}
		}
	}

	if configure != nil {
		configure(cfg)
	}

	return cfg
}

// ComputerConfigFilePath is the settings file for everybody who uses the
// computer: /etc/kapi/kapi.yaml. kapi reads it and never writes it.
func ComputerConfigFilePath() string {
	return filepath.Join(dataroot.SystemConfigDir(), "kapi", "kapi.yaml")
}

// legacyConfigPaths are pre-existing app-config locations kept readable as
// lower-precedence layers beneath the pinned global file, so an installation
// that already had one keeps working:
//
//   - `$HOME/.config/kapi/kapi.yaml`, the location the old reader searched and
//     the docs name. On Linux it *is* the pinned path (os.UserConfigDir honours
//     XDG), so this entry is a no-op there; on macOS os.UserConfigDir resolves to
//     `~/Library/Application Support`, and a hand-written config at the
//     documented path must not stop being read just because the reader stopped
//     guessing.
//   - `/etc/kapi/kapi.yaml`, the settings for everybody who uses the computer
//     (ComputerString).
//
// The working directory is deliberately absent: `./kapi.yaml` is a project
// recipe, not app configuration, and searching it is what made `kapi models
// default` unreadable inside any project (see NewAppConfig). A path equal to the
// pinned file is skipped, so nothing is read twice.
//
// With $KAPI_CONFIG_DIR set there are none: that directory is the whole
// configuration, so a run that names one never picks up a setting from the
// person's own or the machine's.
func legacyConfigPaths() []string {
	if os.Getenv(EnvConfigDir) != "" {
		return nil
	}
	paths := []string{ComputerConfigFilePath()}
	if home, err := dataroot.UserHomeDir(); err == nil {
		paths = append([]string{filepath.Join(home, ".config", "kapi", "kapi.yaml")}, paths...)
	}
	pinned := GlobalConfigFilePath()
	return slices.DeleteFunc(paths, func(p string) bool { return p == pinned })
}

// Load reads the configuration file, then merges any legacy location underneath
// it. A missing file is not an error, an unconfigured kapi runs on its built-in
// defaults.
//
// Precedence is per **top-level block**, not per leaf: if the pinned file
// mentions `ai:` at all, the legacy file's whole `ai:` block is ignored rather
// than merged leaf by leaf. Deliberate, a half-merged block is the harder thing
// to reason about, and the file kapi writes always writes a complete block.
func (c *AppConfig) Load() error {
	if err := c.v.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if errors.As(err, &notFound) || errors.Is(err, os.ErrNotExist) {
			// Nothing stored yet; fall through to the legacy layers.
		} else {
			return err
		}
	}
	c.mergeLegacyLayers()
	return nil
}

// mergeLegacyLayers folds each legacy config file into the defaults layer,
// skipping any top-level block the pinned file already declares (see Load on why
// the granularity is the block). Best-effort: a legacy file that cannot be parsed
// is reported and skipped rather than failing the run, since it is not the file
// kapi writes.
//
// A personal block of the computer's file is left out (personal). ComputerString
// reads it.
func (c *AppConfig) mergeLegacyLayers() {
	for _, path := range legacyConfigPaths() {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		layer := viper.New()
		layer.SetConfigFile(path)
		layer.SetConfigType("yaml")
		if err := layer.ReadInConfig(); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: config %s: %v\n", path, err)
			continue
		}
		ofComputer := path == ComputerConfigFilePath()
		if ofComputer {
			c.computer = layer
		}
		for key, val := range layer.AllSettings() {
			if c.v.InConfig(key) {
				continue // the pinned file already decided this key
			}
			if ofComputer && personal(key) {
				continue
			}
			c.v.SetDefault(key, val)
		}
	}
}

// Viper returns the underlying Viper instance, for its defaults and its file.
// Read a setting with the methods of AppConfig: they apply the environment
// variables.
func (c *AppConfig) Viper() *viper.Viper {
	return c.v
}

// GetString returns a string config value.
func (c *AppConfig) GetString(key string) string {
	return read(c, key, (*viper.Viper).GetString)
}

// ComputerString returns the value of key in the settings file of the whole
// computer (ComputerConfigFilePath), whatever the person's own file has. It is
// empty when that file does not set key, and when $KAPI_CONFIG_DIR is set.
func (c *AppConfig) ComputerString(key string) string {
	if c.computer == nil {
		return ""
	}
	return c.computer.GetString(key)
}

// GetInt returns an integer config value.
func (c *AppConfig) GetInt(key string) int {
	return read(c, key, (*viper.Viper).GetInt)
}

// GetBool returns a boolean config value.
func (c *AppConfig) GetBool(key string) bool {
	return read(c, key, (*viper.Viper).GetBool)
}

// Set sets a config value.
func (c *AppConfig) Set(key string, value any) {
	c.v.Set(key, value)
	c.set[strings.ToLower(key)] = true
}

// ChannelBuffer returns the configured channel buffer size.
func (c *AppConfig) ChannelBuffer() int {
	return c.GetInt(KeyFlowChannelBuffer)
}

// PluginDirectory returns the configured plugin directory.
func (c *AppConfig) PluginDirectory() string {
	return c.GetString(KeyPluginsDirectory)
}

// Language returns the configured target locale for CLI/UI output
// (BCP-47, e.g. "fr"). Empty when unset, the i18n.Resolve chain
// then falls back to KAPI_LANG / LC_ALL / LANG.
func (c *AppConfig) Language() string {
	return c.GetString(KeyLanguage)
}

// RegistryURL returns the URL of the remote plugin registry.
func (c *AppConfig) RegistryURL() string {
	return c.GetString(KeyPluginsRegistry)
}

// UpdateChannel returns the release channel `kapi update` and the background
// update notifier track. A persisted update.channel (or KAPI_UPDATE_CHANNEL env)
// is the sticky source of truth; when unset it falls back to the channel inferred
// from the running build (a prerelease build defaults to "beta"), so a fresh beta
// install tracks beta without configuration. The persisted preference outlives a
// later update to a final (non-prerelease) version, see EnsureChannelPinned.
func (c *AppConfig) UpdateChannel() string {
	if ch := c.GetString(KeyUpdateChannel); ch != "" {
		return ch // explicit KAPI_UPDATE_CHANNEL env or kapi.yaml update.channel
	}
	return channel.Resolve() // shared persisted preference, else inferred from build
}

// EnsureChannelPinned makes beta-channel membership sticky via the shared
// channel preference (core/channel), so the CLI and the desktop apps all honor
// it. The first time a prerelease build runs with nothing pinned and no
// KAPI_UPDATE_CHANNEL override, beta is persisted, so a beta user stays on the
// fast track after updating to a final release (the beta channel also serves
// finals, so its version no longer infers "beta"). A pre-existing kapi.yaml
// update.channel is treated as an explicit choice and left untouched. Best-effort.
func (c *AppConfig) EnsureChannelPinned(_ ...string) {
	if c.v.InConfig(KeyUpdateChannel) {
		return // an explicit kapi.yaml choice already exists
	}
	channel.EnsurePinned()
}

// RegistryEntry represents a named plugin registry.
type RegistryEntry struct {
	Name     string   `yaml:"name"               json:"name"`
	URL      string   `yaml:"url"                json:"url"`
	Channels []string `yaml:"channels,omitempty" json:"channels,omitempty"`
}

// DefaultRegistryURL is the official neokapi plugin registry.
const DefaultRegistryURL = "https://neokapi.github.io/registry/manifest-plugins.json"

// DefaultUpdateChannel is the stable release channel. It is the ultimate
// fallback; the effective default for an unconfigured build is version.Channel()
// (a prerelease build defaults to "beta"), see UpdateChannel.
const DefaultUpdateChannel = "stable"

// EnvConfigDir is the environment variable that names the directory kapi keeps
// its configuration in. When it is set, that directory is the whole
// configuration: the settings, the provider list, the plugins' settings and the
// server sign-in live beneath it, no other settings file is read, and the
// secrets in the OS keychain carry a name of their own (core/keychain).
const EnvConfigDir = "KAPI_CONFIG_DIR"

// EnvUpdateChannel is the environment variable that overrides the update channel
// for both the CLI and the desktop apps.
const EnvUpdateChannel = "KAPI_UPDATE_CHANNEL"

// Config key constants for use with Get/Set/BindEnv to avoid scattered magic strings.
const (
	KeyFlowChannelBuffer = "flow.channelBuffer"
	KeyPluginsDirectory  = "plugins.directory"
	KeyPluginsRegistry   = "plugins.registry"
	KeyFormatsPriorities = "formats.priorities"
	// KeyFormatsEngine is the format engine preferred for a file whose
	// extension both a built-in format and a plugin's claim: "native" or a
	// plugin name. A recipe's defaults.engine and the --engine flag rank
	// above it; unset prefers the built-in formats.
	KeyFormatsEngine = "formats.engine"
	KeyLanguage      = "language"
	KeyUpdateChannel = "update.channel"
	// KeyAIProvider / KeyAIModel are the default AI provider and model used by AI
	// tools (ai-translate, qa, voice-check, …) and flows when no
	// --provider/--model flag or recipe default is given. Set e.g. to "ollama"
	// (with ai.model "llama3.2:3b") to run locally by default. An explicit flag,
	// inline config, or project recipe default still wins.
	KeyAIProvider = "ai.provider"
	KeyAIModel    = "ai.model"
)

// Registries returns the configured list of plugin registries.
// If the "registries" key is set, those entries are returned.
// Otherwise, falls back to "plugins.registry" wrapped as a single entry named "default".
func (c *AppConfig) Registries() []RegistryEntry {
	raw := c.v.Get("registries")
	if raw != nil {
		if entries := parseRegistryEntries(raw); len(entries) > 0 {
			return entries
		}
	}
	// Fallback to single registry URL.
	url := c.GetString(KeyPluginsRegistry)
	if url == "" {
		url = DefaultRegistryURL
	}
	return []RegistryEntry{{Name: "default", URL: url}}
}

// parseRegistryEntries converts Viper's raw any into []RegistryEntry.
// Handles both []any (from YAML) and []map[string]any (from Set).
func parseRegistryEntries(raw any) []RegistryEntry {
	switch v := raw.(type) {
	case []any:
		var entries []RegistryEntry
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if e, ok := registryEntryFromMap(m); ok {
					entries = append(entries, e)
				}
			}
		}
		return entries
	case []map[string]any:
		var entries []RegistryEntry
		for _, m := range v {
			if e, ok := registryEntryFromMap(m); ok {
				entries = append(entries, e)
			}
		}
		return entries
	default:
		return nil
	}
}

// registryEntryFromMap extracts a RegistryEntry from a map.
func registryEntryFromMap(m map[string]any) (RegistryEntry, bool) {
	name, _ := m["name"].(string)
	url, _ := m["url"].(string)
	if name == "" || url == "" {
		return RegistryEntry{}, false
	}
	e := RegistryEntry{Name: name, URL: url}
	if raw, ok := m["channels"]; ok {
		e.Channels = parseStringSlice(raw)
	}
	return e, true
}

// parseStringSlice converts an any to []string.
func parseStringSlice(raw any) []string {
	switch v := raw.(type) {
	case []any:
		var out []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return v
	default:
		return nil
	}
}

// GlobalConfigFilePath returns the path to the global config file
// for the given app name (e.g. ~/.config/kapi/kapi.yaml).
// If no app name is provided, defaults to "kapi".
//
// Resolution order:
//
//  1. The per-app env override <NAME>_CONFIG_DIR, with hyphens mapped to
//     underscores (e.g. "kapi-desktop" → KAPI_DESKTOP_CONFIG_DIR), so
//     hyphenated app names get a legal environment variable name.
//  2. EnvConfigDir, which nests a sibling app under kapi's config root
//     ($KAPI_CONFIG_DIR/<name>/<name>.yaml). This is what makes the isolation
//     contract whole: `kapi config set bowrain.…` writes a *plugin's* config
//     file, so pinning KAPI_CONFIG_DIR must contain that write too, otherwise
//     an isolated run reaches into the developer's real home.
//  3. The OS user config dir.
func GlobalConfigFilePath(appName ...string) string {
	name := "kapi"
	if len(appName) > 0 && appName[0] != "" {
		name = appName[0]
	}
	envKey := strings.ToUpper(strings.ReplaceAll(name, "-", "_")) + "_CONFIG_DIR"
	if dir := os.Getenv(envKey); dir != "" {
		return filepath.Join(dir, name+".yaml")
	}
	if dir := os.Getenv(EnvConfigDir); dir != "" {
		if name == "kapi" {
			return filepath.Join(dir, "kapi.yaml")
		}
		return filepath.Join(dir, name, name+".yaml")
	}
	configDir := dataroot.UserConfigDir()
	return filepath.Join(configDir, name, name+".yaml")
}

// SetGlobalConfig sets a key-value pair in the global config file.
// The file is loaded, updated, and written back as YAML.
// If an app name is provided, it determines the config path;
// otherwise defaults to "kapi".
func SetGlobalConfig(key, value string, appName ...string) error {
	path := GlobalConfigFilePath(appName...)

	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("yaml")

	// Try to read existing config (ignore not-found).
	_ = v.ReadInConfig()

	v.Set(key, value)

	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return v.WriteConfigAs(path)
}

// UnsetGlobalConfig removes a key from the global config file, restoring the
// built-in default. Viper has no delete, so the file is read, the key pruned
// from the nested settings map, and the result written back. Removing the last
// leaf of a nested block prunes the now-empty parent too, so an unset leaves no
// hollow `ai: {}` behind. It reports whether the key was present.
func UnsetGlobalConfig(key string, appName ...string) (bool, error) {
	path := GlobalConfigFilePath(appName...)
	if _, err := os.Stat(path); err != nil {
		return false, nil // nothing stored: unsetting is a no-op, not an error
	}

	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("yaml")
	if err := v.ReadInConfig(); err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}

	settings := v.AllSettings()
	if !pruneKey(settings, strings.Split(strings.ToLower(key), ".")) {
		return false, nil
	}

	out := viper.New()
	out.SetConfigFile(path)
	out.SetConfigType("yaml")
	for k, val := range settings {
		out.Set(k, val)
	}
	if err := out.WriteConfigAs(path); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	return true, nil
}

// pruneKey deletes the dotted path from a nested settings map, dropping any
// parent left empty. It reports whether something was removed.
func pruneKey(m map[string]any, path []string) bool {
	if len(path) == 0 {
		return false
	}
	head := path[0]
	if len(path) == 1 {
		if _, ok := m[head]; !ok {
			return false
		}
		delete(m, head)
		return true
	}
	child, ok := m[head].(map[string]any)
	if !ok {
		return false
	}
	if !pruneKey(child, path[1:]) {
		return false
	}
	if len(child) == 0 {
		delete(m, head)
	}
	return true
}

// GlobalConfigValues reads the flat, dotted key → value map stored in an app's
// global config file. Unlike AppConfig it reads only that one file, no env
// vars, no defaults, no search path, so a listing can say what is actually
// persisted and where, which is what `kapi config list` reports.
func GlobalConfigValues(appName ...string) (map[string]string, error) {
	path := GlobalConfigFilePath(appName...)
	if _, err := os.Stat(path); err != nil {
		return map[string]string{}, nil
	}
	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("yaml")
	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	out := make(map[string]string, len(v.AllKeys()))
	for _, k := range v.AllKeys() {
		out[k] = v.GetString(k)
	}
	return out, nil
}

// FormatEngine returns the configured default format engine ("native" or a
// plugin name), or "" when unset.
func (c *AppConfig) FormatEngine() string {
	return strings.TrimSpace(c.GetString(KeyFormatsEngine))
}

// FormatPriorities returns the configured format priority overrides.
// The map keys are format names and values are priority integers.
// Higher values are preferred when multiple formats match the same
// MIME type or file extension.
func (c *AppConfig) FormatPriorities() map[string]int {
	result := make(map[string]int)
	sub := read(c, KeyFormatsPriorities, (*viper.Viper).GetStringMap)
	for name, val := range sub {
		switch v := val.(type) {
		case int:
			result[name] = v
		case int64:
			result[name] = int(v)
		case float64:
			result[name] = int(v)
		}
	}
	return result
}
