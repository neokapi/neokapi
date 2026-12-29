// Package locale provides BCP-47 locale validation, normalization, and display
// name resolution for use throughout neokapi.
package locale

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

// Supported locale format identifiers.
const (
	FormatBCP47 = "bcp-47"
	FormatPOSIX = "posix"
)

// LocaleInfo holds a locale code and its English display name.
type LocaleInfo struct {
	Code        string `json:"code"`
	DisplayName string `json:"display_name"`
}

// Parse validates and normalizes a well-formed BCP-47 locale string, returning
// its canonical form ("pt-br" → "pt-BR").
//
// Parse is strict about CLDR membership: a well-formed tag naming a subtag CLDR
// does not know ("qps-Ploc", the Microsoft pseudo-locale) is an error here. It
// also takes the tag as written, so it rejects the styles an operating system
// or a person writes ("en_US.UTF-8", "nb@bokmal").
//
// It is therefore not an ingress boundary. Canonical is the one normalization a
// locale entering neokapi crosses; it accepts those styles, and reaches this
// function for the tags they clean up to.
func Parse(s string) (model.LocaleID, error) {
	tag, err := language.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid locale %q: %w", s, err)
	}
	return model.LocaleID(tag.String()), nil
}

// Canonical is the one normalization every locale crosses on its way into
// neokapi: it takes a locale written in any accepted style and returns the
// canonical BCP-47 form the rest of the system holds.
//
// It accepts what people and file formats actually write, POSIX separators
// ("nb_NO"), a codeset or modifier suffix ("en_US.UTF-8", "nb@bokmal") and any
// case ("NB-no"), and answers "nb-NO", "en-US", "nb". It errors on a locale that
// is not a locale, and keeps a well-formed tag whose subtags CLDR does not know
// ("qps-Ploc") whole. The rules, and why each holds, are documented on
// model.CanonicalLocale, which this is; it sits beside LocaleID so the content
// model can key a target by it.
func Canonical(s string) (model.LocaleID, error) {
	return model.CanonicalLocale(s)
}

// CanonicalAll canonicalizes a list, reporting the first locale that is not one.
func CanonicalAll(in []model.LocaleID) ([]model.LocaleID, error) {
	if len(in) == 0 {
		return in, nil
	}
	out := make([]model.LocaleID, len(in))
	for i, id := range in {
		c, err := Canonical(string(id))
		if err != nil {
			return nil, err
		}
		out[i] = c
	}
	return out, nil
}

// MustParse is like Parse but panics on invalid input.
func MustParse(s string) model.LocaleID {
	id, err := Parse(s)
	if err != nil {
		panic(err)
	}
	return id
}

// Normalize is the lenient form of Canonical for a storage or lookup boundary:
// the canonical BCP-47 form of id ("pt_br" to "pt-BR", "EN" to "en",
// "en_US.UTF-8" to "en-US"), or id unchanged when it is empty or not a locale.
// A store keyed by a locale wants a miss for a value that is not one, never an
// error, so every store write and lookup applies this to the locale it is
// handed. It is model.NormalizeLocale.
func Normalize(id model.LocaleID) model.LocaleID {
	return model.NormalizeLocale(id)
}

// hanRegionScript maps the two Chinese region subtags whose written variant
// CLDR expresses as a script to that script. Minimal rewrites "zh-CN" to
// "zh-Hans" and "zh-TW" to "zh-Hant" so the Simplified/Traditional
// distinction — the thing that actually differs — is carried by the script
// subtag rather than by a region that only implies it. Other Chinese regions
// (HK, MO, SG) are left as written: they are requested as distinct locales in
// their own right, and folding them into a script tag would lose that.
var hanRegionScript = map[string]string{"CN": "Hans", "TW": "Hant"}

// regionAlwaysWritten lists base languages whose region subtag is kept even
// when CLDR would call it redundant. Portuguese is the case that matters:
// CLDR's likely region for "pt" is BR, so a mechanical minimization would
// rewrite "pt-BR" to "pt" — but pt-BR and pt-PT are both in active use as
// separate written variants and a bare "pt" is ambiguous in practice.
var regionAlwaysWritten = map[string]bool{"pt": true}

// Minimal returns the CLDR-minimal form of id: the shortest tag that still
// names the same written variant. A region subtag is dropped when it is the
// CLDR likely region for the language ("nb-NO" → "nb", "fr-FR" → "fr",
// "en-US" → "en"); a region that carries a real distinction is kept
// ("en-GB", "fr-CA", "es-419", "pt-PT"). Unparseable or empty input is
// returned unchanged.
//
// Three deliberate departures from a mechanical CLDR minimization:
//
//   - Script subtags are never dropped. "zh-Hans" stays "zh-Hans" even though
//     Hans is the likely script for "zh", because the script is exactly what
//     distinguishes it from "zh-Hant".
//   - "zh-CN" → "zh-Hans" and "zh-TW" → "zh-Hant" (see hanRegionScript).
//   - Portuguese keeps its region (see regionAlwaysWritten).
//
// Tags carrying variants, extensions or private use ("ca-ES-valencia",
// "en-US-u-ca-gregory") are canonicalized but otherwise returned untouched —
// minimizing them would risk dropping the very subtag the caller cares about.
//
// Minimal changes granularity and is therefore a *display* and *default*
// helper: use it when choosing the tag to write into new configuration or to
// show a user. Do not use it at a storage or lookup boundary where an
// existing tag is the key — Normalize is the tool for that, and Fallbacks is
// the tool for accepting both granularities on lookup.
func Minimal(id model.LocaleID) model.LocaleID {
	if id == "" {
		return id
	}
	tag, err := language.Parse(string(id))
	if err != nil {
		return id
	}
	canon := model.LocaleID(tag.String())

	base, rawScript, rawRegion := tag.Raw()
	b := base.String()
	script := scriptOrEmpty(rawScript)
	region := regionOrEmpty(rawRegion)

	// Only plain base[-script][-region] tags are minimized.
	if compose(b, script, region) != string(canon) {
		return canon
	}
	if region == "" || regionAlwaysWritten[b] {
		return canon
	}

	// A region-only Chinese tag states its written variant as a script.
	if script == "" {
		if s, ok := hanRegionScript[region]; ok && b == "zh" {
			return model.LocaleID(compose(b, s, ""))
		}
	}

	// Drop the region when it is the likely region for the language (plus
	// script, when one is written).
	if likelyRegion(compose(b, script, "")) == region {
		return model.LocaleID(compose(b, script, ""))
	}
	return canon
}

// Fallbacks returns id's lookup chain, most specific first: the canonical
// tag, then its minimal form, then the language+script stem, then the bare
// language. Duplicates are collapsed, so "nb" yields just ["nb"] and "nb-NO"
// yields ["nb-NO", "nb"].
//
// Use it wherever a locale keys an optional resource — a message catalog, a
// per-locale asset — so a project that writes "nb-NO" finds the "nb" resource
// instead of silently getting nothing. Lookups stay exact-first, so a tag
// written verbatim always wins over its fallbacks.
func Fallbacks(id model.LocaleID) []model.LocaleID {
	if id == "" {
		return nil
	}
	tag, err := language.Parse(string(id))
	if err != nil {
		return []model.LocaleID{id}
	}

	candidates := []model.LocaleID{model.LocaleID(tag.String()), Minimal(id)}

	base, rawScript, _ := tag.Raw()
	b := base.String()
	if script := scriptOrEmpty(rawScript); script != "" {
		candidates = append(candidates, model.LocaleID(compose(b, script, "")))
	}
	// A minimal form may have introduced a script ("zh-CN" → "zh-Hans").
	if mBase, mScript, _ := language.Make(string(Minimal(id))).Raw(); scriptOrEmpty(mScript) != "" {
		candidates = append(candidates, model.LocaleID(compose(mBase.String(), scriptOrEmpty(mScript), "")))
	}
	candidates = append(candidates, model.LocaleID(b))

	out := make([]model.LocaleID, 0, len(candidates))
	seen := make(map[model.LocaleID]bool, len(candidates))
	for _, c := range candidates {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

// WithScript returns id's language with the script id is written in, without its
// region: "zh-HK" yields "zh-Hant" and "sr-Latn-RS" yields "sr-Latn". It returns
// "" for a tag that states no script in a language with one script ("fr-CA"),
// and for a tag whose script is not known ("qps-Ploc").
func WithScript(id model.LocaleID) model.LocaleID {
	tag, err := language.Parse(string(id))
	if err != nil {
		return ""
	}
	base, stated, _ := tag.Raw()
	b := base.String()
	if script := scriptOrEmpty(stated); script != "" {
		return model.LocaleID(compose(b, script, ""))
	}
	// CLDR is less than sure of the script of a language that has several.
	if _, sure := language.Make(b).Script(); sure >= language.High {
		return ""
	}
	implied, _ := tag.Script()
	if script := scriptOrEmpty(implied); script != "" {
		return model.LocaleID(compose(b, script, ""))
	}
	return ""
}

// SameScript reports whether text in a and text in b is written in one script:
// "fr-CA" and "fr" are, "zh-TW" and "zh" are not. The script of a tag that
// states none is the likely one for its language and region. A tag whose script
// is not known is taken to have that of the other.
func SameScript(a, b model.LocaleID) bool {
	x, y := scriptOf(a), scriptOf(b)
	return x == "" || y == "" || x == y
}

// scriptOf returns the script id states, or the likely one for its language and
// region, or "" for a tag whose script is not known.
func scriptOf(id model.LocaleID) string {
	tag, _ := language.Parse(string(id))
	script, _ := tag.Script()
	return scriptOrEmpty(script)
}

// scriptOrEmpty returns the script subtag, or "" when it is the "unknown"
// placeholder x/text reports for an absent script.
func scriptOrEmpty(s language.Script) string {
	if str := s.String(); str != "Zzzz" {
		return str
	}
	return ""
}

// regionOrEmpty returns the region subtag, or "" when it is the "unknown"
// placeholder x/text reports for an absent region.
func regionOrEmpty(r language.Region) string {
	if str := r.String(); str != "ZZ" {
		return str
	}
	return ""
}

// compose joins the base, script and region subtags present into a BCP-47
// tag. Empty components are skipped.
func compose(base, script, region string) string {
	parts := make([]string, 0, 3)
	for _, p := range []string{base, script, region} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "-")
}

// likelyRegion returns the CLDR likely region for a base[-script] stem, or ""
// when the stem does not parse.
func likelyRegion(stem string) string {
	tag, err := language.Parse(stem)
	if err != nil {
		return ""
	}
	r, _ := tag.Region()
	return regionOrEmpty(r)
}

// DisplayName returns the English display name for a locale ID.
// For example, "fr" returns "French", "de" returns "German".
// Falls back to the raw code for unrecognized tags.
func DisplayName(id model.LocaleID) string {
	tag, err := language.Parse(string(id))
	if err != nil {
		return string(id)
	}
	name := display.English.Tags().Name(tag)
	if name == "" {
		return string(id)
	}
	return name
}

// IsTest reports whether id is a test language: its language subtag is one of
// the codes "qaa" to "qtz", which ISO 639 reserves for private use and no
// spoken language has. "qps", "qps-Ploc" and "qpa" are.
func IsTest(id model.LocaleID) bool {
	// A subtag CLDR does not know ("Ploc") is an error beside a usable tag.
	tag, _ := language.Parse(string(id))
	base, _ := tag.Base()
	return base.IsPrivateUse()
}

// wellKnown is the curated list of common locales for UI dropdowns. It targets
// broad global coverage for a worldwide consumer + developer audience, not a
// niche or heritage set: the major world languages, the commercial regional
// variants localization teams actually request (Latin American Spanish,
// Canadian French, British English, Brazilian/European Portuguese, Simplified/
// Traditional Chinese), and the high-population languages that are commonly
// under-served (Filipino, Punjabi, Amharic, Burmese, Khmer, Sinhala, …).
//
// This is a convenience list only — Parse accepts any valid BCP-47 tag, so the
// long tail is always reachable by typing a code directly.
var wellKnown = []struct {
	code string
}{
	// Western European
	{"ca"}, {"cy"}, {"da"}, {"de"}, {"en"}, {"en-GB"}, {"es"}, {"es-419"},
	{"eu"}, {"fi"}, {"fr"}, {"fr-CA"}, {"ga"}, {"gl"}, {"is"}, {"it"},
	{"nb"}, {"nl"}, {"nn"}, {"pt"}, {"pt-BR"}, {"sv"},
	// Central / Eastern European
	{"bg"}, {"bs"}, {"cs"}, {"el"}, {"et"}, {"hr"}, {"hu"}, {"lt"}, {"lv"},
	{"mk"}, {"pl"}, {"ro"}, {"ru"}, {"sk"}, {"sl"}, {"sq"}, {"sr"}, {"uk"},
	// Middle East / Central Asia / Caucasus
	{"ar"}, {"az"}, {"fa"}, {"he"}, {"hy"}, {"ka"}, {"kk"}, {"tr"}, {"uz"},
	// South Asia
	{"bn"}, {"gu"}, {"hi"}, {"kn"}, {"ml"}, {"mr"}, {"ne"}, {"pa"}, {"si"},
	{"ta"}, {"te"}, {"ur"},
	// Southeast Asia
	{"fil"}, {"id"}, {"km"}, {"lo"}, {"ms"}, {"my"}, {"th"}, {"vi"},
	// East Asia
	{"ja"}, {"ko"}, {"mn"}, {"zh"}, {"zh-Hans"}, {"zh-Hant"},
	// Africa
	{"af"}, {"am"}, {"sw"},
}

// WellKnownLocales returns a curated list of common BCP-47 locales with
// English display names, sorted alphabetically by display name.
func WellKnownLocales() []LocaleInfo {
	result := make([]LocaleInfo, 0, len(wellKnown))
	for _, w := range wellKnown {
		tag := language.MustParse(w.code)
		result = append(result, LocaleInfo{
			Code:        tag.String(),
			DisplayName: display.English.Tags().Name(tag),
		})
	}
	slices.SortFunc(result, func(a, b LocaleInfo) int {
		return cmp.Compare(a.DisplayName, b.DisplayName)
	})
	return result
}

// ToPosix converts a BCP-47 locale code to POSIX format.
// "pt-BR" → "pt_BR", "en" → "en", "zh-Hans" → "zh_Hans".
func ToPosix(code string) string {
	return strings.ReplaceAll(code, "-", "_")
}

// FromPosix converts a POSIX locale code to BCP-47 format.
// "pt_BR" → "pt-BR", "en" → "en", "zh_Hans" → "zh-Hans".
func FromPosix(code string) string {
	return strings.ReplaceAll(code, "_", "-")
}

// FormatCode converts a BCP-47 locale code to the specified format.
// Supported formats: "bcp-47" (default, no-op) and "posix".
func FormatCode(code, format string) string {
	if format == FormatPOSIX {
		return ToPosix(code)
	}
	return code
}

// WellKnownLocalesFormatted returns the curated locale list with codes
// formatted according to the given format string.
func WellKnownLocalesFormatted(format string) []LocaleInfo {
	locales := WellKnownLocales()
	if format == FormatPOSIX {
		for i := range locales {
			locales[i].Code = ToPosix(locales[i].Code)
		}
	}
	return locales
}
