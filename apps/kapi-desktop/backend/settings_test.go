package backend

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/host/config"
	"github.com/neokapi/neokapi/host/telemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSettingsDefaults(t *testing.T) {
	s := &settingsStore{
		filePath: filepath.Join(t.TempDir(), "settings.json"),
		settings: AppSettings{Theme: "dark"},
	}
	assert.Equal(t, "dark", s.settings.Theme)
}

func TestSettingsLoad(t *testing.T) {
	defaults := AppSettings{Theme: "system", UILanguage: "en"}
	for _, tc := range []struct {
		name string
		file string
		want AppSettings
	}{
		{"older file omits language", `{"theme":"dark"}`, AppSettings{Theme: "dark", UILanguage: "en"}},
		{"malformed", `{"theme":"dark",`, defaults},
		{"wrong type between valid fields", `{"theme":"dark","samples_dismissed":"yes","ui_language":"qps"}`, defaults},
		{"wrong type in a list", `{"last_open_projects":["a",false],"active_project":"a"}`, defaults},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("KAPI_DESKTOP_CONFIG_DIR", dir)
			path := filepath.Join(dir, "settings.json")
			require.NoError(t, os.WriteFile(path, []byte(tc.file), 0o600))
			store := newSettingsStore()
			assert.Equal(t, tc.want, store.settings)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tc.file, string(data))
		})
	}
}

func TestSettingsLoadPreservesExistingListsOnError(t *testing.T) {
	baseline := func() AppSettings {
		return AppSettings{
			StepsDismissed:   []string{"kept"},
			HiddenLocales:    []string{"en"},
			CustomLocales:    []CustomLocale{{Code: "nb"}},
			LastOpenProjects: []string{"project"},
		}
	}
	s := &settingsStore{filePath: filepath.Join(t.TempDir(), "settings.json"), settings: baseline()}
	file := `{"steps_dismissed":["lost"],"hidden_locales":["qps"],"custom_locales":[{"code":"de"}],"last_open_projects":["other"],"theme":42}`
	require.NoError(t, os.WriteFile(s.filePath, []byte(file), 0o600))
	s.load()
	assert.Equal(t, baseline(), s.settings)
}

func TestSettingsPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")

	s1 := &settingsStore{
		filePath: path,
		settings: AppSettings{Theme: "light"},
	}
	s1.save()

	s2 := &settingsStore{
		filePath: path,
		settings: AppSettings{Theme: "dark"},
	}
	s2.load()
	assert.Equal(t, "light", s2.settings.Theme)
}

func TestAppGetSettings(t *testing.T) {
	app := NewApp()
	settings := app.GetSettings()
	// Theme may have been changed by prior runs; just verify it's non-empty.
	assert.NotEmpty(t, settings.Theme)
}

func TestAppSetTheme(t *testing.T) {
	app := NewApp()
	app.SetTheme("light")
	assert.Equal(t, "light", app.GetTheme())
}

func TestAppSaveSettings(t *testing.T) {
	app := NewApp()
	app.SaveSettings(AppSettings{Theme: "light"})
	settings := app.GetSettings()
	assert.Equal(t, "light", settings.Theme)
}

// isolatedSettingsApp returns an App whose settings store writes to a temp dir
// so session tests never touch the developer's real config.
func isolatedSettingsApp(t *testing.T) *App {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	return &App{settings: &settingsStore{filePath: path, settings: AppSettings{Theme: "system"}}}
}

func TestSessionStateRoundTrip(t *testing.T) {
	app := isolatedSettingsApp(t)

	// Default (nothing saved): no projects, so the frontend shows the Open
	// screen.
	got := app.GetSessionState()
	assert.Empty(t, got.LastOpenProjects)
	assert.Empty(t, got.ActiveProject)

	// Only a recipe that is on disk is restored, so the round trip needs real
	// files behind the remembered paths.
	a := createTempKapi(t, "a")
	b := createTempKapi(t, "b")

	app.SaveSessionState(SessionState{
		LastOpenProjects: []string{a, b, a, ""},
		ActiveProject:    b,
	})

	got = app.GetSessionState()
	// Deduped and empty-filtered, order preserved.
	assert.Equal(t, []string{a, b}, got.LastOpenProjects)
	assert.Equal(t, b, got.ActiveProject)

	// Persists across a fresh store load.
	reloaded := &settingsStore{filePath: app.settings.filePath}
	reloaded.load()
	app2 := &App{settings: reloaded}
	got2 := app2.GetSessionState()
	assert.Equal(t, got.LastOpenProjects, got2.LastOpenProjects)
	assert.Equal(t, got.ActiveProject, got2.ActiveProject)
}

// TestSessionStateDropsGoneProjects covers #2560: a remembered project whose
// recipe is no longer on disk is left out of the restore set, so the frontend
// never opens a tab for it.
func TestSessionStateDropsGoneProjects(t *testing.T) {
	kept := createTempKapi(t, "kept")
	deleted := createTempKapi(t, "deleted")
	moved := createTempKapi(t, "moved")

	require.NoError(t, os.Remove(deleted))                // folder stays, recipe gone
	require.NoError(t, os.RemoveAll(filepath.Dir(moved))) // whole folder gone

	app := isolatedSettingsApp(t)
	app.SaveSessionState(SessionState{
		LastOpenProjects: []string{deleted, kept, moved},
		ActiveProject:    deleted,
	})

	got := app.GetSessionState()
	assert.Equal(t, []string{kept}, got.LastOpenProjects)
	assert.Empty(t, got.ActiveProject, "an active project that is gone must not be restored")

	// The persisted list is untouched, so the recent list can still report
	// where those projects were until the user removes them.
	reloaded := &settingsStore{filePath: app.settings.filePath}
	reloaded.load()
	assert.Equal(t, []string{deleted, kept, moved}, reloaded.settings.LastOpenProjects)
}

// TestSessionStateKeepsActiveWhenOnlyOthersAreGone guards the narrower case
// where the focused project survives and its neighbours do not.
func TestSessionStateKeepsActiveWhenOnlyOthersAreGone(t *testing.T) {
	kept := createTempKapi(t, "kept")
	gone := createTempKapi(t, "gone")
	require.NoError(t, os.RemoveAll(filepath.Dir(gone)))

	app := isolatedSettingsApp(t)
	app.SaveSessionState(SessionState{
		LastOpenProjects: []string{gone, kept},
		ActiveProject:    kept,
	})

	got := app.GetSessionState()
	assert.Equal(t, []string{kept}, got.LastOpenProjects)
	assert.Equal(t, kept, got.ActiveProject)
}

func TestSettingsBackwardCompatibility(t *testing.T) {
	// A legacy settings.json without session fields must still load and keep
	// its existing fields.
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	legacy := `{"theme":"dark","ui_language":"qps"}`
	require.NoError(t, os.WriteFile(path, []byte(legacy), 0o644))

	s := &settingsStore{filePath: path}
	s.load()
	app := &App{settings: s}

	assert.Equal(t, "dark", app.GetTheme())
	assert.Equal(t, "qps", app.GetUILanguage())

	// Saving session state must not clobber the legacy fields.
	app.SaveSessionState(SessionState{LastOpenProjects: []string{"/x.kapi"}})
	reloaded := &settingsStore{filePath: path}
	reloaded.load()
	assert.Equal(t, "dark", reloaded.settings.Theme)
	assert.Equal(t, "qps", reloaded.settings.UILanguage)
}

// The desktop reads the same telemetry settings and machine ID as the CLI.
// Running `kapi telemetry off` also disables desktop analytics.
func TestTelemetryProjectionFollowsSharedConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("KAPI_CONFIG_DIR", dir)

	app := isolatedSettingsApp(t)

	// `kapi telemetry off` writes telemetry.enabled=false to the shared config;
	// the desktop projection must reflect it.
	require.NoError(t, app.SetTelemetryEnabled(false))
	cfg := config.NewAppConfig()
	require.NoError(t, cfg.Load())
	assert.Equal(t, "false", cfg.GetString(telemetry.KeyEnabled))
	assert.True(t, app.GetSettings().TelemetryDisabled, "desktop must honor the CLI's telemetry off")

	// The toggle round-trips through the same shared key the CLI writes.
	require.NoError(t, app.SetTelemetryEnabled(true))
	cfg = config.NewAppConfig()
	require.NoError(t, cfg.Load())
	assert.Equal(t, "true", cfg.GetString(telemetry.KeyEnabled))

	// One machine identity: the desktop reports exactly the shared machine id.
	got := app.GetSettings()
	assert.NotEmpty(t, got.MachineID)
	assert.Equal(t, telemetry.MachineID(cfg), got.MachineID)
	assert.Equal(t, got.MachineID, app.GetSettings().MachineID, "machine id is stable")

	// The notice-shown flag lives in the shared config too.
	require.NoError(t, app.MarkTelemetryNoticeShown())
	assert.True(t, app.GetSettings().TelemetryNoticeShown)
}

// SaveSettings leaves telemetry in the shared kapi config.
func TestSaveSettingsDoesNotPersistTelemetry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("KAPI_CONFIG_DIR", dir)
	app := isolatedSettingsApp(t)

	app.SaveSettings(AppSettings{Theme: "light", TelemetryDisabled: true, MachineID: "should-not-persist"})

	reloaded := &settingsStore{filePath: app.settings.filePath}
	reloaded.load()
	assert.Equal(t, "light", reloaded.settings.Theme)
	assert.False(t, reloaded.settings.TelemetryDisabled, "telemetry opt-out must not land in settings.json")
	assert.Empty(t, reloaded.settings.MachineID, "machine id must not land in settings.json")
}

// TestStartHere_DismissAndRestore: dismissing the home's Start here steps is
// kept across launches, and restoring them brings them back.
func TestStartHere_DismissAndRestore(t *testing.T) {
	app := isolatedSettingsApp(t)
	assert.False(t, app.GetSettings().StartHereDismissed)

	require.NoError(t, app.DismissStartHere())
	reloaded := &settingsStore{filePath: app.settings.filePath}
	reloaded.load()
	assert.True(t, reloaded.settings.StartHereDismissed)

	require.NoError(t, app.RestoreStartHere())
	reloaded = &settingsStore{filePath: app.settings.filePath}
	reloaded.load()
	assert.False(t, reloaded.settings.StartHereDismissed)
}

// TestStartHere_ReportsAWriteThatFailed: a settings file that cannot be
// written is reported rather than passed over.
func TestStartHere_ReportsAWriteThatFailed(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocked, nil, 0o600))
	app := &App{settings: &settingsStore{filePath: filepath.Join(blocked, "settings.json")}}
	require.Error(t, app.DismissStartHere())
}
