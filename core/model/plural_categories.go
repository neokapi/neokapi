package model

import (
	"slices"
	"strings"
	"sync"

	cldr "golang.org/x/text/feature/plural"
	"golang.org/x/text/language"
)

// formOf names the CLDR categories of golang.org/x/text's plural forms.
var formOf = map[cldr.Form]PluralForm{
	cldr.Other: PluralOther,
	cldr.Zero:  PluralZero,
	cldr.One:   PluralOne,
	cldr.Two:   PluralTwo,
	cldr.Few:   PluralFew,
	cldr.Many:  PluralMany,
}

// PluralCategories returns the CLDR cardinal plural categories of a locale,
// other among them, and whether the locale is one CLDR describes. A locale it
// does not know, a private-use language such as qps among them, reports false.
//
// The categories are read from the CLDR rules golang.org/x/text carries, by
// asking which category each of a range of integers and decimals falls in:
// every category a language has is reached by an integer below 1000 or a
// decimal with one or two fraction digits.
func PluralCategories(locale string) ([]PluralForm, bool) {
	tag, err := language.Parse(strings.ReplaceAll(locale, "_", "-"))
	if err != nil {
		return nil, false
	}
	base, conf := tag.Base()
	if conf != language.Exact || base.String() == "und" || privateUse(base.String()) {
		return nil, false
	}
	if got, ok := categoriesOf.Load(base); ok {
		return slices.Clone(got.([]PluralForm)), true
	}
	forms := readCategories(language.Make(base.String()))
	categoriesOf.Store(base, forms)
	return slices.Clone(forms), true
}

// categoriesOf holds the categories of each language read so far, keyed by
// its base language: the languages are those of the ISO 639 registry, so the
// map stays bounded whatever locale strings callers pass. A locale that is not
// a known language is never stored.
var categoriesOf sync.Map

func readCategories(tag language.Tag) []PluralForm {
	seen := map[cldr.Form]bool{}
	for i := range 1000 {
		seen[cldr.Cardinal.MatchPlural(tag, i, 0, 0, 0, 0)] = true
	}
	for i := range 30 {
		for f := 1; f < 100; f++ {
			seen[cldr.Cardinal.MatchPlural(tag, i, 1, 1, f%10, f%10)] = true
			seen[cldr.Cardinal.MatchPlural(tag, i, 2, 2, f, f)] = true
		}
	}
	var out []PluralForm
	for _, f := range []cldr.Form{cldr.Zero, cldr.One, cldr.Two, cldr.Few, cldr.Many, cldr.Other} {
		if seen[f] || f == cldr.Other {
			out = append(out, formOf[f])
		}
	}
	return out
}

// OneNumberForm reports whether a plural's form stands for one whole number
// alone in the locale, so a text may leave the number out of it and still say
// how many: "Eine Datei" for one in German, a noun in the dual for two in
// Arabic. An explicit value, such as =1, names one number in every language.
//
// French one stands for 0 and 1, Russian one for 1, 21 and 31, and Slovenian
// two for 2 and 102, so each of those needs the number. A category the locale
// does not have, and every category of a locale CLDR does not describe, stands
// for none. The region counts: one is 1 in pt-PT, and 0 and 1 in pt.
func OneNumberForm(locale string, form PluralForm) bool {
	if strings.HasPrefix(string(form), "=") {
		return true
	}
	if _, known := PluralCategories(locale); !known {
		return false
	}
	tag := language.Make(strings.ReplaceAll(locale, "_", "-"))
	numbers := 0
	for i := range 1000 {
		if formOf[cldr.Cardinal.MatchPlural(tag, i, 0, 0, 0, 0)] == form {
			if numbers++; numbers > 1 {
				return false
			}
		}
	}
	return numbers == 1
}

// privateUse reports whether a language subtag is in the private-use range
// qaa-qtz, which CLDR gives no plural rules.
func privateUse(base string) bool {
	return len(base) == 3 && base >= "qaa" && base <= "qtz"
}

// HeldToLanguageForms returns source with each plural cut to the categories
// the locale's language has, and other. Each language writes its own plural
// categories, so a code the source holds only in a category the language does
// not have is not owed: a Japanese translation writes other alone, though the
// English source keeps a code in one. A category the language has stays owed
// whether or not a translation writes it. A locale CLDR does not describe
// keeps every form of the source.
func HeldToLanguageForms(source []Run, locale string) []Run {
	if !slices.ContainsFunc(source, func(r Run) bool { return r.Plural != nil || r.Select != nil }) {
		return source
	}
	forms, ok := PluralCategories(locale)
	if !ok {
		return source
	}
	has := map[PluralForm]bool{}
	for _, f := range forms {
		has[f] = true
	}
	return heldTo(source, has)
}

func heldTo(runs []Run, has map[PluralForm]bool) []Run {
	var out []Run
	for i, r := range runs {
		var next Run
		switch {
		case r.Plural != nil:
			forms := map[PluralForm][]Run{}
			for form, branch := range r.Plural.Forms {
				if has[form] {
					forms[form] = heldTo(branch, has)
				}
			}
			next = Run{Plural: &PluralRun{Pivot: r.Plural.Pivot, Forms: forms}}
		case r.Select != nil:
			cases := map[string][]Run{}
			for name, branch := range r.Select.Cases {
				cases[name] = heldTo(branch, has)
			}
			next = Run{Select: &SelectRun{Pivot: r.Select.Pivot, Cases: cases}}
		default:
			if out != nil {
				out = append(out, r)
			}
			continue
		}
		if out == nil {
			out = append(make([]Run, 0, len(runs)), runs[:i]...)
		}
		out = append(out, next)
	}
	if out == nil {
		return runs
	}
	return out
}
