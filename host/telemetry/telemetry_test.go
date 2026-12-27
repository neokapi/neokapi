//go:build !notelemetry

// The tests drive the sending client in client.go, which a notelemetry build
// replaces with the stub.

package telemetry

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveLattice(t *testing.T) {
	tests := []struct {
		name        string
		key         string
		env         map[string]string
		consent     Consent
		wantEnabled bool
		wantReason  string
	}{
		{
			name:        "a yes and a key, and no switch",
			key:         "phc_test",
			consent:     Yes,
			wantEnabled: true,
			wantReason:  ReasonEnabled,
		},
		{
			name:       "no answer yet",
			key:        "phc_test",
			consent:    NotAsked,
			wantReason: ReasonNotAsked,
		},
		{
			name:       "a build without a key",
			key:        "",
			consent:    Yes,
			wantReason: ReasonNoKey,
		},
		{
			name:       "a no",
			key:        "phc_test",
			consent:    No,
			wantReason: ReasonConfigOff,
		},
		{
			name:       "KAPI_TELEMETRY=0 disables",
			key:        "phc_test",
			consent:    Yes,
			env:        map[string]string{EnvOptOut: "0"},
			wantReason: ReasonEnvOptOut,
		},
		{
			name:       "KAPI_TELEMETRY=false disables",
			key:        "phc_test",
			consent:    Yes,
			env:        map[string]string{EnvOptOut: "false"},
			wantReason: ReasonEnvOptOut,
		},
		{
			name:        "KAPI_TELEMETRY=1 does not disable",
			key:         "phc_test",
			consent:     Yes,
			env:         map[string]string{EnvOptOut: "1"},
			wantEnabled: true,
			wantReason:  ReasonEnabled,
		},
		{
			name:       "DO_NOT_TRACK=1 disables",
			key:        "phc_test",
			consent:    Yes,
			env:        map[string]string{EnvDoNotTrack: "1"},
			wantReason: ReasonDoNotTrack,
		},
		{
			name:       "DO_NOT_TRACK any non-zero value disables",
			key:        "phc_test",
			consent:    Yes,
			env:        map[string]string{EnvDoNotTrack: "yes"},
			wantReason: ReasonDoNotTrack,
		},
		{
			name:        "DO_NOT_TRACK=0 does not disable",
			key:         "phc_test",
			consent:     Yes,
			env:         map[string]string{EnvDoNotTrack: "0"},
			wantEnabled: true,
			wantReason:  ReasonEnabled,
		},
		{
			name:       "CI=true disables",
			key:        "phc_test",
			consent:    Yes,
			env:        map[string]string{EnvCI: "true"},
			wantReason: ReasonCI,
		},
		{
			name:        "CI=false does not disable",
			key:         "phc_test",
			consent:     Yes,
			env:         map[string]string{EnvCI: "false"},
			wantEnabled: true,
			wantReason:  ReasonEnabled,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := clearLatticeEnv(t)
			setBuildInfo(t, tt.key, "")
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			if tt.consent != NotAsked {
				require.NoError(t, SetConsent(cfg, tt.consent == Yes))
			}
			st := Resolve(cfg)
			assert.Equal(t, tt.wantEnabled, st.Enabled)
			assert.Equal(t, tt.wantReason, st.Reason)
		})
	}
}

// The release workflow sets a key and no endpoint, so its programs use this one.
func TestTheDefaultEndpointIsTheRelay(t *testing.T) {
	Configure("phc_test", "")
	t.Cleanup(func() { Configure("", "") })
	assert.Equal(t, "https://relay.bowrain.cloud", Endpoint())
	Configure("phc_test", "http://127.0.0.1:8941/")
	assert.Equal(t, "http://127.0.0.1:8941", Endpoint())
}

func TestDurationBucket(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{10 * time.Millisecond, "<100ms"},
		{99 * time.Millisecond, "<100ms"},
		{100 * time.Millisecond, "<1s"},
		{999 * time.Millisecond, "<1s"},
		{time.Second, "<10s"},
		{9 * time.Second, "<10s"},
		{30 * time.Second, "<60s"},
		{time.Minute, ">=60s"},
		{time.Hour, ">=60s"},
	}
	for _, tt := range tests {
		t.Run(tt.want+"/"+tt.d.String(), func(t *testing.T) {
			assert.Equal(t, tt.want, DurationBucket(tt.d))
		})
	}
}
