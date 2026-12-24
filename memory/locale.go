package memory

import (
	"maps"
	"slices"

	"github.com/neokapi/neokapi/core/model"
)

// The store normalizes the locale beside the text. Every variant, entity value
// and lookup locale is keyed by its canonical BCP-47 tag (model.NormalizeLocale),
// so an entry written as "nb_NO" and a lookup asking for "nb-NO" meet at one
// row. The text has always been normalized on the same statement (NormalizeText);
// a locale spelled two ways beside it was two rows and a silent miss.

// NormalizeEntryLocales rewrites an entry's locale keys to their canonical
// form, in place: the variants, the source-language hint, every entity's
// per-locale values and the language each origin names. The canonical spelling takes precedence. When only aliases
// are present, the first spelling in lexical order supplies the value.
//
// Every backend applies it on the write path, so a caller that builds an entry
// by hand (an importer, `kapi apply`) and a caller that reads one back from
// another store both land on the same keys.
func NormalizeEntryLocales(e *Entry) {
	if e == nil {
		return
	}
	e.HintSrcLang = model.NormalizeLocale(e.HintSrcLang)
	e.Variants, _ = normalizeLocaleKeys(e.Variants)
	detached := false
	for i := range e.Entities {
		if values, changed := normalizeLocaleKeys(e.Entities[i].Values); changed {
			if !detached {
				e.Entities = slices.Clone(e.Entities)
				detached = true
			}
			e.Entities[i].Values = values
		}
	}
	detached = false
	for i := range e.Origins {
		if loc := model.NormalizeLocale(e.Origins[i].Locale); loc != e.Origins[i].Locale {
			if !detached {
				e.Origins = slices.Clone(e.Origins)
				detached = true
			}
			e.Origins[i].Locale = loc
		}
	}
}

// normalizeLocaleKeys returns m with every key normalized. A map whose keys are
// already canonical is returned as it is, so the common path allocates nothing.
func normalizeLocaleKeys[V any](m map[model.LocaleID]V) (map[model.LocaleID]V, bool) {
	if len(m) == 0 {
		return m, false
	}
	clean := true
	for loc := range m {
		if model.NormalizeLocale(loc) != loc {
			clean = false
			break
		}
	}
	if clean {
		return m, false
	}
	out := make(map[model.LocaleID]V, len(m))
	for _, loc := range slices.Sorted(maps.Keys(m)) {
		canonical := model.NormalizeLocale(loc)
		if _, set := out[canonical]; !set || loc == canonical {
			out[canonical] = m[loc]
		}
	}
	return out, true
}

// NormalizeSearchLocales returns the search parameters with their locale
// filters in canonical form, the form the variant rows are keyed by.
func NormalizeSearchLocales(p SearchParams) SearchParams {
	p.AnyLocale = string(model.NormalizeLocale(model.LocaleID(p.AnyLocale)))
	p.RequireLocale = string(model.NormalizeLocale(model.LocaleID(p.RequireLocale)))
	return p
}
