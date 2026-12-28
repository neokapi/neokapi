package check

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
)

// factTexts are the values of a list as the text writes them.
func factTexts(facts []Fact) []string {
	out := []string{}
	for _, f := range facts {
		out = append(out, f.Text)
	}
	return out
}

// missing compares the text of two blocks in both directions.
func missing(a, b string, language model.LocaleID) (onlyA, onlyB []string) {
	x, y := Facts(a, language), Facts(b, language)
	return factTexts(MissingFacts(x, y)), factTexts(MissingFacts(y, x))
}

func TestMissingFacts_SameValue(t *testing.T) {
	for _, c := range []struct {
		name string
		a, b string
		lang model.LocaleID
	}{
		{name: "a number and its word", a: "Check in takes 3 minutes.", b: "Check in takes three minutes."},
		{name: "a number above twenty and its word", a: "25 rooms are free.", b: "Twenty-five rooms are free."},
		{name: "a round number and its words", a: "It holds 200 names.", b: "It holds two hundred names."},
		{name: "a number with a scale", a: "3 million guests", b: "3,000,000 guests"},
		{name: "a number with a short scale", a: "12k guests", b: "12,000 guests"},
		{name: "a dozen", a: "a dozen rooms", b: "12 rooms"},
		{name: "groups with a comma, a space and nothing", a: "12,000 hotels and 9 000 rooms", b: "12 000 hotels and 9000 rooms"},
		{name: "groups with a narrow no-break space", a: "12\u202f000 hotels", b: "12,000 hotels"},
		{name: "a decimal with a comma in German", a: "1,5 GB", b: "1.5 GB", lang: "de"},
		{name: "groups with a full stop in German", a: "12.000 Hotels", b: "12000 Hotels", lang: "de-DE"},
		{name: "a decimal with zeros at the end", a: "1.50 metres", b: "1.5 metres"},
		{name: "digits of another script", a: "\u0664\u0665 غرفة", b: "45 غرفة", lang: "ar"},
		{name: "a unit and its short form", a: "in 40 seconds", b: "in 40 s"},
		{name: "a unit in front of a noun", a: "a 40-second film", b: "a film of 40 seconds"},
		{name: "a percentage", a: "5% off", b: "5 percent off"},
		{name: "a unit that is left out", a: "20 to 30 minutes", b: "20\u201330 minutes"},
		{name: "the same time in another unit", a: "180 seconds", b: "3 minutes"},
		{name: "an amount", a: "€12 a month", b: "12 EUR per month"},
		{name: "an amount in words", a: "€12", b: "12 euros"},
		{name: "an amount with a scale", a: "$3m", b: "3 million dollars"},
		{name: "an amount in kroner", a: "NOK 1 200", b: "1200 kr"},
		{name: "a date in three orders", a: "on 3 May 2027", b: "on May 3, 2027"},
		{name: "a date in digits", a: "on 2027-05-03", b: "on 3 May 2027"},
		{name: "a date with slashes, whichever order", a: "on 03/05/2027", b: "on 3 May 2027"},
		{name: "a date with full stops", a: "am 3.5.2027", b: "am 2027-05-03", lang: "de"},
		{name: "a date without its year", a: "on 3 May 2027", b: "on 3 May"},
		{name: "a short month", a: "on 3 Sept. 2027", b: "on 3 September 2027"},
		{name: "a day with its ending", a: "on May 3rd", b: "on 3 May"},
		{name: "a clock time", a: "at 14:30", b: "at 2:30 pm"},
		{name: "a full hour", a: "at 2 p.m.", b: "at 14:00"},
		{name: "a version", a: "with v1.6.0", b: "with 1.6.0"},
		{name: "a short version", a: "with v1.6", b: "with version 1.6"},
		{name: "a month in words", a: "a month free", b: "one month free"},
		{name: "a week in days", a: "in a week", b: "in 7 days"},
		{name: "one is no value", a: "one page", b: "a page"},
		{name: "a moment is no value", a: "Take a second look.", b: "Look again."},
		{name: "a day in the past is no value", a: "One day the list was gone.", b: "That day the list was gone."},
		{name: "a number word alone", a: "The run has three outcomes.", b: "The run has these outcomes."},
		{name: "a price is per month, and that is no duration", a: "€12 a month", b: "€12, billed monthly"},
		{name: "a rate is no duration", a: "3 times a week", b: "3 times each week"},
		{name: "a number that is written twice", a: "3 rooms on floor 2. The 3 rooms are free.", b: "The 3 rooms on floor 2 are free."},
		{name: "zero", a: "with 0 fees", b: "with no fees"},
		{name: "a web address", a: "See https://kapi.dev/docs/.", b: "Read kapi.dev/docs."},
		{name: "a name with a digit", a: "Set it to UTF-8 on the H2 heading.", b: "Set the encoding."},
		{name: "a placeholder", a: "You have {0} rooms and %1$s keys.", b: "Your rooms are listed."},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.lang == "" {
				c.lang = "en"
			}
			a, b := missing(c.a, c.b, c.lang)
			assert.Empty(t, a, "the second text has every value of the first")
			assert.Empty(t, b, "the first text has every value of the second")
		})
	}
}

func TestMissingFacts_AnotherValue(t *testing.T) {
	for _, c := range []struct {
		name         string
		a, b         string
		lang         model.LocaleID
		onlyA, onlyB []string
	}{
		{name: "a number", a: "3 rooms", b: "4 rooms", onlyA: []string{"3"}, onlyB: []string{"4"}},
		{name: "a number and another word", a: "3 rooms", b: "four rooms", onlyA: []string{"3"}},
		{name: "a unit", a: "in 40 seconds", b: "in 40 minutes", onlyA: []string{"40 seconds"}, onlyB: []string{"40 minutes"}},
		{name: "a currency", a: "for €12", b: "for $12", onlyA: []string{"€12"}, onlyB: []string{"$12"}},
		{name: "a decimal", a: "4.5 stars", b: "4.8 stars", onlyA: []string{"4.5"}, onlyB: []string{"4.8"}},
		{name: "groups in English and a decimal in German", a: "1.500 Gäste", b: "1,5 Gäste", lang: "de", onlyA: []string{"1.500"}, onlyB: []string{"1,5"}},
		{name: "a negative number", a: "down to -5 °C", b: "down to 5 °C", onlyA: []string{"-5 °C"}, onlyB: []string{"5 °C"}},
		{name: "a day", a: "on 3 May 2027", b: "on 4 May 2027", onlyA: []string{"3 May 2027"}, onlyB: []string{"4 May 2027"}},
		{name: "a month", a: "in May 2027", b: "in June 2027", onlyA: []string{"May 2027"}, onlyB: []string{"June 2027"}},
		{name: "a day that is left out", a: "on 3 May 2027", b: "in May 2027", onlyA: []string{"3 May 2027"}},
		{name: "a month that is left out", a: "in May 2027", b: "in 2027", onlyA: []string{"May 2027"}},
		{name: "a clock time", a: "at 14:30", b: "at 15:30", onlyA: []string{"14:30"}, onlyB: []string{"15:30"}},
		{name: "a version", a: "with 1.6.0", b: "with 1.6.1", onlyA: []string{"1.6.0"}, onlyB: []string{"1.6.1"}},
		{name: "a duration that is new", a: "Send reminders.", b: "Send reminders a week before, a day before, or both.", onlyB: []string{"a week", "a day"}},
		{name: "a duration in words", a: "for two weeks", b: "for three weeks", onlyA: []string{"two weeks"}, onlyB: []string{"three weeks"}},
		{name: "a web address", a: "See kapi.dev/docs.", b: "See kapi.dev/help.", onlyA: []string{"kapi.dev/docs"}, onlyB: []string{"kapi.dev/help"}},
		{name: "an e-mail address", a: "Write to help@fjordbook.com.", b: "Write to hello@fjordbook.com.", onlyA: []string{"help@fjordbook.com"}, onlyB: []string{"hello@fjordbook.com"}},
		{name: "one end of a range", a: "20-30 rooms", b: "20 to 40 rooms", onlyA: []string{"30"}, onlyB: []string{"40"}},
		{name: "a value is listed once", a: "3 rooms and 3 keys", b: "rooms and keys", onlyA: []string{"3"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.lang == "" {
				c.lang = "en"
			}
			a, b := missing(c.a, c.b, c.lang)
			if c.onlyA == nil {
				c.onlyA = []string{}
			}
			if c.onlyB == nil {
				c.onlyB = []string{}
			}
			assert.Equal(t, c.onlyA, a)
			assert.Equal(t, c.onlyB, b)
		})
	}
}

// The comparison takes any two lists, so it also finds a value of an original
// that its translation lost.
func TestMissingFacts_TwoLanguages(t *testing.T) {
	original := Facts("Check in takes 40 seconds and costs €1,200.50 until 2027-05-03.", "en")
	assert.Empty(t, MissingFacts(original, Facts("Der Check-in dauert 40 s und kostet 1.200,50 € bis zum 3.5.2027.", "de")))
	assert.Equal(t, []string{"40 seconds"}, factTexts(MissingFacts(original,
		Facts("Der Check-in dauert 30 s und kostet 1.200,50 € bis zum 3.5.2027.", "de"))))
}

// A text can be a long row of numbers, such as a table that was read from a PDF
// file. The time for it grows with its length and not with its square.
func TestFacts_LongRowsOfNumbers(t *testing.T) {
	const n = 50_000
	for _, row := range []string{"123 ", "1,", "7/", "a day ", "two thousand "} {
		start := time.Now()
		Facts(strings.Repeat(row, n), "en")
		assert.Less(t, time.Since(start), time.Minute, "%q", row)
	}
}

func TestFacts_Position(t *testing.T) {
	text := "Ærlig talt: €12 a month, from 3 May."
	for _, f := range Facts(text, "en") {
		assert.Equal(t, f.Text, text[f.Start:f.End])
	}
	assert.Equal(t, []string{"€12", "3 May"}, factTexts(Facts(text, "en")))
}
