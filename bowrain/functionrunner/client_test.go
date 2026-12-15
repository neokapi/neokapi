package functionrunner

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigFromEnv(t *testing.T) {
	for _, tc := range []struct {
		name, enabled, url, token string
		wantOn                    bool
		wantErr                   string
	}{
		{name: "unset"},
		{name: "off", enabled: "false", url: "http://x:8090"},
		{name: "on", enabled: "true", url: "http://runner.internal:8090/", token: "t", wantOn: true},
		{name: "on without URL", enabled: "true", token: "t", wantOn: true, wantErr: EnvURL + " is empty"},
		{name: "on with a bad URL", enabled: "1", url: "runner:8090", token: "t", wantOn: true, wantErr: "not an http(s) URL"},
		{name: "on without token", enabled: "true", url: "http://runner.internal:8090", wantErr: EnvToken + " is empty"},
		{name: "unparsable", enabled: "yes please", wantErr: "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvEnabled, tc.enabled)
			t.Setenv(EnvURL, tc.url)
			t.Setenv(EnvToken, tc.token)
			cfg, err := ConfigFromEnv()
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantOn, cfg.Enabled)
			if tc.wantOn {
				assert.Equal(t, "http://runner.internal:8090", cfg.URL, "the trailing slash is dropped")
			}
		})
	}
}

func TestProbeReportsAndLogsChanges(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != HealthPath || !healthy.Load() {
			http.Error(w, "no", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	}))
	defer srv.Close()

	var logs bytes.Buffer
	p := NewProbe(Config{Enabled: true, URL: srv.URL}, 0, slog.New(slog.NewTextHandler(&logs, nil)))
	assert.Equal(t, "pending", p.Status().Status)

	assert.Equal(t, "up", p.Check(t.Context()).Status)
	assert.Equal(t, "up", p.Check(t.Context()).Status)
	healthy.Store(false)
	st := p.Check(t.Context())
	assert.Equal(t, "down", st.Status)
	assert.Contains(t, st.Error, "503")
	healthy.Store(true)
	assert.Equal(t, "up", p.Check(t.Context()).Status)

	// The first result and each change are logged, and nothing else.
	out := logs.String()
	assert.Equal(t, 2, bytes.Count(logs.Bytes(), []byte("function runner is up")), out)
	assert.Equal(t, 1, bytes.Count(logs.Bytes(), []byte("function runner is down")), out)
}

func TestProbeOffAndMisconfigured(t *testing.T) {
	p := NewProbe(Config{}, 0, nil)
	assert.Equal(t, "unconfigured", p.Check(t.Context()).Status)
	assert.Nil(t, p.Client())

	t.Setenv(EnvEnabled, "true")
	t.Setenv(EnvURL, "")
	var logs bytes.Buffer
	p = ProbeFromEnv(slog.New(slog.NewTextHandler(&logs, nil)))
	assert.Equal(t, "down", p.Status().Status)
	assert.Contains(t, p.Status().Error, EnvURL)
	p.Run(t.Context()) // returns at once
	assert.Contains(t, logs.String(), "misconfigured")
}
