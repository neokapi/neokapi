package backend

import (
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/host/config"
	"github.com/neokapi/neokapi/host/telemetry"
)

// Kapi Desktop sends usage data with the code that the kapi command line uses,
// so one answer, one identifier and one list of events and values
// (telemetry.Events) count for both. The frontend reports what happened, and
// this file and the telemetry package determine what leaves the app.

// sendEvery is the shortest time between two sends. Events wait in a folder
// until the next send, which can be at the next start of the app or of a kapi
// command.
const sendEvery = time.Minute

// usageData is the state of usage data in a running app.
type usageData struct {
	formats telemetry.FormatUse

	mu      sync.Mutex
	started bool
	sent    time.Time
	// sending is closed when the last send has ended.
	sending <-chan struct{}
}

// TelemetryState is what the app settings show about usage data.
type TelemetryState struct {
	// Available is false when a yes would send nothing: this build has no
	// telemetry key, or the environment turns telemetry off. The settings then
	// have no switch for it.
	Available bool `json:"available"`
	// On is true after a yes.
	On bool `json:"on"`
}

// sharedKapiConfig loads the configuration that the kapi command line uses too:
// the same file has the answer and the random identifier. It is read at each
// call, so a `kapi telemetry off` during a session takes effect at once.
func sharedKapiConfig() *config.AppConfig {
	cfg := config.NewAppConfig()
	_ = cfg.Load()
	return cfg
}

// GetTelemetry returns the state for the app settings.
func (a *App) GetTelemetry() TelemetryState {
	return TelemetryState{
		Available: telemetry.Available(),
		On:        telemetry.ConsentOf(sharedKapiConfig()) == telemetry.Yes,
	}
}

// StartTelemetry reports the start of the app and sends the events that wait
// from earlier. It returns whether the app opens its question now. That question
// is counted, so one without an answer comes back once and then no more. Only
// the first call does this: a window can load more than once in one start.
func (a *App) StartTelemetry() bool {
	u := &a.usage
	u.mu.Lock()
	started := u.started
	u.started = true
	u.mu.Unlock()
	if started {
		return false
	}
	a.ReportUsage(telemetry.EventAppOpened, nil)
	cfg := sharedKapiConfig()
	a.sendUsageData(cfg)
	return telemetry.ShouldAsk(cfg) && telemetry.CountAsk(cfg) == nil
}

// SetTelemetryEnabled stores the answer in the shared kapi configuration, as
// `kapi telemetry on` and `kapi telemetry off` do.
func (a *App) SetTelemetryEnabled(enabled bool) error {
	a.usage.formats.Take() // what was used before the answer is not reported
	return telemetry.SetConsent(sharedKapiConfig(), enabled)
}

// ReportUsage records an event of the frontend after a yes, and nothing before
// one. The telemetry package drops an event or a value that is not in its
// lists. The formats that the app has read and written since the last report go
// into an event of their own.
func (a *App) ReportUsage(event string, fields map[string]any) {
	cfg := sharedKapiConfig()
	client := telemetry.New(cfg, telemetry.Options{
		Surface: telemetry.SurfaceDesktop,
		Version: a.GetVersion().Version,
	})
	if client == nil {
		return
	}
	defer client.Close()
	client.Capture(event, fields)
	if read, written := a.usage.formats.Take(); len(read)+len(written) > 0 {
		client.Capture(telemetry.EventFormatsUsed, map[string]any{"formats_read": read, "formats_written": written})
	}
	a.sendUsageData(cfg)
}

// sendUsageData starts a send in the background, at most once in sendEvery.
// With telemetry off, it deletes the events that wait (telemetry.StartFlush).
func (a *App) sendUsageData(cfg *config.AppConfig) {
	u := &a.usage
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.sent.IsZero() && time.Since(u.sent) < sendEvery {
		return
	}
	u.sent = time.Now()
	u.sending = telemetry.StartFlush(cfg)
}

// formatUsed is the registry's report of a format that the app reads or writes.
func (a *App) formatUsed(id registry.FormatID, write bool) {
	a.usage.formats.Used(string(id), write)
}
