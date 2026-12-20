package credentials

import (
	"errors"
	"fmt"
	"slices"
	"strings"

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
// caller can end up holding an unprotected upstream.
//
// A type that names no registered provider, an empty one included, is
// ErrUnknownProvider. The canned mock provider answers only to its own name,
// MockProvider.
func NewProviderFromConfig(cfg ProviderConfig, apiKey string) (aiprovider.LLMProvider, error) {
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
	provider, err := aiguard.NewProvider(id, aiprovider.Config{
		APIKey:  apiKey,
		Model:   cfg.Model,
		BaseURL: cfg.BaseURL,
	})
	if err != nil {
		return nil, fmt.Errorf("build %s provider: %w", cfg.ProviderType, err)
	}
	return provider, nil
}
