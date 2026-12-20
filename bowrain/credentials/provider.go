package credentials

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/bowrain/airate"
	"github.com/neokapi/neokapi/bowrain/resilience/aiguard"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// NewProvider creates an LLMProvider from a saved config by looking up the API key in the keychain.
func NewProvider(store *Store, configID string) (aiprovider.LLMProvider, error) {
	cfg, err := store.Get(configID)
	if err != nil {
		return nil, fmt.Errorf("get provider config %q: %w", configID, err)
	}

	apiKey, err := store.GetAPIKey(configID)
	if err != nil {
		// Ollama doesn't require an API key, so continue with empty string
		if cfg.ProviderType != string(aiprovider.Ollama) {
			return nil, fmt.Errorf("get API key for %q: %w", cfg.Name, err)
		}
	}

	return NewProviderFromConfig(cfg, apiKey)
}

// ErrUnknownProvider is NewProviderFromConfig's answer for a provider type
// that names no registered provider.
var ErrUnknownProvider = errors.New("unknown AI provider")

// MockProvider is the provider type that asks for the canned mock provider by
// name. Nothing falls back to it.
const MockProvider = "mock"

// NewProviderFromConfig creates an LLMProvider from an explicit config and API key.
// Uses the global provider registry, so plugin-provided providers are supported.
// The provider comes back guarded by its circuit breaker (see aiguard), so no
// caller can end up holding an unprotected upstream, and paced under the key's
// rate limits (airate.CredentialKey), which every call with the same key
// shares, in a job or a request.
//
// A type that names no registered provider, an empty one included, is
// ErrUnknownProvider. The canned mock provider answers only to its own name,
// MockProvider.
func NewProviderFromConfig(cfg ProviderConfig, apiKey string) (aiprovider.LLMProvider, error) {
	return newProvider(cfg, apiKey, true)
}

// NewProbeFromConfig is NewProviderFromConfig without the pacing, for one call
// that checks a key: its answer, a 429 included, comes back at once rather
// than after the waits a job's call would take.
func NewProbeFromConfig(cfg ProviderConfig, apiKey string) (aiprovider.LLMProvider, error) {
	return newProvider(cfg, apiKey, false)
}

func newProvider(cfg ProviderConfig, apiKey string, paced bool) (aiprovider.LLMProvider, error) {
	if cfg.ProviderType == MockProvider {
		return aiprovider.NewMockProvider(), nil
	}
	id := aiprovider.ProviderID(cfg.ProviderType)
	if _, ok := aiprovider.ProviderInfoFor(id); !ok {
		known := aiprovider.ProviderNames()
		slices.Sort(known)
		if cfg.ProviderType == "" {
			return nil, fmt.Errorf("%w: no provider named; known providers: %s", ErrUnknownProvider, strings.Join(known, ", "))
		}
		return nil, fmt.Errorf("%w %q; known providers: %s", ErrUnknownProvider, cfg.ProviderType, strings.Join(known, ", "))
	}
	pcfg := aiprovider.Config{
		APIKey:  apiKey,
		Model:   cfg.Model,
		BaseURL: cfg.BaseURL,
	}
	var provider aiprovider.LLMProvider
	var err error
	if paced {
		provider, err = airate.NewProvider(id, pcfg, airate.CredentialKey(cfg.ProviderType, apiKey, cfg.BaseURL))
	} else {
		provider, err = aiguard.NewProvider(id, pcfg)
	}
	if err != nil {
		return nil, fmt.Errorf("build %s provider: %w", cfg.ProviderType, err)
	}
	return provider, nil
}
