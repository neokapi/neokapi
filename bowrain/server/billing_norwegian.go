package server

import (
	"fmt"
	"strings"
	"time"
)

// Norwegian law requires the text of an email about a purchase in Norwegian for a customer
// in Norway. These emails have a section in Norwegian for that, with its own values
// (emails/src/norwegian.tsx). It does not depend on the language of the rest of the email.

// inNorwegian reports whether an email about a purchase gets the section in Norwegian: for
// a customer with a billing address in Norway, and for a reader with Norwegian as the
// language. country is the code of the country in Stripe, or "" when it is not known.
func inNorwegian(country, locale string) bool {
	if strings.EqualFold(country, "NO") {
		return true
	}
	language, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(locale)), "-")
	return language == "nb" || language == "nn" || language == "no"
}

// mailForm is how an email writes its days, amounts and numbers.
type mailForm struct {
	day, moment func(time.Time) string
	// money has an amount in the smallest unit of a currency.
	money  func(amount int64, currency string) string
	number func(int64) string
}

// formOf is the form for the language of the reader.
func formOf(locale string) mailForm {
	day := func(t time.Time) string { return mailDate(locale, t) }
	return mailForm{
		day:    day,
		moment: func(t time.Time) string { return day(t) + t.UTC().Format(", 15:04 UTC") },
		money:  money,
		number: digits,
	}
}

// norwegianForm is the form of the section in Norwegian.
var norwegianForm = mailForm{
	day:    norwegianDay,
	moment: func(t time.Time) string { return norwegianDay(t) + t.UTC().Format(" kl. 15.04 UTC") },
	money:  norwegianMoney,
	number: norwegianNumber,
}

var norwegianMonths = [...]string{
	"januar", "februar", "mars", "april", "mai", "juni",
	"juli", "august", "september", "oktober", "november", "desember",
}

func norwegianDay(t time.Time) string {
	t = t.UTC()
	return fmt.Sprintf("%d. %s %d", t.Day(), norwegianMonths[t.Month()-1], t.Year())
}

// norwegianMoney has no decimals when they are zero, like dollars.
func norwegianMoney(amount int64, currency string) string {
	unit := strings.ToUpper(currency)
	switch unit {
	case "":
		unit = "USD"
	case "NOK":
		unit = "kr"
	}
	number := norwegianNumber(amount / 100)
	if cents := amount % 100; cents != 0 {
		number += fmt.Sprintf(",%02d", cents)
	}
	return number + "\u00a0" + unit
}

// norwegianNumber has a no-break space between the thousands.
func norwegianNumber(n int64) string {
	return strings.ReplaceAll(digits(n), ",", "\u00a0")
}
