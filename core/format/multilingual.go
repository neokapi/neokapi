package format

import (
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// KeepTranslations gives text the translations that held has of it, in place of
// its own, and what the format records beside them, such as the state of each.
// The two are one text read from two files of a multilingual format, so a file
// written from the first keeps the languages of the second. The translation
// into the language that except names stays as text has it.
func KeepTranslations(text, held *model.Block, except model.LocaleID) {
	held.EachTargetEdition(func(k model.EditionKey, ed model.Edition) bool {
		if except.IsEmpty() || model.NormalizeLocale(k.Locale) != model.NormalizeLocale(except) {
			text.SetEdition(k, ed)
		}
		return true
	})
	for name, value := range held.Properties {
		if strings.HasPrefix(name, model.AdvisoryPropertyPrefix) {
			if text.Properties == nil {
				text.Properties = map[string]string{}
			}
			text.Properties[name] = value
		}
	}
}
