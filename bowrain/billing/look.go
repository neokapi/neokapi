package billing

import (
	"regexp"

	"github.com/stripe/stripe-go/v87"
	"golang.org/x/text/language"
)

// FormLook makes the form of a payment match the page around it. A value that Stripe does
// not accept is left out, so that it never prevents a payment.
//
// In a form with Link as the seller, the part with the card details stays white, and its
// button has the color of Link.
type FormLook struct {
	// Background is the color of the page, such as "#0f1117".
	Background string `json:"background"`
	// Language is the language of the page as a tag, such as "en" or "nb-NO".
	Language string `json:"language"`
}

// formLanguages has the languages of a Checkout session
// (https://docs.stripe.com/api/checkout/sessions/create#create_checkout_session-locale).
var formLanguages = []string{
	"bg", "cs", "da", "de", "el", "en", "en-GB", "es", "es-419", "et", "fi", "fil", "fr", "fr-CA",
	"hr", "hu", "id", "it", "ja", "ko", "lt", "lv", "ms", "mt", "nb", "nl", "pl", "pt", "pt-BR",
	"ro", "ru", "sk", "sl", "sv", "th", "tr", "vi", "zh", "zh-HK", "zh-TW",
}

var (
	formLanguage = language.NewMatcher(parsed(formLanguages))
	hexColor     = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

func parsed(tags []string) []language.Tag {
	out := make([]language.Tag, len(tags))
	for i, tag := range tags {
		out[i] = language.MustParse(tag)
	}
	return out
}

func (l FormLook) apply(params *stripe.CheckoutSessionCreateParams) {
	if hexColor.MatchString(l.Background) {
		params.BrandingSettings = &stripe.CheckoutSessionCreateBrandingSettingsParams{
			BackgroundColor: stripe.String(l.Background),
		}
	}
	// Without a language, the form has that of the browser.
	if tag, err := language.Parse(l.Language); err == nil {
		if _, i, confidence := formLanguage.Match(tag); confidence >= language.High {
			params.Locale = stripe.String(formLanguages[i])
		}
	}
}
