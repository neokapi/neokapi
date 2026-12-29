package backend

import (
	"slices"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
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

// reportActionsAfter is how long the counts of actions stay in memory while the
// app is open. The app reports them when it closes, and with the next event
// after this time. Tests set it.
var reportActionsAfter = 24 * time.Hour

// usageData is the state of usage data in a running app.
type usageData struct {
	formats telemetry.FormatUse
	actions telemetry.ActionUse
	clicks  telemetry.ClickUse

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
	cfg := sharedKapiConfig()
	return TelemetryState{
		Available: telemetry.Available(cfg),
		On:        telemetry.ConsentOf(cfg) == telemetry.Yes,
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
	a.dropUsage() // what was used before the answer is not reported
	return telemetry.SetConsent(sharedKapiConfig(), enabled)
}

// ReportUsage records an event of the frontend after a yes, and nothing before
// one. The telemetry package drops an event or a value that is not in its
// lists. The formats that the app has read and written since the last report go
// into an event of their own, and so do the clicks. An action is counted with those of the backend
// (actionUsed).
func (a *App) ReportUsage(event string, fields map[string]any) {
	if event == telemetry.EventActionUsed {
		if action, ok := fields["action"].(string); ok {
			a.actionUsed(action)
		}
		return
	}
	cfg := sharedKapiConfig()
	client := a.usageClient(cfg)
	if client == nil {
		a.dropUsage()
		return
	}
	defer client.Close()
	client.Capture(event, fields)
	a.captureFormats(client)
	a.usage.clicks.Capture(client)
	if a.usage.actions.Age() >= reportActionsAfter {
		a.captureActions(client)
	}
	a.sendUsageData(cfg)
}

// reportUsageAtClose records the formats, the actions and the clicks that have
// not been reported. The next start of the app or of a kapi command sends them.
func (a *App) reportUsageAtClose() {
	client := a.usageClient(sharedKapiConfig())
	if client == nil {
		return
	}
	defer client.Close()
	a.captureFormats(client)
	a.captureActions(client)
	a.usage.clicks.Capture(client)
}

// usageClient returns nil when there is no yes, or when this build sends
// nothing.
func (a *App) usageClient(cfg *config.AppConfig) *telemetry.Client {
	return telemetry.New(cfg, telemetry.Options{
		Surface: telemetry.SurfaceDesktop,
		Version: a.GetVersion().Version,
	})
}

func (a *App) captureFormats(client *telemetry.Client) {
	if read, written := a.usage.formats.Take(); len(read)+len(written) > 0 {
		client.Capture(telemetry.EventFormatsUsed, map[string]any{"formats_read": read, "formats_written": written})
	}
}

func (a *App) captureActions(client *telemetry.Client) {
	for action, calls := range a.usage.actions.Take() {
		client.Capture(telemetry.EventActionUsed, map[string]any{"action": action, "calls": calls})
	}
}

// dropUsage forgets what was used and not reported.
func (a *App) dropUsage() {
	a.usage.formats.Take()
	a.usage.actions.Take()
	a.usage.clicks.Capture(nil)
}

// actionUsed counts one use of an action of telemetry.Actions, after a yes.
// Each method that the window calls for something a person does starts with it.
func (a *App) actionUsed(action string) {
	if a.mayCount() {
		a.usage.actions.Used(action)
	}
}

// mayCount reports whether there is a yes. Without one, it forgets what was
// counted.
func (a *App) mayCount() bool {
	if cfg := sharedKapiConfig(); telemetry.Available(cfg) && telemetry.ConsentOf(cfg) == telemetry.Yes {
		return true
	}
	a.dropUsage()
	return false
}

// ReportClick keeps a click on a screen that has a heatmap, after a yes. It is
// recorded with the next event of the frontend, or when the app closes.
func (a *App) ReportClick(click telemetry.Click) {
	if a.mayCount() {
		a.usage.clicks.Add(click)
	}
}

// changesUsed counts the actions of a change set in a project whose source
// language is source: each kind of action once.
func (a *App) changesUsed(set change.Set, source model.LocaleID) {
	var used []string
	for _, op := range set.Ops {
		if action := changeAction(op, source); action != "" && !slices.Contains(used, action) {
			used = append(used, action)
			a.actionUsed(action)
		}
	}
}

// changeAction returns the action that op is a part of, or "" for none.
func changeAction(op change.Op, source model.LocaleID) string {
	if d, ok := op.Body.(*change.Decide); ok {
		switch d.Outcome {
		case change.OutcomeEstablish:
			return "approve"
		case change.OutcomeReject:
			return "reject"
		default:
			return ""
		}
	}
	switch op.Kind {
	case change.KindSetContent, change.KindReplaceText, change.KindSetAttribute, change.KindMark, change.KindRemoveEdition:
		locale := model.NormalizeLocale(op.At.Edition.Locale)
		if locale == "" || locale == model.NormalizeLocale(source) {
			return "edit_text"
		}
		return "edit_translation"
	default:
		return ""
	}
}

// languagesUsed counts a change of the target languages from one state of a
// project to the next.
func (a *App) languagesUsed(before, after *project.KapiProject) {
	was, is := targetLanguages(before), targetLanguages(after)
	if slices.ContainsFunc(is, func(l model.LocaleID) bool { return !slices.Contains(was, l) }) {
		a.actionUsed("add_language")
	}
	if slices.ContainsFunc(was, func(l model.LocaleID) bool { return !slices.Contains(is, l) }) {
		a.actionUsed("remove_language")
	}
}

// targetLanguages returns the target languages that p declares, for the project
// or for a collection or a file in it.
func targetLanguages(p *project.KapiProject) []model.LocaleID {
	if p == nil {
		return nil
	}
	langs := slices.Clone(p.Defaults.TargetLanguages)
	for i := range p.Collections {
		langs = append(langs, p.Collections[i].TargetLanguages...)
		for _, item := range p.Collections[i].EffectiveItems() {
			langs = append(langs, item.TargetLanguages...)
		}
	}
	return langs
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
