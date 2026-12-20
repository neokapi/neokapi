package credentials

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// A provider type that names no registered provider fails with an error that
// names the type and the providers there are. Nothing falls back to the mock
// provider, which answers only to its own name.
func TestNewProviderFromConfig_RefusesAnUnknownType(t *testing.T) {
	for _, typ := range []string{"opeanai", "Anthropic", ""} {
		prov, err := NewProviderFromConfig(ProviderConfig{ProviderType: typ, Model: "m"}, "key")
		require.ErrorIs(t, err, ErrUnknownProvider, typ)
		assert.Nil(t, prov)
		assert.Contains(t, err.Error(), "known providers: ", typ)
		assert.Contains(t, err.Error(), string(aiprovider.OpenAI), typ)
		if typ != "" {
			assert.Contains(t, err.Error(), `"`+typ+`"`)
		}
	}

	prov, err := NewProviderFromConfig(ProviderConfig{ProviderType: MockProvider}, "")
	require.NoError(t, err)
	assert.Equal(t, aiprovider.ProviderID(MockProvider), prov.Name(), "the mock answers to its name")

	prov, err = NewProviderFromConfig(ProviderConfig{ProviderType: string(aiprovider.Demo)}, "")
	require.NoError(t, err)
	assert.Equal(t, aiprovider.Demo, prov.Name())
}
