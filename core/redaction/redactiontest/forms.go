// Package redactiontest holds the forms a text can write a value in, for the
// tests of each way a text leaves the machine.
package redactiontest

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/neokapi/neokapi/core/redaction"
)

// Rules name the people of Forms. One name is written with its accent as a
// character of its own, and one is found only as words of its own.
func Rules() []redaction.Rule {
	var out []redaction.Rule
	for _, name := range []string{"Jane Quimby", "Zoë Quimby", "Rene\u0301e Quimby", "Griffin Quimby", "Anne-Quimby", "O'Quimby", "R&Quimby", "𠮷 Quimby"} {
		out = append(out, redaction.Rule{Term: name, Category: redaction.CategoryPerson})
	}
	return append(out, redaction.Rule{Term: "Max Quimby", Category: redaction.CategoryPerson, Flags: []string{redaction.FlagWholeWord}})
}

// Form is one way a text writes a name of Rules.
type Form struct{ Name, Text string }

// Forms are the ways a text writes a name of Rules.
var Forms = []Form{
	{"as it is", "Jane Quimby"},
	{"over two lines", "Jane\nQuimby"},
	{"over two lines, indented", "Jane\r\n    Quimby"},
	{"in a block quote", "Jane\n> > Quimby"},
	{"with a Markdown line break", "Jane\\\nQuimby"},
	{"with an AsciiDoc line break", "Jane +\nQuimby"},
	{"with a tab and spaces", "Jane \t Quimby"},
	{"with a no-break space", "Jane\u00a0Quimby"},
	{"with a narrow no-break space", "Jane\u202fQuimby"},
	{"with a thin space", "Jane\u2009Quimby"},
	{"with a line separator", "Jane\u2028Quimby"},
	{"divided at the end of a line", "Jane Quim-\nby"},
	{"divided at its hyphen", "Anne-\n  Quimby"},
	{"with a soft hyphen", "Jane Quim\u00adby"},
	{"with a space without width", "Jane \u200bQuim\u200bby"},
	{"with joiners", "Ja\u200cne\u2060 Qu\u200dimby"},
	{"with a letter in two parts", "Zoe\u0308 Quimby"},
	{"with a letter in one part", "Renée Quimby"},
	{"with a ligature", "Gri\ufb03n Quimby"},
	{"with a curly apostrophe", "O\u2019Quimby"},
	{"with a no-break hyphen", "Anne\u2011Quimby"},
	{"with a letter outside the first plane", "𠮷 Quimby"},
	{"with a reference", "R&amp;Quimby"},
	{"with a reference to a space", "Jane&nbsp;Quimby"},
	{"with a reference to a soft hyphen", "Jane Quim&shy;by"},
	{"with a reference to a reference", "Jane&amp;#160;Quimby"},
	{"in an address", "https://x.test/Jane%20Quimby/1"},
	{"in an address, joined", "https://x.test/Jane-Quimby"},
	{"in an address, with an accent", "https://x.test/Zo%C3%AB%20Quimby"},
	{"with a tag", "Jane <b>Quimby</b>"},
	{"with a line break tag", "Jane<br>Quimby"},
	{"with emphasis marks", "Jane **Quimby**"},
	{"escaped", `Jane\u00a0Quimby`},
	{"escaped, over two lines", `Jane\nQuimby`},
	{"escaped, as a reference", `R\u0026amp;Quimby`},
	{"a whole word", "Max Quimby"},
	{"a whole word before a trademark sign", "Max Quimby™"},
	{"a whole word before a service mark", "Max Quimby\u2120"},
	{"a whole word between raised numbers", "¹Max Quimby²"},
	{"a whole word before a sign and a word", "Max Quimby™Labs"},
	{"a whole word before a space without width", "Max Quimby\u200bLabs"},
	{"a whole word after a joiner", "Labs\u2060Max Quimby"},
	{"a whole word before a variation selector", "Max Quimby\ufe0fLabs"},
	{"a whole word before a soft hyphen", "Max Quimby\u00adLabs"},
	{"a whole word before a reference", "Max Quimby&trade;"},
	{"a whole word before a reference to nothing", "Max Quimby&#8203;Labs"},
	{"a whole word, escaped", `Max Quimby\u2122`},
}

// Longer are the ways a text writes a longer word that begins or ends as the name
// Rules look for as words of its own. None of them is that name.
var Longer = []Form{
	{"a longer word", "Max Quimbyton"},
	{"a word that ends in the name", "McMax Quimby"},
	{"a longer word with a soft hyphen", "Max Quim\u00adbyton"},
	{"a longer word with a space without width", "Max Quim\u200bbyton"},
	{"a longer word with an accent", "Max Quimbyé"},
	{"a longer word with an accent of its own", "Max Quimbye\u0301"},
	{"a longer word with a ligature", "Max Quimby\ufb01"},
	{"a number", "Max Quimby2"},
}

// Sentence is a text that writes f.
func (f Form) Sentence() string { return "See " + f.Text + " today" }

// Shows reports whether text shows the surname, whatever stands between its
// letters. What stands in a token shows nothing.
func Shows(text string) bool {
	var letters strings.Builder
	for _, r := range norm.NFKC.String(text) {
		if unicode.IsLetter(r) {
			letters.WriteRune(unicode.ToLower(r))
		}
	}
	for _, piece := range []string{"quim", "uimb", "imby"} {
		if strings.Contains(letters.String(), piece) {
			return true
		}
	}
	return false
}
