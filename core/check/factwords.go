package check

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// factWords are the words that one language uses for numbers, months and units.
// A text in a language without an entry is read by its digits and symbols.
type factWords struct {
	// numbers are the words for the numbers below one hundred, and counts the
	// words that count without being a number, such as "twice".
	numbers, counts map[string]float64
	// scales are the words that multiply the number in front of them.
	scales map[string]float64
	// article has the words that count as one in front of a scale, as in "a
	// hundred", and and joins the parts of a number.
	article map[string]bool
	and     string
	// units are the units in words.
	units map[string]factUnit
	// single matches an article or the word for one with a unit of time, the
	// second submatch. moment is one of these that is often a moment and no
	// duration.
	single *regexp.Regexp
	moment string
	// rates are the words in front of a unit that make it a rate, as in "3
	// times a week".
	rates map[string]bool
	// months are the names of the months, short forms included. dayMonth,
	// monthDay and monthYear match a date with one of them.
	months                        map[string]int
	dayMonth, monthDay, monthYear *regexp.Regexp
}

// factWordsOf returns the words of a language, nil for a language without an
// entry.
func factWordsOf(language model.LocaleID) *factWords {
	base, _, _ := strings.Cut(string(model.NormalizeLocale(language)), "-")
	return factLanguages[base]
}

var factLanguages = map[string]*factWords{"en": englishFacts()}

func englishFacts() *factWords {
	w := &factWords{
		numbers: map[string]float64{
			"one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10,
			"eleven": 11, "twelve": 12, "thirteen": 13, "fourteen": 14, "fifteen": 15, "sixteen": 16, "seventeen": 17,
			"eighteen": 18, "nineteen": 19, "twenty": 20, "thirty": 30, "forty": 40, "fifty": 50, "sixty": 60,
			"seventy": 70, "eighty": 80, "ninety": 90,
		},
		counts: map[string]float64{
			"no": 0, "none": 0, "zero": 0, "once": 1, "both": 2, "twice": 2,
			"first": 1, "second": 2, "third": 3, "fourth": 4, "fifth": 5, "sixth": 6, "seventh": 7, "eighth": 8, "ninth": 9, "tenth": 10,
		},
		scales:  map[string]float64{"dozen": 12, "hundred": 100, "thousand": 1e3, "million": 1e6, "billion": 1e9, "trillion": 1e12},
		article: map[string]bool{"a": true, "an": true},
		and:     "and",
		units:   map[string]factUnit{"per cent": {"%", 1}},
		// "A second" is left out: "a second look" gives no duration.
		single: regexp.MustCompile(`(?i)(an?|one) (minute|hour|day|week|month|year)`),
		moment: "one day",
		rates:  map[string]bool{},
		months: map[string]int{"sept": 9},
	}
	for _, u := range []struct {
		unit  factUnit
		names string
	}{
		{factUnit{"s", .001}, "millisecond milliseconds"},
		{factUnit{"s", 1}, "sec secs second seconds"},
		{factUnit{"s", 60}, "mins minute minutes"},
		{factUnit{"s", 3600}, "hr hrs hour hours"},
		{factUnit{"s", 86400}, "day days"},
		{factUnit{"s", 604800}, "week weeks"},
		{factUnit{"month", 1}, "month months"},
		{factUnit{"month", 12}, "year years"},
		{factUnit{"%", 1}, "percent pct"},
		{factUnit{"kB", 1}, "kilobyte kilobytes"},
		{factUnit{"MB", 1}, "megabyte megabytes"},
		{factUnit{"GB", 1}, "gigabyte gigabytes"},
		{factUnit{"TB", 1}, "terabyte terabytes"},
		{factUnit{"m", .001}, "millimetre millimetres millimeter millimeters"},
		{factUnit{"m", .01}, "centimetre centimetres centimeter centimeters"},
		{factUnit{"m", 1}, "metre metres meter meters"},
		{factUnit{"m", 1000}, "kilometre kilometres kilometer kilometers"},
		{factUnit{"g", 1}, "gram grams"},
		{factUnit{"g", 1000}, "kilo kilos kilogram kilograms"},
		{factUnit{"px", 1}, "pixel pixels"},
		{factUnit{"EUR", 1}, "euro euros"},
		{factUnit{"USD", 1}, "dollar dollars"},
		{factUnit{"GBP", 1}, "pound pounds"},
		{factUnit{"KR", 1}, "krone kroner krona kronor"},
	} {
		for name := range strings.FieldsSeq(u.names) {
			w.units[name] = u.unit
		}
	}
	for name := range strings.FieldsSeq("once twice times per each every several few many half") {
		w.rates[name] = true
	}
	for i, name := range strings.Fields("january february march april may june july august september october november december") {
		w.months[name], w.months[name[:3]] = i+1, i+1
	}

	names := slices.Collect(maps.Keys(w.months))
	// The longest first, so that "June" is not read as "Jun".
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) })
	for i, name := range names {
		// A month starts with a capital, which "may" the verb does not.
		names[i] = strings.ToUpper(name[:1]) + name[1:]
		if full := name == "may" || len(name) > 4 || name == "june" || name == "july"; !full {
			names[i] += `\.?`
		}
	}
	month := `(` + strings.Join(names, "|") + `)`
	w.dayMonth = regexp.MustCompile(`(\d{1,2})(?:st|nd|rd|th)? (?:of )?` + month + `(?:,? (\d{4}))?`)
	w.monthDay = regexp.MustCompile(month + ` (\d{1,2})(?:st|nd|rd|th)?(?:,? (\d{4}))?`)
	w.monthYear = regexp.MustCompile(month + ` (\d{4})`)
	return w
}
