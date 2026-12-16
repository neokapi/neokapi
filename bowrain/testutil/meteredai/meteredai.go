// Package meteredai registers an offline AI provider whose calls are metered,
// for tests of the paths that count and gate AI spend. The built-in offline
// providers (demo, pseudo-ai) cost nothing, so the quota and the credit
// ledger skip them; a test that needs a call to be counted names this one.
package meteredai

import (
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// Provider is the id of the metered offline provider. It answers as the demo
// provider does and is registered without ProviderInfo.Free.
const Provider aiprovider.ProviderID = "metered-demo"

func init() {
	aiprovider.RegisterProvider(
		aiprovider.ProviderInfo{Name: Provider, Label: "Metered demo (tests)", Keyless: true},
		func(cfg aiprovider.Config) aiprovider.LLMProvider {
			return provider{DemoProvider: aiprovider.NewDemoProvider(cfg)}
		},
	)
}

// provider is the demo provider under its own id, so a meter that asks the
// provider its name counts its calls.
type provider struct{ *aiprovider.DemoProvider }

func (provider) Name() aiprovider.ProviderID { return Provider }
