package model

import (
	"encoding/xml"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/termtext"
)

// What a page shows where a placeholder stands, when that is text.
//
// Word writes a field ("Figure 1", a page number) as several codes: where it
// begins, its instruction, where its result starts, the result Word last showed
// and where it ends. Only the result is on the page. A bookmark and the two ends
// of a commented range are on no page at all, and a line break that ends a text
// ends no line.
//
// It is read from a code's Data each time and is stored nowhere, so the text a
// check, a translation or a hash reads stays what the file holds. This mirrors
// packages/kapi-format/src/page-text.ts, and both read their cases from
// testdata/page-text.json.

var (
	fieldTypeRe    = regexp.MustCompile(`(^|:)(field|fld|fldChar|fldSimple)$`)
	fileMarkTypeRe = regexp.MustCompile(`(^|:)(bookmark|commentRange)$`)
	tabTypeRe      = regexp.MustCompile(`(^|:)tab$`)
	simpleFieldRe  = regexp.MustCompile(`^<(?:\w+:)?(?:fldSimple|fld)\b`)
)

// fieldMarkupRe matches the parts of a field's markup that say what it shows.
var fieldMarkupRe = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`<(?:\w+:)?fldChar\s[^>]*?fldCharType="(begin|separate|end)"` +
		`|<(?:\w+:)?instrText(?:\s[^>]*)?>([^<]*)<` +
		`|<(?:\w+:)?t(?:\s[^>]*)?>([^<]*)<` +
		`|<(?:\w+:)?(tab|br|cr|noBreakHyphen)(?:\s[^>]*)?/?>`)
})

// fieldCharacters is what a run that is a character of its own shows.
var fieldCharacters = map[string]string{"tab": "\t", "br": "\n", "cr": "\n", "noBreakHyphen": "\u2011"}

// noBreakHyphen is the subtype of Word's hyphen that ends no line.
const noBreakHyphen = "openxml:noBreakHyphen"

// fixedTexts are the texts of the codes whose text never changes, by subtype.
// Word draws a soft hyphen only where it breaks a line.
var fixedTexts = map[string]string{
	noBreakHyphen:        "\u2011",
	"openxml:softHyphen": "",
	"openxml:bidi":       "",
}

// silentFields mark a place for an index or a table, and show nothing where
// they stand.
var silentFields = []string{"XE", "TC", "TA", "RD", "SET", "ASK", "PRIVATE"}

func isFieldCode(typ, subType string) bool {
	return fieldTypeRe.MatchString(typ) || fieldTypeRe.MatchString(subType)
}

// openField is a field that has begun and not ended.
type openField struct {
	code   string // the words of its instruction so far
	result bool   // past the instruction, where the text on the page starts
	shows  bool   // the page has shown something of it
}

// fieldReader follows the fields of one run sequence.
type fieldReader struct{ open []*openField }

func (f *fieldReader) onPage() bool {
	return !slices.ContainsFunc(f.open, func(o *openField) bool { return !o.result })
}

// seen records that the page shows something where the reader stands.
func (f *fieldReader) seen() {
	if !f.onPage() {
		return
	}
	for _, o := range f.open {
		o.shows = true
	}
}

// read returns the text on the page in one part of a field. It answers false
// where the field ends and the page has shown nothing of it: Word has not worked
// it out yet.
func (f *fieldReader) read(data string) (string, bool) {
	var text strings.Builder
	empty := false
	for _, m := range fieldMarkupRe().FindAllStringSubmatch(data, -1) {
		mark, code, words, character := m[1], m[2], m[3], m[4]
		var field *openField
		if len(f.open) > 0 {
			field = f.open[len(f.open)-1]
		}
		switch {
		case mark == "begin":
			f.open = append(f.open, &openField{})
		case mark == "separate":
			if field != nil {
				field.result = true
			}
		case mark == "end":
			if field == nil {
				continue
			}
			f.open = f.open[:len(f.open)-1]
			if !field.shows && f.onPage() && !field.silent() {
				empty = true
			}
		case code != "":
			if field != nil && !field.result {
				field.code += code
			}
		case !f.onPage():
		case character != "":
			text.WriteString(fieldCharacters[character])
			f.seen()
		case words != "":
			text.WriteString(termtext.Shown(xmlText(words)))
			f.seen()
		}
	}
	if text.Len() > 0 {
		return text.String(), true
	}
	// A simple field is one element, with its result inside it.
	return "", !empty && !simpleFieldRe.MatchString(data)
}

func (o *openField) silent() bool {
	words := strings.Fields(o.code)
	return len(words) > 0 && slices.Contains(silentFields, strings.ToUpper(words[0]))
}

// xmlText is the text an element's character data stands for.
func xmlText(raw string) string {
	if !strings.Contains(raw, "&") {
		return raw
	}
	var out string
	if err := xml.Unmarshal([]byte("<t>"+raw+"</t>"), &out); err != nil {
		return raw
	}
	return out
}

// PageTexts returns the text a page shows for each placeholder of one run
// sequence, which is empty for one it shows nothing for. A placeholder a page
// has no text for is absent: a reader sees its name or the word for its kind. A
// line break is absent too, unless it is the last thing in the text.
func PageTexts(runs []Run) map[*PlaceholderRun]string {
	var texts map[*PlaceholderRun]string
	set := func(p *PlaceholderRun, text string) {
		if texts == nil {
			texts = make(map[*PlaceholderRun]string)
		}
		texts[p] = text
	}
	var fields fieldReader
	for _, r := range runs {
		switch r.Kind() {
		case RunKindText:
			if strings.TrimSpace(r.Text.Text) != "" {
				fields.seen()
			}
		case RunKindPh:
			if isFieldCode(r.Ph.Type, r.Ph.SubType) {
				if text, ok := fields.read(r.Ph.Data); ok {
					set(r.Ph, text)
				}
				continue
			}
			text, ok := ownPageText(r.Ph)
			if ok {
				set(r.Ph, text)
			}
			if !ok || text != "" {
				fields.seen()
			}
		case RunKindSub, RunKindPlural, RunKindSelect:
			fields.seen()
		case RunKindPcOpen, RunKindPcClose:
			// The text between the two ends is what shows.
		}
	}
	for _, r := range slices.Backward(runs) {
		switch {
		case r.PcOpen != nil || r.PcClose != nil:
		case r.Text != nil && strings.TrimSpace(r.Text.Text) == "":
		case r.Ph != nil && CodeKindOf(r.Ph.Type, r.Ph.SubType) == CodeKindBreak:
			set(r.Ph, "")
		case r.Ph != nil:
			if text, ok := texts[r.Ph]; !ok || text != "" {
				return texts
			}
		default:
			return texts
		}
	}
	return texts
}

// breakTagRe matches the tag of a line break in HTML. A reader that keeps inline
// HTML as it is gives the tag no type of its own, and Markdown gives it as a
// pair of codes with nothing between them.
var breakTagRe = regexp.MustCompile(`(?i)^<br(\s[^<>]*)?/?>$`)

// SeparatorText returns the character a page shows for an inline code that ends
// a word and has no words of its own: a line break ("\n"), a tab ("\t") and a
// hyphen that ends no line. It is false for every other run. RunsText gives
// such a code no width, so the words on its two sides are one word there: a
// search for words puts the character between them.
func SeparatorText(r Run) (string, bool) {
	switch {
	case r.PcOpen != nil:
		if breakTagRe.MatchString(r.PcOpen.Data) {
			return "\n", true
		}
	case r.Ph == nil:
	case r.Ph.SubType == noBreakHyphen:
		return fixedTexts[noBreakHyphen], true
	case tabTypeRe.MatchString(r.Ph.Type):
		return "\t", true
	case CodeKindOf(r.Ph.Type, r.Ph.SubType) == CodeKindBreak, breakTagRe.MatchString(r.Ph.Data):
		return "\n", true
	}
	return "", false
}

// ownPageText is the text of a placeholder no other code of the sequence bears
// on.
func ownPageText(p *PlaceholderRun) (string, bool) {
	if p == nil {
		return "", false
	}
	if isFieldCode(p.Type, p.SubType) {
		var fields fieldReader
		return fields.read(p.Data)
	}
	if text, ok := fixedTexts[p.SubType]; ok {
		return text, true
	}
	if fileMarkTypeRe.MatchString(p.Type) {
		return "", true
	}
	if tabTypeRe.MatchString(p.Type) {
		return "\t", true
	}
	if text, ok := ReferenceText(p); ok {
		return termtext.Shown(text), true
	}
	return "", false
}
