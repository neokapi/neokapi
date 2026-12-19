package backend

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/neokapi/neokapi/host/config"
	"github.com/neokapi/neokapi/host/telemetry"
)

// AppSettings holds persisted user preferences.
type AppSettings struct {
	Theme            string `json:"theme"`                       // "system", "dark", or "light"
	UILanguage       string `json:"ui_language,omitempty"`       // BCP-47 UI language code, e.g. "en" or "qps"
	SamplesDismissed bool   `json:"samples_dismissed,omitempty"` // true after user dismisses sample project cards
	// StartHereDismissed is true after the person dismisses the home's Start
	// here steps. Settings can bring them back.
	StartHereDismissed bool `json:"start_here_dismissed,omitempty"`
	// StepsDismissed are the workspace keys of the projects whose first
	// steps the person dismissed from the Map.
	StepsDismissed []string       `json:"steps_dismissed,omitempty"`
	HiddenLocales  []string       `json:"hidden_locales,omitempty"` // locale codes to hide from selectors
	CustomLocales  []CustomLocale `json:"custom_locales,omitempty"` // additional locales not in the well-known list

	// LastOpenProjects is the ordered list of project recipe paths that
	// were open when the app last persisted its session. Most-recently
	// activated first. The frontend restores these tabs at startup.
	LastOpenProjects []string `json:"last_open_projects,omitempty"`

	// ActiveProject is the recipe path of the project tab that was active
	// (focused) in the last session. Empty when no project was open.
	ActiveProject string `json:"active_project,omitempty"`

	// TelemetryDisabled, TelemetryNoticeShown and MachineID are NOT persisted
	// in settings.json. They are a read-only projection of the shared kapi
	// telemetry state that `kapi telemetry on|off` also drives. GetSettings
	// fills them from the kapi config store (via telemetry.Resolve), so
	// DO_NOT_TRACK, CI and the CLI toggle all apply, and the machine reports a
	// single identity. Writes go through SetTelemetryEnabled /
	// MarkTelemetryNoticeShown, not SaveSettings.
	TelemetryDisabled    bool   `json:"telemetry_disabled,omitempty"`
	TelemetryNoticeShown bool   `json:"telemetry_notice_shown,omitempty"`
	MachineID            string `json:"machine_id,omitempty"`
}

// CustomLocale is a user-defined locale with code and display name.
type CustomLocale struct {
	Code        string `json:"code"`
	DisplayName string `json:"display_name,omitempty"`
}

// SessionState is the persisted session the frontend restores at startup:
// which projects to reopen and which of them was active.
type SessionState struct {
	LastOpenProjects []string `json:"lastOpenProjects"`
	ActiveProject    string   `json:"activeProject"`
}

// settingsStore manages user preferences.
type settingsStore struct {
	mu       sync.Mutex
	filePath string
	settings AppSettings
}

func newSettingsStore() *settingsStore {
	path := filepath.Join(desktopConfigDir(), "settings.json")

	s := &settingsStore{
		filePath: path,
		settings: AppSettings{Theme: "system", UILanguage: "en"},
	}
	s.load()
	return s
}

func (s *settingsStore) load() {
	data, err := os.ReadFile(s.filePath)
	if err != nil {
		return
	}
	// Older files inherit defaults for fields they omit. Decode into a
	// separate copy because Unmarshal can reuse slice storage and apply
	// some fields even when it returns a type error.
	next := s.settings
	next.StepsDismissed = slices.Clone(next.StepsDismissed)
	next.HiddenLocales = slices.Clone(next.HiddenLocales)
	next.CustomLocales = slices.Clone(next.CustomLocales)
	next.LastOpenProjects = slices.Clone(next.LastOpenProjects)
	if err := json.Unmarshal(data, &next); err != nil {
		return
	}
	s.settings = next
}

func (s *settingsStore) save() {
	_ = s.persist()
}

// persist writes the settings file and reports a failure, for a caller that
// tells the person their change was not kept.
func (s *settingsStore) persist() error {
	data, err := json.MarshalIndent(s.settings, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.filePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create the settings folder: %w", err)
	}

	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write the settings: %w", err)
	}
	if err := os.Rename(tmp, s.filePath); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace the settings: %w", err)
	}
	return nil
}

// --- App methods ---

// sharedKapiConfig loads the kapi config store the CLI also uses: the same
// file `kapi telemetry on|off` and the shared machine ID are written to. Read
// fresh each call so a CLI toggle taken while the desktop is running is seen.
func sharedKapiConfig() *config.AppConfig {
	cfg := config.NewAppConfig()
	_ = cfg.Load()
	return cfg
}

// GetSettings returns the current app settings, with the telemetry projection
// filled from the shared kapi config so the desktop and the CLI agree on
// whether analytics run and on the machine's identity.
func (a *App) GetSettings() AppSettings {
	a.settings.mu.Lock()
	s := a.settings.settings
	a.settings.mu.Unlock()

	cfg := sharedKapiConfig()
	s.TelemetryDisabled = !telemetry.Resolve(cfg).Enabled
	s.TelemetryNoticeShown = cfg.GetBool(telemetry.KeyNoticeShown)
	s.MachineID = telemetry.MachineID(cfg)
	return s
}

// SaveSettings persists the desktop-only app settings (theme, tabs, samples,
// locale). The telemetry projection is never written here. It belongs to the
// shared kapi config and is set through SetTelemetryEnabled /
// MarkTelemetryNoticeShown.
func (a *App) SaveSettings(s AppSettings) {
	s.TelemetryDisabled = false
	s.TelemetryNoticeShown = false
	s.MachineID = ""
	a.settings.mu.Lock()
	defer a.settings.mu.Unlock()
	a.settings.settings = s
	a.settings.save()
}

// SetTelemetryEnabled writes the shared anonymous-analytics opt-out to the kapi
// config store, under the key `kapi telemetry on|off` writes, so one toggle
// governs both the CLI and the desktop.
func (a *App) SetTelemetryEnabled(enabled bool) error {
	value := "true"
	if !enabled {
		value = "false"
		// What was recorded before the opt-out and not yet sent goes too.
		defer telemetry.DiscardSpool()
	}
	return config.SetGlobalConfig(telemetry.KeyEnabled, value)
}

// MarkTelemetryNoticeShown records in the shared kapi config that the one-time
// first-run telemetry notice has been displayed, so the CLI's first-run notice
// and the desktop's do not both fire on one machine.
func (a *App) MarkTelemetryNoticeShown() error {
	return config.SetGlobalConfig(telemetry.KeyNoticeShown, "true")
}

// GetTheme returns the current theme preference.
func (a *App) GetTheme() string {
	a.settings.mu.Lock()
	defer a.settings.mu.Unlock()
	return a.settings.settings.Theme
}

// SetTheme updates the theme preference.
func (a *App) SetTheme(theme string) {
	a.settings.mu.Lock()
	defer a.settings.mu.Unlock()
	a.settings.settings.Theme = theme
	a.settings.save()
}

// GetUILanguage returns the persisted UI language code (e.g. "en", "qps").
func (a *App) GetUILanguage() string {
	a.settings.mu.Lock()
	defer a.settings.mu.Unlock()
	if a.settings.settings.UILanguage == "" {
		return "en"
	}
	return a.settings.settings.UILanguage
}

// SetUILanguage updates the UI language preference and rebuilds the
// metadata Translator so the very next ListTools/ListFormats/etc. call
// returns strings in the new locale, with no desktop restart.
// Frontend updates are single-threaded (one user toggling settings);
// the SetLocale call re-resolves catalogs, which is cheap (cached MO
// reads).
func (a *App) SetUILanguage(lang string) {
	a.settings.mu.Lock()
	a.settings.settings.UILanguage = lang
	a.settings.save()
	a.settings.mu.Unlock()
	a.SetLocale(lang)
}

// DismissSamples marks the sample project cards as dismissed.
func (a *App) DismissSamples() {
	a.settings.mu.Lock()
	defer a.settings.mu.Unlock()
	a.settings.settings.SamplesDismissed = true
	a.settings.save()
}

// DismissStartHere hides the home's Start here steps.
func (a *App) DismissStartHere() error {
	a.settings.mu.Lock()
	defer a.settings.mu.Unlock()
	a.settings.settings.StartHereDismissed = true
	return a.settings.persist()
}

// RestoreStartHere shows the home's Start here steps again.
func (a *App) RestoreStartHere() error {
	a.settings.mu.Lock()
	defer a.settings.mu.Unlock()
	a.settings.settings.StartHereDismissed = false
	return a.settings.persist()
}

// DismissOverviewSteps hides the first steps on the Overview of a tab's project, for
// that project on this machine.
func (a *App) DismissOverviewSteps(tabID string) error {
	op := a.getOpenProject(tabID)
	if op == nil {
		return fmt.Errorf("project tab %q not found", tabID)
	}
	key := string(op.workspaceKey)
	if key == "" {
		return nil
	}
	a.settings.mu.Lock()
	defer a.settings.mu.Unlock()
	if slices.Contains(a.settings.settings.StepsDismissed, key) {
		return nil
	}
	a.settings.settings.StepsDismissed = append(a.settings.settings.StepsDismissed, key)
	return a.settings.persist()
}

// overviewStepsDismissed reports whether the person dismissed the first steps of
// the project a workspace key names.
func (a *App) overviewStepsDismissed(key string) bool {
	a.settings.mu.Lock()
	defer a.settings.mu.Unlock()
	return slices.Contains(a.settings.settings.StepsDismissed, key)
}

// GetSessionState returns the tabs to restore and the active project.
// It omits missing recipes. The frontend opens the home screen if no
// tabs remain and saves the session after restoring it. The workspace
// registry supplies the separate list of recent folders.
func (a *App) GetSessionState() SessionState {
	a.settings.mu.Lock()
	s := a.settings.settings
	a.settings.mu.Unlock()

	paths := make([]string, 0, len(s.LastOpenProjects))
	for _, p := range s.LastOpenProjects {
		if p == "" {
			continue
		}
		if ok, _ := recipeStatus(p); !ok {
			continue
		}
		paths = append(paths, p)
	}
	active := s.ActiveProject
	if active != "" {
		if ok, _ := recipeStatus(active); !ok {
			active = ""
		}
	}
	return SessionState{
		LastOpenProjects: paths,
		ActiveProject:    active,
	}
}

// SaveSessionState persists the session so the next launch can restore the
// open tabs. The frontend calls this whenever the open-project set or the
// active tab changes (and at shutdown).
func (a *App) SaveSessionState(state SessionState) {
	a.settings.mu.Lock()
	defer a.settings.mu.Unlock()
	paths := make([]string, 0, len(state.LastOpenProjects))
	seen := make(map[string]bool, len(state.LastOpenProjects))
	for _, p := range state.LastOpenProjects {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
	}
	a.settings.settings.LastOpenProjects = paths
	a.settings.settings.ActiveProject = state.ActiveProject
	a.settings.save()
}
