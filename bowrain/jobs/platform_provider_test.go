package jobs

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/airate"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlatformProviderConfig_build(t *testing.T) {
	t.Run("generic provider (demo) needs no key", func(t *testing.T) {
		cfg := PlatformProviderConfig{Provider: "demo"}
		prov, ptype, err := cfg.Build("")
		require.NoError(t, err)
		require.NotNil(t, prov)
		assert.Equal(t, "demo", ptype)
		assert.Equal(t, aiprovider.Demo, prov.Name())
		// The rate limits must name the returned provider type, rather
		// than leave it to the fallback for unknown types.
		assert.NotEqual(t, airate.DefaultLimits("no-such-type"), airate.DefaultLimits(ptype))
	})

	t.Run("generic provider (gemini) with key", func(t *testing.T) {
		cfg := PlatformProviderConfig{Provider: "gemini", APIKey: "test-key", Model: "gemini-2.5-flash"}
		prov, ptype, err := cfg.Build("")
		require.NoError(t, err)
		require.NotNil(t, prov)
		assert.Equal(t, "gemini", ptype)
		assert.Equal(t, aiprovider.Gemini, prov.Name())
	})

	t.Run("unknown generic provider errors", func(t *testing.T) {
		cfg := PlatformProviderConfig{Provider: "not-a-provider"}
		_, _, err := cfg.Build("")
		assert.Error(t, err)
	})

	t.Run("unconfigured errors", func(t *testing.T) {
		var cfg PlatformProviderConfig
		_, _, err := cfg.Build("gpt-4o")
		assert.Error(t, err)
	})
}
