package billing

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stripe/stripe-go/v87"
)

func TestFormLook(t *testing.T) {
	for tag, want := range map[string]string{
		"en": "en", "en-US": "en", "en-GB": "en-GB", "nb": "nb", "nb-NO": "nb", "no": "nb",
		"pt-BR": "pt-BR", "fr-CA": "fr-CA", "zh-Hant-TW": "zh-TW",
		"": "", "qps": "", "not a language": "",
	} {
		var params stripe.CheckoutSessionCreateParams
		FormLook{Language: tag}.apply(&params)
		assert.Equal(t, want, stripe.StringValue(params.Locale), tag)
		assert.Nil(t, params.BrandingSettings, tag)
	}
	for color, want := range map[string]string{
		"#0f1117": "#0f1117", "#FFFFFF": "#FFFFFF", "": "", "#fff": "", "red": "", "#0f1117;": "",
	} {
		var params stripe.CheckoutSessionCreateParams
		FormLook{Background: color}.apply(&params)
		if want == "" {
			assert.Nil(t, params.BrandingSettings, color)
			continue
		}
		assert.Equal(t, want, stripe.StringValue(params.BrandingSettings.BackgroundColor))
	}
}
