package jobs

import (
	"testing"

	bstore "github.com/neokapi/neokapi/bowrain/core/store"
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
		// The rate limits must name the returned provider type.
		assert.Contains(t, defaultRateLimits, ptype)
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

func TestPlatformProviderConfig_ModelFor(t *testing.T) {
	openai, ok := aiprovider.ProviderInfoFor(aiprovider.OpenAI)
	require.True(t, ok)
	anthropic, ok := aiprovider.ProviderInfoFor(aiprovider.Anthropic)
	require.True(t, ok)
	tests := []struct {
		name     string
		cfg      PlatformProviderConfig
		jobModel string
		want     string
	}{
		{"the configured model", PlatformProviderConfig{Provider: "openai", Model: "configured"}, "requested", "configured"},
		{"the model the job requests", PlatformProviderConfig{Provider: "openai"}, "requested", "requested"},
		{"the default of OpenAI", PlatformProviderConfig{Provider: "openai"}, "", openai.DefaultModel},
		{"the default of Anthropic", PlatformProviderConfig{Provider: "anthropic"}, "", anthropic.DefaultModel},
		{"a provider without a default", PlatformProviderConfig{Provider: "not-a-provider"}, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.cfg.ModelFor(tt.jobModel))
		})
	}
}

// The settings of an extraction are a stored key. A project without an extraction
// model keeps its key, so the next push does not read all of its blocks again.
func TestExtractionSettingsWithoutAModel(t *testing.T) {
	assert.Equal(t, extractorVersion+"|en|gpt-4o-mini|false", extractionSettings("en", "", false))
	assert.Equal(t, extractorVersion+"|en|own|true", extractionSettings("en", "own", true))
	assert.Empty(t, extractionModelName(&ExtractionJob{}, &bstore.Project{}))
}
