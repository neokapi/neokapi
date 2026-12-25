package xcstrings

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// printfSpecifierRe matches C/printf-style format specifiers used by Apple
// String Catalogs (e.g. %@, %d, %lld, %1$@, %.2f, %%). These are inline
// placeholders that must never be translated; the reader converts each match
// into a PlaceholderRun so tools treat them as opaque codes.
//
// Alternatives, matched in order:
//   - "%%"   the literal percent escape (matched first so it isn't split)
//   - "%arg" Apple's substitution-argument token used inside a
//     substitution's plural/device values to stand in for the substituted
//     value; treated as one opaque token rather than "%a" + "rg"
//   - "%#@name@" the reference of a string to one of its substitutions
//   - the printf grammar: %, optional positional argument "<n>$", optional
//     flags, optional width, optional precision, optional length modifier,
//     conversion character.
var printfSpecifierRe = regexp.MustCompile(
	`%%|%arg|%(\d+\$)?#@[^@]+@|%(\d+\$)?[-+ #0]*\d*(\.\d+)?(hh|h|ll|l|q|L|z|j|t)?[@dDiuUxXoOfeEgGaAcCsSp]`,
)

// The properties that say which text of the catalog a block is. key and kind,
// with sub and category where they apply, name its place. lang is the source
// language, and state the state of the source language's value. The state a
// translation has is in a property of its own, under its language
// (translationState): it says nothing about the original.
const (
	propKey             = "xcstrings.key"
	propLang            = "xcstrings.lang"
	propKind            = "xcstrings.kind"
	propSub             = "xcstrings.sub"      // the argument's name
	propCategory        = "xcstrings.category" // the plural category or the device
	propExtractionState = "xcstrings.extractionState"
	propState           = "state"
	// propRepeat tells the entries of a repeated key apart: the second has 1. A
	// skeleton refers to the block of each, so only a read without one sets it.
	propRepeat = model.AdvisoryPropertyPrefix + "xcstrings.repeat"
)

// repeat is propRepeat of the entry that n entries with the same key precede.
func repeat(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func translationState(lang model.LocaleID) string {
	return model.AdvisoryPropertyPrefix + "xcstrings.state." + string(model.NormalizeLocale(lang))
}

// The kinds of place: the string itself, a plural category or a device of it,
// one of an argument, and a variation inside a variation, whose category lists
// each step.
const (
	kindString     = "stringUnit"
	kindSubPlural  = "subPlural"
	kindSubDevice  = "subDevice"
	kindVariations = "variations"
)

// address is a place as the properties of a block say it.
type address struct{ kind, sub, category string }

func (p place) address() address {
	switch {
	case len(p) == 0:
		return address{kind: kindString}
	case len(p) == 1:
		return address{kind: p[0].by, category: p[0].name}
	case !p.nested() && p[1].by == byPlural:
		return address{kindSubPlural, p[0].name, p[1].name}
	case !p.nested():
		return address{kindSubDevice, p[0].name, p[1].name}
	}
	var steps []string
	for _, f := range p {
		steps = append(steps, f.by, f.name)
	}
	return address{kind: kindVariations, category: strings.Join(steps, "/")}
}

// place is the place an address names.
func (a address) place() place {
	switch a.kind {
	case byPlural, byDevice, bySubstitution:
		return place{{a.kind, a.category}}
	case kindSubPlural:
		return place{{bySubstitution, a.sub}, {byPlural, a.category}}
	case kindSubDevice:
		return place{{bySubstitution, a.sub}, {byDevice, a.category}}
	case kindVariations:
		var p place
		for by, rest, ok := strings.Cut(a.category, "/"); ok; by, rest, ok = strings.Cut(rest, "/") {
			var name string
			name, rest, _ = strings.Cut(rest, "/")
			p = append(p, form{by, name})
		}
		return p
	}
	return nil
}

// apply names the block and records which text of the entry it is.
func (a address) apply(b *model.Block, key string, srcLang string) {
	b.Name = key + "/" + srcLang
	for _, f := range a.place() {
		b.Name += "/" + f.name
	}
	b.Properties[propKey] = key
	b.Properties[propLang] = srcLang
	b.Properties[propKind] = a.kind
	if a.sub != "" {
		b.Properties[propSub] = a.sub
	}
	if a.category != "" {
		b.Properties[propCategory] = a.category
	}
}

// addressOf is the address a block states.
func addressOf(b *model.Block) address {
	return address{b.Properties[propKind], b.Properties[propSub], b.Properties[propCategory]}
}

// runsFromValue converts a localization value string into a Run sequence,
// turning every printf specifier into an opaque PlaceholderRun and leaving
// the surrounding literal text as TextRuns. This protects placeholders from
// translation while preserving their exact bytes for round-trip.
func runsFromValue(value string) []model.Run {
	return format.PlaceholderRuns(value, printfSpecifierRe)
}
