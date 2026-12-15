package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/functionrunner"
)

func TestReadiness_FunctionsComponent(t *testing.T) {
	t.Run("off", func(t *testing.T) {
		s := &Server{FunctionRunner: functionrunner.NewProbe(functionrunner.Config{}, 0, nil)}
		components, _ := s.readiness(context.Background())
		assert.Equal(t, "unconfigured", components["functions"].Status)
	})

	t.Run("up, then down degrades", func(t *testing.T) {
		healthy := true
		runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if !healthy {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		}))
		defer runner.Close()
		probe := functionrunner.NewProbe(functionrunner.Config{Enabled: true, URL: runner.URL}, 0, nil)
		s := &Server{FunctionRunner: probe}

		probe.Check(t.Context())
		components, _ := s.readiness(context.Background())
		require.Equal(t, "up", components["functions"].Status)
		assert.NotNil(t, components["functions"].LatencyMs)

		healthy = false
		probe.Check(t.Context())
		components, status := s.readiness(context.Background())
		assert.Equal(t, "down", components["functions"].Status)
		assert.Contains(t, components["functions"].Error, "503")
		assert.NotEqual(t, "unhealthy", status, "a runner that is down never makes the server unhealthy")
	})
}
