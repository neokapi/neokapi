package backend

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/host/config"
	"github.com/neokapi/neokapi/host/telemetry"
)

// usageServer is a local endpoint that keeps the events it gets.
type usageServer struct {
	mu     sync.Mutex
	events []map[string]any
}

// usageApp is an app of a build with a telemetry key and a local endpoint, on a
// machine with no answer yet.
func usageApp(t *testing.T) (*App, *usageServer) {
	t.Helper()
	for _, name := range []string{telemetry.EnvOptOut, telemetry.EnvDoNotTrack, telemetry.EnvCI, "KAPI_TELEMETRY_ENABLED", "KAPI_TELEMETRY_CONSENT"} {
		t.Setenv(name, "")
	}
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := &usageServer{}
	ts := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Batch []map[string]any `json:"batch"`
		}
		_ = json.Unmarshal(body, &payload)
		srv.mu.Lock()
		defer srv.mu.Unlock()
		srv.events = append(srv.events, payload.Batch...)
	}))
	t.Cleanup(ts.Close)
	telemetry.Configure("phc_test", ts.URL)
	t.Cleanup(func() { telemetry.Configure("", "") })
	app := isolatedSettingsApp(t)
	t.Cleanup(func() {
		if app.usage.sending != nil {
			<-app.usage.sending
		}
	})
	return app, srv
}

func storedUsage(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(telemetry.SpoolDir(), "ev-*.json"))
	require.NoError(t, err)
	var events []string
	for _, f := range files {
		data, err := os.ReadFile(f)
		require.NoError(t, err)
		events = append(events, string(data))
	}
	return events
}

// The app writes nothing before the answer. A yes of the app is a yes for the
// command line, and a no deletes what was not sent.
func TestUsageDataFollowsTheAnswer(t *testing.T) {
	app, _ := usageApp(t)
	assert.Equal(t, TelemetryState{Available: true}, app.GetTelemetry())
	app.formatUsed("html", false)
	app.ReportUsage(telemetry.EventAppOpened, nil)
	assert.NoDirExists(t, telemetry.SpoolDir())
	entries, err := os.ReadDir(os.Getenv("KAPI_CONFIG_DIR"))
	require.NoError(t, err)
	assert.Empty(t, entries)

	require.NoError(t, app.SetTelemetryEnabled(true))
	assert.Equal(t, TelemetryState{Available: true, On: true}, app.GetTelemetry())
	assert.Equal(t, telemetry.Yes, telemetry.ConsentOf(sharedKapiConfig()))
	app.usage.sent = time.Now() // the event stays in the folder
	app.ReportUsage(telemetry.EventPageview, map[string]any{"route": "home"})
	events := storedUsage(t)
	require.Len(t, events, 1)
	assert.Contains(t, events[0], `"route":"home"`)
	assert.Contains(t, events[0], `"surface":"kapi-desktop"`)

	require.NoError(t, app.SetTelemetryEnabled(false))
	assert.Equal(t, TelemetryState{Available: true}, app.GetTelemetry())
	assert.NoDirExists(t, telemetry.SpoolDir())
	assert.Empty(t, sharedKapiConfig().GetString(telemetry.KeyMachineID))
}

// The question comes at the first start, once more at the next one when it had
// no answer, and never again.
func TestTheAppAsksAtMostTwice(t *testing.T) {
	first, _ := usageApp(t)
	assert.True(t, first.StartTelemetry())
	assert.False(t, first.StartTelemetry(), "once for each start")
	assert.True(t, isolatedSettingsApp(t).StartTelemetry())
	assert.False(t, isolatedSettingsApp(t).StartTelemetry())
}

func TestTheAppDoesNotAskAfterAnAnswer(t *testing.T) {
	for _, yes := range []bool{true, false} {
		app, _ := usageApp(t)
		require.NoError(t, telemetry.SetConsent(sharedKapiConfig(), yes))
		assert.False(t, app.StartTelemetry())
	}
}

// A window that loads twice in one start of the app counts as one start.
func TestAStartIsReportedOnce(t *testing.T) {
	app, srv := usageApp(t)
	require.NoError(t, telemetry.SetConsent(sharedKapiConfig(), true))
	app.StartTelemetry()
	app.StartTelemetry()
	<-app.usage.sending
	<-telemetry.StartFlush(sharedKapiConfig())

	srv.mu.Lock()
	defer srv.mu.Unlock()
	require.Len(t, srv.events, 1)
	assert.Equal(t, telemetry.EventAppOpened, srv.events[0]["event"])
}

// Without a key, or with DO_NOT_TRACK, a yes would send nothing.
func TestTheAppOffersNoChoiceWhereNothingIsSent(t *testing.T) {
	app, _ := usageApp(t)
	t.Setenv(telemetry.EnvDoNotTrack, "1")
	assert.False(t, app.GetTelemetry().Available)
	assert.False(t, app.StartTelemetry())
	t.Setenv(telemetry.EnvDoNotTrack, "")
	telemetry.Configure("", "")
	assert.False(t, app.GetTelemetry().Available)
	assert.False(t, app.StartTelemetry())
}

// A no in the settings file of the whole computer counts in the app too, also
// after a yes.
func TestTheAppFollowsANoForTheWholeComputer(t *testing.T) {
	app, _ := usageApp(t)
	t.Setenv("KAPI_CONFIG_DIR", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	require.NoError(t, app.SetTelemetryEnabled(true))
	require.True(t, app.mayCount())

	file := config.ComputerConfigFilePath()
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte("telemetry:\n  consent: no\n"), 0o600))
	t.Cleanup(func() { require.NoError(t, os.Remove(file)) })
	assert.False(t, app.GetTelemetry().Available)
	assert.False(t, app.mayCount())
	app.ReportUsage(telemetry.EventPageview, map[string]any{"route": "home"})
	assert.Empty(t, storedUsage(t))
}

// The name of a project's own flow and of a format that is not ours stay on
// this machine.
func TestNamesOfAProjectAreNeverSent(t *testing.T) {
	app, srv := usageApp(t)
	require.NoError(t, config.SetGlobalConfig(telemetry.KeyConsent, string(telemetry.Yes)))
	app.formatUsed(registry.FormatID("acme-contracts"), false)
	app.formatUsed("openxml", true)
	app.ReportUsage(telemetry.EventFlowStarted, map[string]any{"flow": "acme-merger-pass", "file": "acme.docx"})
	app.ReportUsage(telemetry.EventFlowStarted, map[string]any{"flow": "translate"})
	app.ReportUsage("acme-event", nil)
	<-app.usage.sending
	<-telemetry.StartFlush(sharedKapiConfig())

	srv.mu.Lock()
	defer srv.mu.Unlock()
	data, err := json.Marshal(srv.events)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "acme")
	require.Len(t, srv.events, 3)
	properties := map[string][]any{}
	for _, ev := range srv.events {
		for key, value := range ev["properties"].(map[string]any) {
			properties[key] = append(properties[key], value)
		}
	}
	assert.ElementsMatch(t, []any{"own", "translate"}, properties["flow"])
	assert.Equal(t, []any{[]any{"plugin"}}, properties["formats_read"])
	assert.Equal(t, []any{[]any{"openxml"}}, properties["formats_written"])
}
