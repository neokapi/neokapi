// Package telemetry sends usage data from the kapi command line and Kapi
// Desktop, after a person has said yes to the question that each of them shows
// (consent.go).
//
// The package is cobra-free: each event is written to a folder in the user
// cache directory (spool.go), and a later start posts the waiting events to a
// PostHog-compatible /batch endpoint from a background goroutine over plain
// net/http. No process waits for the network at exit. A failure is never shown,
// and recording an event never blocks the program.
//
// What holds for every event (see web/docs/reference/telemetry.md):
//   - nothing is stored or sent, and no identifier is made, before a yes;
//   - the only identifier is a random UUID, with no hostname, username or other
//     personal data in it, and a no deletes it;
//   - every name in an event comes from a list in this program (events.go).
//     Arguments, option values, file paths, project names, and the names of a
//     project's own flows, formats and checks are never sent;
//   - nothing is sent when ANY switch turns telemetry off (Resolve), from a
//     build without a key, or from a build made with the `notelemetry` tag.
package telemetry

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/neokapi/neokapi/host/config"
)

// apiKey and endpoint are set with -ldflags. The release workflow sets the key
// for the kapi command line and for Kapi Desktop, and the root Makefile sets
// both from KAPI_POSTHOG_KEY and KAPI_POSTHOG_ENDPOINT. With no key, Resolve
// reports telemetry as off and New returns nil.
var (
	apiKey   string
	endpoint string
)

// DefaultEndpoint receives the events of a build that sets no endpoint. It is an
// address of ours, which passes them on to PostHog in the EU.
const DefaultEndpoint = "https://relay.bowrain.cloud"

// Environment variables that turn telemetry off.
const (
	// EnvOptOut turns telemetry off when set to "0" or "false".
	EnvOptOut = "KAPI_TELEMETRY"
	// EnvDoNotTrack is the convention that several tools share: any value other
	// than "0" turns telemetry off.
	EnvDoNotTrack = "DO_NOT_TRACK"
	// EnvCI marks a CI environment, where telemetry is off.
	EnvCI = "CI"
)

// The reasons that Resolve reports, each one line for `kapi telemetry status`.
const (
	ReasonEnabled    = "you said yes"
	ReasonNotAsked   = "you have not answered yet, and kapi sends nothing before a yes"
	ReasonConfigOff  = "you said no"
	ReasonBuildTag   = "this build has no telemetry (notelemetry build tag)"
	ReasonEnvOptOut  = "KAPI_TELEMETRY is set to 0 or false"
	ReasonDoNotTrack = "DO_NOT_TRACK is set"
	// ReasonComputerOff is a no in config.ComputerConfigFilePath.
	ReasonComputerOff = "/etc/kapi/kapi.yaml turns it off for everybody on this computer"
	ReasonCI          = "CI is set"
	ReasonNoKey       = "this build has no telemetry key and sends nothing"
)

// Status is whether telemetry is on, and the reason.
type Status struct {
	Enabled bool
	Reason  string
}

// Options configures a Client. Surface is the program that sends the events
// (SurfaceCLI or SurfaceDesktop), and Version is its version. DistinctID
// replaces the stored identifier in a test.
type Options struct {
	Surface    string
	Version    string
	DistinctID string
}

// Configure overrides the baked-in API key and endpoint. Intended for tests
// and for embedders that supply their own project key at runtime; release
// binaries get both via ldflags.
func Configure(key, ep string) {
	apiKey = key
	endpoint = ep
}

// Resolve reports whether telemetry is on. It is on when a person has said yes
// and nothing else turns it off. The reason is the first switch that turns it
// off. cfg may be nil.
func Resolve(cfg *config.AppConfig) Status {
	if compiledOut {
		return Status{Reason: ReasonBuildTag}
	}
	consent := ConsentOf(cfg)
	if consent == No {
		return Status{Reason: ReasonConfigOff}
	}
	if reason := notAvailable(cfg); reason != "" {
		return Status{Reason: reason}
	}
	if consent != Yes {
		return Status{Reason: ReasonNotAsked}
	}
	return Status{Enabled: true, Reason: ReasonEnabled}
}

// Available reports whether a yes would send usage data: this build can send,
// and neither the environment nor the settings file of the whole computer turns
// telemetry off. A program offers the choice only then. cfg may be nil.
func Available(cfg *config.AppConfig) bool { return notAvailable(cfg) == "" }

// notAvailable returns the reason why a yes would send nothing, and "" when
// there is none.
func notAvailable(cfg *config.AppConfig) string {
	if compiledOut {
		return ReasonBuildTag
	}
	if computerOff(cfg) {
		return ReasonComputerOff
	}
	if reason := environmentOff(); reason != "" {
		return reason
	}
	if v := os.Getenv(EnvCI); v != "" && v != "0" && !strings.EqualFold(v, "false") {
		return ReasonCI
	}
	if apiKey == "" {
		return ReasonNoKey
	}
	return ""
}

// turnedOff reports whether a person turned telemetry off, with a no, with an
// environment variable or for the whole computer. cfg may be nil.
func turnedOff(cfg *config.AppConfig) bool {
	return ConsentOf(cfg) == No || computerOff(cfg) || environmentOff() != ""
}

// computerOff reports whether the settings file of the whole computer turns
// telemetry off. That file can turn it off for everybody and on for nobody: its
// yes, its count and its identifier are not read. cfg may be nil.
func computerOff(cfg *config.AppConfig) bool {
	return cfg != nil && (configOff(cfg.ComputerString(KeyConsent)) || configOff(cfg.ComputerString(keyEnabled)))
}

// environmentOff returns the reason for the first environment variable with
// which a person turned telemetry off, and "" when none is set.
func environmentOff() string {
	if v := os.Getenv(EnvOptOut); v == "0" || strings.EqualFold(v, "false") {
		return ReasonEnvOptOut
	}
	if v := os.Getenv(EnvDoNotTrack); v != "" && v != "0" {
		return ReasonDoNotTrack
	}
	return ""
}

// machineID returns the random identifier, and makes and stores it at the first
// event. When the configuration file cannot be written, the next program makes
// another one. Only New calls it, after Resolve has reported a yes.
func machineID(cfg *config.AppConfig) string {
	if cfg != nil {
		if id := cfg.GetString(KeyMachineID); id != "" {
			return id
		}
	}
	id := uuid.NewString()
	if err := config.SetGlobalConfig(KeyMachineID, id); err != nil {
		debugf("persist machine id: %v", err)
	}
	if cfg != nil {
		cfg.Set(KeyMachineID, id)
	}
	return id
}

// DurationBucket maps a command duration onto the coarse buckets reported in
// cli_command_run, never the raw duration.
func DurationBucket(d time.Duration) string {
	switch {
	case d < 100*time.Millisecond:
		return "<100ms"
	case d < time.Second:
		return "<1s"
	case d < 10*time.Second:
		return "<10s"
	case d < time.Minute:
		return "<60s"
	default:
		return ">=60s"
	}
}

// Endpoint returns the address that receives the events: the one set
// with -ldflags, else DefaultEndpoint.
func Endpoint() string {
	if endpoint != "" {
		return strings.TrimRight(endpoint, "/")
	}
	return DefaultEndpoint
}

// debugf logs telemetry internals to stderr when KAPI_TELEMETRY_DEBUG is
// set. All telemetry failures are silent otherwise.
func debugf(format string, args ...any) {
	if os.Getenv("KAPI_TELEMETRY_DEBUG") == "" {
		return
	}
	fmt.Fprintf(os.Stderr, "telemetry: "+format+"\n", args...)
}
