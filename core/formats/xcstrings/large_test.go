package xcstrings_test

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/xcstrings"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// listOf is n members, each written by member.
func listOf(n int, member func(i int) string) string {
	all := make([]string, n)
	for i := range all {
		all[i] = member(i)
	}
	return strings.Join(all, ",\n")
}

// languages is a string with n translations.
func languages(n int) string {
	return catalog(entry("Hi there", listOf(n, func(i int) string {
		return leaf(fmt.Sprintf("fr-x-a%d", i), "translated", "x")
	})) + "\n")
}

// forms is a localization with n plural forms, each named by letter and number.
func forms(lang, letter string, n int) string {
	return `"` + lang + `" : { "variations" : { "plural" : { ` +
		listOf(n, func(i int) string { return fmt.Sprintf(`"%s%d" : %s`, letter, i, unit("translated", "x")) }) + ` } } }`
}

// arguments is a localization with n arguments of one form each.
func arguments(n int) string {
	return `"en" : { "stringUnit" : { "state" : "translated", "value" : "x" }, "substitutions" : { ` +
		listOf(n, func(i int) string {
			return fmt.Sprintf(`"a%d" : { "argNum" : 1, "variations" : { "plural" : { "other" : %s } } }`, i, unit("translated", "x"))
		}) + ` } }`
}

// Every text of a string is a block with its value in every language. A string
// past what Apple's languages, devices and plural categories can add up to is
// refused by name, before anything is made of it.
func TestAStringHoldsABoundedNumberOfTexts(t *testing.T) {
	long := `"en" : ` + unit("translated", strings.Repeat("Hello. ", 2000)) + `, `
	const tooManyForms = "it has more forms than the 250 kapi reads in one string"
	for _, tc := range []struct{ name, in, want string }{
		{"600 languages", languages(600), ""},
		{"1001 languages", languages(1001), "it has 1001 languages, and kapi reads no more than 1000 in one string"},
		{"250 forms", catalog(oneLine("Hi there", forms("en", "f", 250))), ""},
		{"251 forms", catalog(oneLine("Hi there", forms("en", "f", 251))), tooManyForms},
		{"251 forms of a translation", catalog(oneLine("Hi there", forms("fr", "f", 251))), tooManyForms},
		{"126 arguments", catalog(oneLine("Hi there", arguments(126))), tooManyForms},
		{"150 forms and 150 others", catalog(oneLine("Hi there", forms("en", "f", 150)+", "+forms("fr", "g", 150))), tooManyForms},
		{"a long text with 6 French forms", catalog(oneLine("Hi there", long+forms("fr", "f", 6))), ""},
		{"a long text with 40 French forms", catalog(oneLine("Hi there", long+forms("fr", "f", 40))),
			"it has 40 forms that the source language does not have, too many for a text of this length"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := xcstrings.NewReader()
			require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(tc.in, model.LocaleEnglish)))
			var got error
			for res := range reader.Read(t.Context()) {
				if res.Error != nil {
					got = res.Error
				}
			}
			require.NoError(t, reader.Close())
			if tc.want == "" {
				require.NoError(t, got)
				return
			}
			require.EqualError(t, got, `xcstrings: the string "Hi there": `+tc.want)
		})
	}

	t.Run("a language more than a string can have", func(t *testing.T) {
		err := writeGerman(t, languages(1000))
		require.ErrorContains(t, err, "the string has 1000 languages already")
		refused, ok := format.AsBlockRefusal(err)
		require.True(t, ok)
		assert.Equal(t, model.LocaleGerman, refused.Locale)
	})
}

// writeGerman reads a catalog, gives every text a German translation and writes
// it.
func writeGerman(t *testing.T, in string) error {
	t.Helper()
	reader, writer := xcstrings.NewReader(), xcstrings.NewWriter()
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(in, model.LocaleEnglish)))
	defer reader.Close()
	parts := testutil.CollectParts(t, reader.Read(t.Context()))
	for _, b := range testutil.FilterBlocks(parts) {
		b.SetTargetText(model.LocaleGerman, "Hallo")
	}
	require.NoError(t, writer.SetOutputWriter(io.Discard))
	writer.SetLocale(model.LocaleGerman)
	return writer.Write(t.Context(), testutil.PartsToChannel(parts))
}

// The work on a string grows with what it holds. Four times the forms or the
// languages take about four times the memory, and not sixteen times.
func TestTheWorkOnAStringGrowsWithItsSize(t *testing.T) {
	for name, in := range map[string]func(n int) string{
		"languages": languages,
		"forms":     func(n int) string { return catalog(oneLine("Hi there", forms("en", "f", n))) },
		"arguments": func(n int) string { return catalog(oneLine("Hi there", arguments(n/2))) },
		"forms of a translation": func(n int) string {
			return catalog(oneLine("Hi there", forms("fr", "f", n)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			took := func(n int) float64 {
				doc := in(n)
				return testing.AllocsPerRun(2, func() {
					require.NoError(t, writeGerman(t, doc))
				})
			}
			small, large := took(60), took(240)
			assert.Less(t, large/small, 6.0, "%.0f and %.0f allocations", small, large)
		})
	}
}
